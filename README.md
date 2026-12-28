# Octoreview Go SDK

The official Go client for [Octoreview](https://github.com/octoverse-id/octoreview), the
multi-tenant review and rating service with image and video review media.

```sh
go get github.com/octoverse-id/octoreview-go
```

Dependency-free (`net/http` only), Go 1.24 or newer. `v0.2.1` works with the server's `1.3.0` and
`1.4.1`; its `Ratings.Aggregate` needs `1.3.0` or newer. `v0.1.0` works with `1.2.0`, `1.0.0`,
`1.0.0-rc.3` and `1.0.0-rc.4` ([`docs/versioning.md`](docs/versioning.md)).

## Usage

```go
client, err := octoreview.FromEnv() // OCTOREVIEW_BASE_URL, _API_KEY, _TENANT_ID, _APPLICATION_ID
if err != nil {
	log.Fatal(err)
}
ctx := context.Background()

review, err := client.Reviews.Create(ctx, octoreview.CreateReviewParams{
	EntityType: "product",
	ExternalID: "sku-1",
	AuthorID:   currentUser.ID, // from your own authentication, never from request input
	Rating:     5,
	Title:      octoreview.Ptr("Fits perfectly"),
})

summary, err := client.Ratings.Get(ctx, "product", "sku-1")         // one entity's stars
page, err := client.Ratings.Query(ctx, octoreview.QueryRatingsParams{ // a listing page's stars
	EntityType: "product", ExternalIDs: []string{"sku-1", "sku-2"},
})
```

`New(baseURL, apiKey, tenantID, ...Option)` builds a client explicitly. Client options set
defaults (`WithApplication`, `WithNamespace`, `WithActor`, `WithHTTPClient`, `WithRetry`), and
call options override them per call (`ForApplication`, `InNamespace`, `InGlobalScope`,
`IncludeGlobal`, `AsActor`, `WithIfNoneMatch`, `WithRequestID`). Every method takes a
`context.Context` first.

**Render safely.** Review titles and bodies are user input: escape them when you render them
(`html/template` does), for example `{{ .Review.Title }}` rather than building HTML by hand.

**Moderation.** `Reviews.Publish`, `Reviews.ApproveRevision` and `Media.Approve` take the review's
`Version` and `MediaVersion` as the moderator saw them. A review that changed since then answers
`octoreview.IsReviewChanged(err)`: reload it and show the new content.

## Store ratings

`Ratings.Aggregate` is the namespace rating aggregate: one summary over every entity of a
namespace, such as a store's products (server 1.3.0 or newer; an older server's 404 says so). It
needs a namespace, and one client serves every store when you pass the store per call:

```go
store := octoreview.InNamespace("store", storeID)
products, err := client.Ratings.Aggregate(ctx, octoreview.AggregateRatingsParams{EntityType: "product"}, store)
// products.RatingAverage: two decimals, or nil while the store has no published review
split, err := client.Ratings.Aggregate(ctx, octoreview.AggregateRatingsParams{GroupBy: octoreview.GroupByEntityType}, store)
// split.Groups: one per entity type, in codepoint order
```

Without a namespace (on the client or the call), or with `InGlobalScope`, it returns an error and
sends nothing. Each published review weighs the same, so the average is not the mean of the
products' averages. Inactive entities count, and global entities never do. Label
`EntityType: "product"` as an average product rating; it is not a seller rating.

Its cost grows with the store's entity count, so never fetch it once per page view. Instead,
cache each answer for up to 60 seconds and revalidate with `WithIfNoneMatch`. Key the cache by
everything that changes the answer:

```go
sum := sha256.Sum256([]byte(apiKey))
fingerprint := hex.EncodeToString(sum[:8]) // never the key itself

type cached struct {
	at    time.Time
	value *octoreview.RatingAggregate
}

var (
	mu    sync.Mutex
	cache = map[string]cached{}
)

func storeRating(ctx context.Context, storeID, entityType string) (*octoreview.RatingAggregate, error) {
	// A JSON array: store ids may contain any delimiter. The last item is GroupBy (none here).
	raw, _ := json.Marshal([]any{baseURL, fingerprint, tenantID, applicationID, "store", storeID, entityType, nil})
	key := string(raw)
	mu.Lock()
	hit, ok := cache[key]
	mu.Unlock()
	if ok && time.Since(hit.at) < time.Minute {
		return hit.value, nil
	}
	opts := []octoreview.CallOption{octoreview.InNamespace("store", storeID)}
	if ok && hit.value.ETag != "" {
		opts = append(opts, octoreview.WithIfNoneMatch(hit.value.ETag))
	}
	value, err := client.Ratings.Aggregate(ctx, octoreview.AggregateRatingsParams{EntityType: entityType}, opts...)
	if ok && errors.Is(err, octoreview.ErrNotModified) {
		value, err = hit.value, nil // unchanged: reuse the stored result
	}
	if err != nil {
		return nil, err
	}
	mu.Lock()
	cache[key] = cached{time.Now(), value}
	mu.Unlock()
	return value, nil
}
```

A timed-out aggregate returns an `*APIError` with `CodeQueryTimeout` (503) after the usual
retries; narrow it with `EntityType`. The server's
[spec section 5.1](https://github.com/octoverse-id/octoreview/blob/main/docs/spec.md#51-entities)
has the full rules.

## Uploads

```go
media, err := client.Media.UploadFile(ctx, review.ID, "photo.jpg")            // type and size from the file
media, err := client.Media.UploadBytes(ctx, review.ID, data, "image/png")
media, err := client.Media.UploadStream(ctx, review.ID, file, "video/mp4", size,
	octoreview.WithProgress(func(sent, total int64) { /* ... */ }))
```

Each runs intent, PUT and complete and returns the ready media. The PUT goes to the signed
`upload.url` through a separate HTTP client (`WithUploadHTTPClient`) with only the headers the
server returned and an explicit `Content-Length`. It never sends the service key, tenant or
namespace headers, follows no redirects, and streams large videos. Failed PUTs are retried on
the same URL until it expires, and a terminal failure deletes the pending media.
`complete` retries on 503, `complete_in_progress` and `upload_changed`. Errors are
`*octoreview.UploadError` with `Stage` (`intent`, `put`, `complete`), the media and review ids,
`UploadExpiresAt`, request ids and, for a failed PUT, the storage provider's code and a fix;
never the signed URL.

The server publishes the bytes you send, so a phone photo keeps its GPS position. Strip it first,
for example by decoding and re-encoding the photo with `image/jpeg` (apply its EXIF orientation
before you do).

Browsers can upload directly: create the intent with `Media.CreateUpload` on your server, hand
`upload.url` and `upload.headers` to the browser, then call `Media.Complete`.

## Webhooks

```go
func handler(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	event, err := octoreview.VerifyWebhook(body, r.Header.Get(octoreview.SignatureHeader), secret)
	if err != nil {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}
	switch event.Type {
	case octoreview.EventEntityRatingChanged:
		rating, _ := event.RatingChanged() // replace your stored summary
		_ = rating
	case octoreview.EventAuthorErased:
		erased, _ := event.AuthorErased() // delete your copies of this author's data
		_ = erased
	}
	w.WriteHeader(http.StatusNoContent)
}
```

`VerifyWebhook` (also `client.Webhooks.Verify`) checks `X-Octoreview-Signature` in constant time
with a 300 s tolerance, then decodes the event. Deduplicate on `event.ID`: delivery is at least
once.

## Quickstart

With the server's compose stack running (`make up && make dev-env` in the server repository):

```sh
go run ./examples/quickstart path/to/.octoreview-dev.env
```

It creates a review, uploads a photo, and prints the review id, the rating summary and the photo
URL. CI runs it against the pinned server image.

## Errors

API errors are `*octoreview.APIError` (`AsAPIError`, `IsCode`, `IsNotFound`): HTTP status,
`Code` (a `Code...` constant), `Message` ending with the fix, `Details`, `RequestID`, `DocURL`,
`Retryable` and `RetryAfter`. Network failures are `*octoreview.TransportError`. Neither ever
contains the API key, a query string or a token path segment.

A read called with `WithIfNoneMatch(result.ETag)` returns `octoreview.ErrNotModified` while the
resource is unchanged.

## Retries

Each method's retry class comes from the server's `docs/sdk-surface.yaml`. Retries back off and
honor `Retry-After` up to `WithRetry`'s bound (default 3 attempts, 30 s).

<!-- retry-table:start -->
| Retry class | Behavior | Methods |
| --- | --- | --- |
| `safe` | a read: retried on timeouts, 503 and 429, honoring Retry-After | `AuditLogs.List`, `Entities.Get`, `Entities.List`, `Entities.Lookup`, `Health.Live`, `Health.Ready`, `Media.List`, `Ratings.Aggregate`, `Ratings.ForEntity`, `Ratings.Query`, `Reviews.GetRevision`, `Reviews.Get`, `Reviews.List`, `Settings.Get` |
| `idempotent` | repeats to the same state: retried like a read | `Authors.Erase`, `Entities.Deactivate`, `Entities.Update`, `Entities.Upsert`, `Media.Complete`, `Media.Delete`, `Media.Reject`, `Settings.Put` |
| `keyed` | idempotent with its `ClientUploadID`, which the SDK fills in: retried like a read | `Media.CreateUpload` |
| `unsafe` | never retried; after a lost response, read the resource to learn the outcome | `Media.Approve`, `Reviews.ApproveRevision`, `Reviews.Create`, `Reviews.Hide`, `Reviews.Publish`, `Reviews.RejectRevision`, `Reviews.Reject`, `Reviews.Remove`, `Reviews.Update` |
<!-- retry-table:end -->

## Working on this repository

Read [`AGENTS.md`](AGENTS.md) first (humans too): it holds the rules, gates and development
pipeline. `make help` lists the targets; `make check` is the fast gate, and it includes the
offline contract gate against the vendored server contract
([`docs/architecture.md`](docs/architecture.md)). `make integration` runs the quickstart and the
integration suite against the pinned server image, with local and S3 (RustFS) media (needs
Docker).

## License

[Apache License 2.0](LICENSE).
