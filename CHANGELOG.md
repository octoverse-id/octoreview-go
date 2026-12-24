# Changelog

All notable changes to this project are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project
adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.1] - 2026-12-28

### Security

- An id of `.` or `..` returns an error and sends nothing. Behind a proxy that resolves path steps,
  `Media.Reject(ctx, reviewID, "..", ...)` rejected the review.

### Added

- The README says that uploaded photos keep their GPS position, and how to strip it.

## [0.2.0] - 2026-12-12

### Added

- `Ratings.Aggregate(ctx, AggregateRatingsParams{EntityType, GroupBy}, ...CallOption)`, the
  namespace rating aggregate (#31): one rating summary over every entity of a namespace, such as
  a store, optionally for one entity type or split by type (`GroupBy: GroupByEntityType`). It
  returns `*RatingAggregate`, with `RatingAggregateGroup` items in `Groups`. **Needs server
  `1.3.0` or newer.** An older server's 404 says so in the error message. It needs a namespace,
  on the client (`WithNamespace`) or per call (`InNamespace`); without one, or with
  `InGlobalScope`, it returns an error and sends nothing. It supports `WithIfNoneMatch`, and the
  README shows a 60-second cache keyed by every input.
- `CodeQueryTimeout` (`query_timeout`, 503, retryable): the server stopped a slow aggregate.

### Changed

- The integration suite runs against the server's `1.3.0` image (`SERVER_IMAGE`), and the
  vendored contract and fixtures come from its release merge (`13a32f9`). Since `1.0.0-rc.4` the
  server sends an `ETag`, and a 304 on `If-None-Match`, on review list and detail and the rating
  summary; the suite makes a conditional rating read and expects the 304 (`ErrNotModified`).
  The contract gate also checks the SDK's namespace lists against `requires_namespace` in the
  surface file and the namespace headers in the OpenAPI document.

## [0.1.0] - 2026-11-25

### Changed

- The integration suite runs against the server's `1.0.0-rc.3` image (`SERVER_IMAGE`), the
  release candidate `0.1.0` ships with, and the vendored contract and fixtures come from its
  release merge (`20aca25`).
- `Media.List` pages like every other list: `ListMediaParams.Page` sends `limit`/`offset`, and it
  returns `*List[Media]` (`Data` plus `Pagination`) instead of `[]Media`. The server's
  `listReviewMedia` answers the `{data, pagination}` envelope from
  `sha-c324de22fab81afd0770b283f1447d2eeb6376e9`, which `SERVER_IMAGE` now pins, and the vendored
  contract and fixtures come from that commit.

### Fixed

- `APIError.Details` is redacted like the message: every string, recursively (a free-form
  `details.reason` could carry a signed URL into logs).
- A 304 returns `*NotModifiedError` with the response's `RequestID`; `errors.Is(err,
  ErrNotModified)` still holds.
- `TransportError.Err` is never serialized (`json:"-"`): the HTTP client's `*url.Error` holds the
  signed upload URL, which JSON-logging an `UploadError` exposed.

### Added

- `.github/workflows/publish.yml` publishes a `vX.Y.Z` or `vX.Y.Z-rc.N` tag: it refuses a commit
  that is not a green commit on `main`, stamps that disagree with the tag (`make version-check`)
  and a commit that is not the release merge (`scripts/check-release-merge.sh`), then makes the
  Go module proxy fetch the tag and creates the GitHub release from the CHANGELOG section. A
  `workflow_dispatch` from `main` rehearses it. `make check` proves the release scripts
  (`make release-tooling-check`).
- `make integration` (and CI's `integration` job) also runs the quickstart and the suite with
  media on the RustFS S3 emulator, as the server's compose `s3` profile does.
- The client core: `New` and `FromEnv`, client defaults with per-call overrides (application,
  namespace, explicit global scope, `IncludeGlobal`), `User-Agent: octoreview-go/<version>`, and
  every REST operation of the server's `docs/sdk-surface.yaml` as
  `Client.<Resource>.<Method>(ctx, params)`, plus the `Ratings.Get` helper. Retries follow each
  operation's retry class with a bounded `Retry-After`; `Media.CreateUpload` generates its
  `ClientUploadID`. Reads expose `ETag` and accept `WithIfNoneMatch` (`ErrNotModified`). Errors
  are typed (`*APIError` with the 39 code constants, `*TransportError`) and never carry the API
  key, a query string or a token path segment.
- The contract gate checks the type each method decodes into against the schema the contract
  names for that operation's response, both directions (server spec section 18).
- Uploads: `Media.UploadFile`, `UploadBytes` and `UploadStream` (intent, PUT, complete). The PUT
  uses a separate redirect-refusing client with only the signed headers and an explicit
  `Content-Length`, retries on the same URL until it expires, and deletes the pending media on a
  terminal failure. `*UploadError` reports the stage, ids, request ids and the provider's code
  with a fix, never the signed URL. Progress, an injectable upload client and context
  cancellation are supported.
- Webhooks: `VerifyWebhook` / `client.Webhooks.Verify` (constant time, 300 s tolerance) and typed
  event decoding (`Review`, `Media`, `RatingChanged`, `AuthorErased`), checked against the
  vendored `events.md`.
- `examples/quickstart`, the integration suite (`make integration`, build tag `integration`)
  against the pinned server image, captured response fixtures (`make fixtures`) decoded
  offline, the real `integration` CI job, and the weekly `contract-drift` workflow.
- The offline contract gate against the vendored server contract (`make contract`,
  `make vendor-contract`), and real `lint`, `test (oldstable)`, `test (stable)`, `contract` and
  `vuln` CI jobs.
- Repository bootstrap: Apache-2.0 license, governance files (AGENTS.md, CONTRIBUTING,
  SECURITY, Code of Conduct), issue forms, PR template, Dependabot with auto-merge for minor and
  patch updates, `llms.txt` with a link check, rulesets mirror and export script, and a CI
  skeleton whose required job names are final (placeholder jobs are replaced as code lands).
