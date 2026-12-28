package octoreview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"
)

// script answers each request with the next response (or error) and records the bodies.
type script struct {
	steps  []func(*http.Request) (*http.Response, error)
	bodies []string
	reqs   []*http.Request
}

func (s *script) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Body != nil {
		raw, _ := io.ReadAll(req.Body)
		s.bodies = append(s.bodies, string(raw))
	}
	s.reqs = append(s.reqs, req)
	step := s.steps[0]
	if len(s.steps) > 1 {
		s.steps = s.steps[1:]
	}
	return step(req)
}

func answer(status int, body string, headers ...string) func(*http.Request) (*http.Response, error) {
	return func(*http.Request) (*http.Response, error) {
		resp := response(status, body)
		for i := 0; i+1 < len(headers); i += 2 {
			resp.Header.Set(headers[i], headers[i+1])
		}
		return resp, nil
	}
}

func fail(err error) func(*http.Request) (*http.Response, error) {
	return func(*http.Request) (*http.Response, error) { return nil, err }
}

const apiKey = "ocr_sentinelkey_never_in_errors"

func newTestClient(t *testing.T, transport http.RoundTripper, opts ...Option) (*Client, *[]time.Duration) {
	t.Helper()
	client, err := New("https://reviews.example.com", apiKey, "tenant-t",
		append([]Option{WithHTTPClient(&http.Client{Transport: transport}), WithApplication("app-t")}, opts...)...)
	if err != nil {
		t.Fatal(err)
	}
	slept := &[]time.Duration{}
	client.sleep = func(_ context.Context, d time.Duration) error {
		*slept = append(*slept, d)
		return nil
	}
	return client, slept
}

const unavailable = `{"error": {"code": "storage_unavailable", "message": "retry", "details": {}, "request_id": "r-503", "doc_url": "u", "retryable": true}}`

func TestReadsRetryOn503HonoringRetryAfter(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(503, unavailable, "Retry-After", "2"),
		answer(200, `{"data": {"id": "e-1"}}`),
	}}
	client, slept := newTestClient(t, s)
	entity, err := client.Entities.Get(context.Background(), "e-1")
	if err != nil || entity.ID != "e-1" {
		t.Fatalf("got %v, %v", entity, err)
	}
	if len(*slept) != 1 || (*slept)[0] != 2*time.Second {
		t.Fatalf("slept %v, want one 2 s wait", *slept)
	}
}

func TestA429WithoutRetryAfterBacksOff(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(429, `{"error": {"code": "validation_error", "message": "slow down", "details": {}, "request_id": null, "doc_url": "", "retryable": true}}`),
		answer(200, `{"data": {"status": "ok"}}`),
	}}
	client, slept := newTestClient(t, s)
	if _, err := client.Health.Live(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] <= 0 || (*slept)[0] > 400*time.Millisecond {
		t.Fatalf("slept %v, want one short backoff", *slept)
	}
}

func TestARetryAfterBeyondTheBoundIsReturned(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(503, unavailable, "Retry-After", "120")}}
	client, slept := newTestClient(t, s, WithRetry(3, 30*time.Second))
	_, err := client.Entities.Get(context.Background(), "e-1")
	apiErr, ok := AsAPIError(err)
	if !ok || apiErr.Code != CodeStorageUnavailable || apiErr.RetryAfter != 120 || len(*slept) != 0 {
		t.Fatalf("err %v, slept %v", err, *slept)
	}
}

func TestUnsafeWritesAreNeverRetried(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(503, unavailable, "Retry-After", "1")}}
	client, slept := newTestClient(t, s)
	_, err := client.Reviews.Create(context.Background(), CreateReviewParams{EntityType: "p", ExternalID: "1", AuthorID: "u", Rating: 5})
	if !IsCode(err, CodeStorageUnavailable) || len(s.reqs) != 1 || len(*slept) != 0 {
		t.Fatalf("err %v after %d requests", err, len(s.reqs))
	}
}

func TestANetworkFailureIsRetriedForRetrySafeCalls(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		fail(syscall.ECONNRESET),
		answer(200, `{"data": {"id": "m-1", "status": "ready"}}`),
	}}
	client, _ := newTestClient(t, s)
	media, err := client.Media.Complete(context.Background(), "r-1", "m-1")
	if err != nil || media.Status != MediaReady || len(s.reqs) != 2 {
		t.Fatalf("got %v, %v after %d requests", media, err, len(s.reqs))
	}
}

func TestAKeyedIntentSendsOneGeneratedKeyAcrossRetries(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(503, unavailable, "Retry-After", "0"),
		answer(201, `{"data": {"media": {"id": "m-1"}, "upload": {"method": "PUT", "url": "https://bucket/k", "headers": {"Content-Type": "image/png"}, "expires_at": "2026-11-20T00:00:00Z"}}}`),
	}}
	client, _ := newTestClient(t, s)
	upload, err := client.Media.CreateUpload(context.Background(), "r-1", CreateUploadParams{Kind: KindImage, ContentType: "image/png", SizeBytes: 9})
	if err != nil || upload.Upload == nil || upload.Upload.URL != "https://bucket/k" {
		t.Fatalf("got %+v, %v", upload, err)
	}
	var first, second map[string]any
	_ = json.Unmarshal([]byte(s.bodies[0]), &first)
	_ = json.Unmarshal([]byte(s.bodies[1]), &second)
	key, _ := first["client_upload_id"].(string)
	if !strings.HasPrefix(key, "go-") || second["client_upload_id"] != key {
		t.Fatalf("client_upload_id %v then %v", first["client_upload_id"], second["client_upload_id"])
	}
}

func TestConditionalReads(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(200, `{"data": {"id": "r-1"}}`, "ETag", `"v1"`),
		answer(304, ``, "X-Request-ID", "req-304"),
	}}
	client, _ := newTestClient(t, s)
	review, err := client.Reviews.Get(context.Background(), "r-1", GetReviewParams{})
	if err != nil || review.ETag != `"v1"` {
		t.Fatalf("got %v, %v", review, err)
	}
	_, err = client.Reviews.Get(context.Background(), "r-1", GetReviewParams{}, WithIfNoneMatch(review.ETag))
	if !errors.Is(err, ErrNotModified) || s.reqs[1].Header.Get("If-None-Match") != `"v1"` {
		t.Fatalf("err %v", err)
	}
	var notModified *NotModifiedError
	if !errors.As(err, &notModified) || notModified.RequestID != "req-304" || !strings.Contains(err.Error(), "req-304") {
		t.Fatalf("the 304's request id is lost: %v", err)
	}
}

func TestErrorsAreTyped(t *testing.T) {
	body := `{"error": {"code": "review_changed", "message": "The review changed since you loaded it; reload it.", "details": {"expected_version": 1, "current_version": 2}, "request_id": "req-9", "doc_url": "https://docs/errors.md#review_changed", "retryable": false}}`
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(409, body)}}
	client, _ := newTestClient(t, s)
	_, err := client.Reviews.Publish(context.Background(), "r-1", PublishParams{ExpectedVersion: 1, ExpectedMediaVersion: 1})
	apiErr, ok := AsAPIError(err)
	if !ok || !IsReviewChanged(err) || apiErr.Status != 409 || apiErr.RequestID != "req-9" ||
		apiErr.Details["current_version"] != float64(2) || apiErr.DocURL == "" || apiErr.Retryable {
		t.Fatalf("got %#v", apiErr)
	}
	s = &script{steps: []func(*http.Request) (*http.Response, error){answer(502, `<html>bad gateway</html>`)}}
	client, _ = newTestClient(t, s)
	_, err = client.Reviews.Create(context.Background(), CreateReviewParams{AuthorID: "u", Rating: 1})
	if !IsCode(err, "unexpected_response") {
		t.Fatalf("got %v", err)
	}
}

func TestNoErrorEverCarriesTheKeyOrASignature(t *testing.T) {
	leak := errors.New(`Put "https://bucket.s3.example/k?X-Amz-Signature=abc&X-Amz-Credential=AKIA": dial: ` +
		`/api/v1/media-uploads/c.tokenpart.sig refused; Authorization: Bearer ` + apiKey)
	s := &script{steps: []func(*http.Request) (*http.Response, error){fail(leak)}}
	client, _ := newTestClient(t, s)
	_, err := client.Reviews.Create(context.Background(), CreateReviewParams{AuthorID: "u", Rating: 1})
	text := err.Error()
	for _, secret := range []string{apiKey, "X-Amz-Signature=abc", "AKIA", "c.tokenpart.sig"} {
		if strings.Contains(text, secret) {
			t.Fatalf("the error leaks %q: %s", secret, text)
		}
	}
	var transportErr *TransportError
	if !errors.As(err, &transportErr) {
		t.Fatalf("want a TransportError, got %T", err)
	}
}

func TestErrorDetailsAreRedacted(t *testing.T) {
	// A free-form details field (details.reason) can carry a signed URL, nested or not.
	body := `{"error": {"code": "media_rejected", "message": "rejected", "request_id": "r",
		"details": {"reason": "fetch https://bucket.s3.example/k?X-Amz-Signature=abc", "nested": [{"key": "` + apiKey + `"}],
		"current_version": 2}, "doc_url": "", "retryable": false}}`
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(409, body)}}
	client, _ := newTestClient(t, s)
	_, err := client.Reviews.Create(context.Background(), CreateReviewParams{AuthorID: "u", Rating: 1})
	apiErr, ok := AsAPIError(err)
	if !ok {
		t.Fatalf("want an APIError, got %v", err)
	}
	encoded, _ := json.Marshal(apiErr.Details)
	for _, secret := range []string{apiKey, "X-Amz-Signature=abc"} {
		if strings.Contains(string(encoded)+fmt.Sprintf("%+v", apiErr), secret) {
			t.Fatalf("the details leak %q: %s", secret, encoded)
		}
	}
	if apiErr.Details["current_version"] != float64(2) {
		t.Fatalf("redaction must keep non-string values: %v", apiErr.Details)
	}
}

func TestNamespacesAndApplications(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(200, `{"data": {}}`)}}
	client, _ := newTestClient(t, s, WithNamespace("store", "s-1"))
	ctx := context.Background()
	_, _ = client.Entities.Get(ctx, "e-1")
	_, _ = client.Entities.Get(ctx, "e-1", InGlobalScope())
	_, _ = client.Entities.Get(ctx, "e-1", InNamespace("store", "s-2"), ForApplication("app-x"))
	headers := func(i int) string {
		r := s.reqs[i]
		return r.Header.Get("X-Namespace-Type") + "/" + r.Header.Get("X-Namespace-ID") + " " + r.URL.Query().Get("application_id")
	}
	if headers(0) != "store/s-1 app-t" || headers(1) != "/ app-t" || headers(2) != "store/s-2 app-x" {
		t.Fatalf("got %q, %q, %q", headers(0), headers(1), headers(2))
	}
	if _, err := client.Entities.Deactivate(ctx, "e-1", IncludeGlobal()); err == nil {
		t.Fatal("IncludeGlobal on a write must be refused")
	}
	_, _ = client.Settings.Get(ctx, "")
	last := s.reqs[len(s.reqs)-1]
	if last.URL.Path != "/api/v1/applications/app-t/settings" || last.Header.Get("X-Namespace-Type") != "" {
		t.Fatalf("settings call %s with namespace %q", last.URL.Path, last.Header.Get("X-Namespace-Type"))
	}
}

func TestReadinessReportsADownDatabaseAsAResult(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(503, `{"data": {"status": "unavailable", "database": "down"}}`),
	}}
	client, slept := newTestClient(t, s, WithRetry(1, 0))
	ready, err := client.Health.Ready(context.Background())
	if err != nil || ready.Status != "unavailable" || ready.Database != "down" || len(*slept) != 0 {
		t.Fatalf("got %+v, %v", ready, err)
	}
}

func TestFromEnv(t *testing.T) {
	t.Setenv("OCTOREVIEW_BASE_URL", "")
	t.Setenv("OCTOREVIEW_API_KEY", "")
	t.Setenv("OCTOREVIEW_TENANT_ID", "")
	if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "OCTOREVIEW_API_KEY") {
		t.Fatalf("want the missing variables named, got %v", err)
	}
	t.Setenv("OCTOREVIEW_BASE_URL", "http://localhost:8000")
	t.Setenv("OCTOREVIEW_API_KEY", "ocr_x")
	t.Setenv("OCTOREVIEW_TENANT_ID", "demo")
	t.Setenv("OCTOREVIEW_APPLICATION_ID", "storefront")
	client, err := FromEnv()
	if err != nil || client.applicationID != "storefront" || client.tenantID != "demo" {
		t.Fatalf("got %+v, %v", client, err)
	}
	if _, err := New("not a url", "ocr_x", "t"); err == nil {
		t.Fatal("a relative base URL must be refused")
	}
}

func TestNullableFields(t *testing.T) {
	raw, err := json.Marshal(UpdateEntityParams{MaxImages: Value[int64](3), MaxVideos: Null[int64]()})
	if err != nil || string(raw) != `{"max_images":3,"max_videos":null}` {
		t.Fatalf("got %s, %v", raw, err)
	}
	var n Nullable[int64]
	_ = json.Unmarshal([]byte(`null`), &n)
	if _, ok := n.Get(); ok || n.IsZero() {
		t.Fatal("null must be set but valueless")
	}
}

func TestCompleteRetriesItsDocumentedConflicts(t *testing.T) {
	conflict := func(code string) string {
		return `{"error": {"code": "` + code + `", "message": "m", "details": {}, "request_id": null, "doc_url": "", "retryable": true}}`
	}
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(409, conflict(CodeCompleteInProgress), "Retry-After", "3"),
		answer(409, conflict(CodeUploadChanged)),
		answer(200, `{"data": {"id": "m-1", "status": "ready"}}`),
	}}
	client, slept := newTestClient(t, s)
	media, err := client.Media.Complete(context.Background(), "r-1", "m-1")
	if err != nil || media.Status != MediaReady || len(s.reqs) != 3 {
		t.Fatalf("got %v, %v after %d requests", media, err, len(s.reqs))
	}
	if (*slept)[0] != 3*time.Second {
		t.Fatalf("slept %v, want the 3 s Retry-After first", *slept)
	}
	// Other operations do not retry a 409.
	s = &script{steps: []func(*http.Request) (*http.Response, error){answer(409, conflict(CodeCompleteInProgress))}}
	client, _ = newTestClient(t, s)
	if _, err := client.Media.Delete(context.Background(), "r-1", "m-1"); err == nil || len(s.reqs) != 1 {
		t.Fatalf("err %v after %d requests", err, len(s.reqs))
	}
}

func TestAnEmptyMetadataMapIsSentToClearIt(t *testing.T) {
	raw, _ := json.Marshal(UpdateReviewParams{Metadata: map[string]any{}, AuthorMetadata: map[string]any{}})
	if string(raw) != `{"metadata":{},"author_metadata":{}}` {
		t.Fatalf("got %s", raw)
	}
	raw, _ = json.Marshal(UpdateEntityParams{})
	if string(raw) != `{}` {
		t.Fatalf("an unset map must be omitted, got %s", raw)
	}
}

const aggregateBody = `{"data": {"namespace_type": "store", "namespace_id": "s-1", "entity_type": null,
	"entity_count": 3, "rated_entity_count": 3, "rating_count": 3, "rating_average": 3.67,
	"histogram": {"1": 0, "2": 1, "3": 0, "4": 1, "5": 1}, "histogram_percent": {"1": 0.0, "2": 33.3, "3": 0.0, "4": 33.3, "5": 33.3},
	"verified_review_count": 2, "groups": [
	{"entity_type": "product", "entity_count": 2, "rated_entity_count": 2, "rating_count": 2, "rating_average": 4.5,
	 "histogram": {"1": 0, "2": 0, "3": 0, "4": 1, "5": 1}, "histogram_percent": {"1": 0.0, "2": 0.0, "3": 0.0, "4": 50.0, "5": 50.0}, "verified_review_count": 1},
	{"entity_type": "service", "entity_count": 1, "rated_entity_count": 1, "rating_count": 1, "rating_average": 2.0,
	 "histogram": {"1": 0, "2": 1, "3": 0, "4": 0, "5": 0}, "histogram_percent": {"1": 0.0, "2": 100.0, "3": 0.0, "4": 0.0, "5": 0.0}, "verified_review_count": 1}]}}`

func TestRatingAggregateReadsANamespace(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){
		answer(200, aggregateBody, "ETag", `"a1"`, "X-Request-ID", "req-a"),
		answer(304, ``),
	}}
	client, _ := newTestClient(t, s)
	ctx := context.Background()
	store := InNamespace("store", "s-1")
	agg, err := client.Ratings.Aggregate(ctx, AggregateRatingsParams{GroupBy: GroupByEntityType}, store)
	if err != nil {
		t.Fatal(err)
	}
	req := s.reqs[0]
	if req.Method != http.MethodGet || req.URL.Path != "/api/v1/entities/ratings/aggregate" ||
		req.URL.RawQuery != "application_id=app-t&group_by=entity_type" ||
		req.Header.Get("X-Namespace-Type") != "store" || req.Header.Get("X-Namespace-ID") != "s-1" {
		t.Fatalf("sent %s %s?%s with namespace %q/%q", req.Method, req.URL.Path, req.URL.RawQuery,
			req.Header.Get("X-Namespace-Type"), req.Header.Get("X-Namespace-ID"))
	}
	if agg.ETag != `"a1"` || agg.RequestID != "req-a" || agg.NamespaceID != "s-1" || agg.EntityType != nil ||
		agg.RatingCount != 3 || agg.RatingAverage == nil || *agg.RatingAverage != 3.67 || agg.VerifiedReviewCount != 2 ||
		len(agg.Groups) != 2 || agg.Groups[0].EntityType != "product" || agg.Groups[0].EntityCount != 2 ||
		*agg.Groups[0].RatingAverage != 4.5 || agg.Groups[1].Histogram["2"] != 1 {
		t.Fatalf("decoded %+v", agg)
	}
	_, err = client.Ratings.Aggregate(ctx, AggregateRatingsParams{EntityType: "product"}, store, WithIfNoneMatch(agg.ETag))
	if !errors.Is(err, ErrNotModified) || s.reqs[1].Header.Get("If-None-Match") != `"a1"` ||
		s.reqs[1].URL.RawQuery != "application_id=app-t&entity_type=product" {
		t.Fatalf("conditional read: %v, query %q", err, s.reqs[1].URL.RawQuery)
	}
}

// A proxy, or any client that cleans paths, resolves a dot segment: rejecting media ".." would
// reject the whole review.
func TestDotSegmentsAreRefusedAsIDs(t *testing.T) {
	s := &script{}
	c, _ := newTestClient(t, s)
	ctx := context.Background()
	for want, call := range map[string]func() error{
		`media_id cannot be ".."`:       func() error { _, err := c.Media.Reject(ctx, "r-1", "..", ModerationParams{}); return err },
		`review_id cannot be ".."`:      func() error { _, err := c.Media.Delete(ctx, "..", "m-1"); return err },
		`entity_id cannot be "."`:       func() error { _, err := c.Entities.Get(ctx, "."); return err },
		`application_id cannot be ".."`: func() error { _, err := c.Settings.Get(ctx, ".."); return err },
	} {
		if err := call(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("want %s, got %v", want, err)
		}
	}
	if len(s.reqs) != 0 {
		t.Fatalf("%d requests were sent", len(s.reqs))
	}
}

func TestRatingAggregateNeedsANamespace(t *testing.T) {
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(200, aggregateBody)}}
	ctx := context.Background()
	plain, _ := newTestClient(t, s)
	scoped, _ := newTestClient(t, s, WithNamespace("store", "s-1"))
	for name, call := range map[string]func() error{
		"no namespace": func() error { _, err := plain.Ratings.Aggregate(ctx, AggregateRatingsParams{}); return err },
		"global scope": func() error {
			_, err := scoped.Ratings.Aggregate(ctx, AggregateRatingsParams{}, InGlobalScope())
			return err
		},
		"empty id": func() error {
			_, err := plain.Ratings.Aggregate(ctx, AggregateRatingsParams{}, InNamespace("store", ""))
			return err
		},
	} {
		err := call()
		if err == nil || err.Error() != "octoreview: Ratings.Aggregate needs a namespace; set WithNamespace on the client or pass InNamespace per call" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := scoped.Ratings.Aggregate(ctx, AggregateRatingsParams{GroupBy: "namespace_id"}); err == nil ||
		!strings.Contains(err.Error(), `takes GroupBy "entity_type" only, not "namespace_id"`) {
		t.Errorf("an unknown GroupBy: %v", err)
	}
	if len(s.reqs) != 0 {
		t.Fatalf("%d requests were sent", len(s.reqs))
	}
	// The client's namespace serves when the call names none.
	if _, err := scoped.Ratings.Aggregate(ctx, AggregateRatingsParams{}); err != nil || s.reqs[0].Header.Get("X-Namespace-ID") != "s-1" {
		t.Fatalf("the client's namespace: %v", err)
	}
}

func TestAnOlderServersMissingRouteSaysWhichServerItNeeds(t *testing.T) {
	const hint = "; getRatingAggregate needs octoreview server >= 1.3.0; this server has no such route"
	routeMissing := `{"error": {"code": "not_found", "message": "Not found.", "details": {}, "request_id": "r-1", "doc_url": "u", "retryable": false}}`
	withDetails := `{"error": {"code": "not_found", "message": "Not found.", "details": {"resource": "entity"}, "request_id": "r-2", "doc_url": "u", "retryable": false}}`
	ctx := context.Background()
	store := InNamespace("store", "s-1")
	for _, tc := range []struct {
		name, body string
		hinted     bool
		call       func(*Client) error
	}{
		{"route-level not_found", routeMissing, true, func(c *Client) error {
			_, err := c.Ratings.Aggregate(ctx, AggregateRatingsParams{}, store)
			return err
		}},
		{"a DEBUG server's HTML page", "<html>Page not found</html>", true, func(c *Client) error {
			_, err := c.Ratings.Aggregate(ctx, AggregateRatingsParams{}, store)
			return err
		}},
		{"a 404 with details", withDetails, false, func(c *Client) error {
			_, err := c.Ratings.Aggregate(ctx, AggregateRatingsParams{}, store)
			return err
		}},
		{"another operation", routeMissing, false, func(c *Client) error { _, err := c.Entities.Get(ctx, "e-1"); return err }},
	} {
		client, _ := newTestClient(t, &script{steps: []func(*http.Request) (*http.Response, error){answer(404, tc.body)}})
		apiErr, ok := AsAPIError(tc.call(client))
		if !ok || apiErr.Status != 404 || strings.HasSuffix(apiErr.Message, hint) != tc.hinted {
			t.Errorf("%s: %+v", tc.name, apiErr)
		}
	}
}

func TestAQueryTimeoutIsRetriedThenReturned(t *testing.T) {
	timeout := `{"error": {"code": "query_timeout", "message": "The aggregate took too long; narrow it with entity_type.", "details": {}, "request_id": "r-t", "doc_url": "u", "retryable": true}}`
	s := &script{steps: []func(*http.Request) (*http.Response, error){answer(503, timeout)}}
	client, slept := newTestClient(t, s, WithNamespace("store", "s-1"))
	_, err := client.Ratings.Aggregate(context.Background(), AggregateRatingsParams{})
	apiErr, ok := AsAPIError(err)
	if !IsCode(err, CodeQueryTimeout) || !ok || !apiErr.Retryable || len(s.reqs) != 3 || len(*slept) != 2 {
		t.Fatalf("err %v after %d requests", err, len(s.reqs))
	}
}
