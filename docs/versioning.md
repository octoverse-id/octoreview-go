# Versioning policy

Octoreview Go SDK follows [Semantic Versioning 2.0.0](https://semver.org/spec/v2.0.0.html).

## Release line policy

This SDK ships `0.x` releases until the server's first consumer integration passes, then
`1.0.0`. octonomy-php's "no 0.x" rule is deliberately not copied.

## Go version

`go.mod` declares `go 1.24`. CI tests the two supported Go releases (`oldstable` and `stable`);
the directive moves only when the older of them no longer covers it, in a minor release.

## Server compatibility

| SDK | Server contract |
| --- | --- |
| unreleased (`main`) | `docs/openapi.yaml` at the commit in `testdata/contract/SOURCE` (server `1.3.0`); `Ratings.Aggregate` needs server `1.3.0` or newer |
| `0.2.1` | the same contract as `0.2.0`; its integration suite also passes against `1.4.1` |
| `0.2.0` | server `1.3.0` (`docs/openapi.yaml` at `13a32f9`); `Ratings.Aggregate` needs server `1.3.0` or newer |
| `0.1.0` | server `1.0.0-rc.3` (`docs/openapi.yaml` at `20aca25`); its integration suite also passes against `1.0.0-rc.4`, `1.0.0` and `1.2.0` |

## The server image CI runs against

`SERVER_IMAGE` in the Makefile pins the `integration` job to one published image of the
server: `ghcr.io/octoverse-id/octoreview:1.3.0`, the latest release (`0.1.0` shipped against
`1.0.0-rc.3`; `1.0.0-rc.4` added ETag/304 on review and rating reads; `1.3.0` added the namespace
rating aggregate). Between releases
it may pin a `sha-<commit>` image of the server's `main` branch instead. A bump PR moves it (and refreshes
`testdata/contract` and `testdata/fixtures` with `make vendor-contract SERVER=<commit>` and
`make fixtures`). The weekly `contract-drift`
workflow runs the same suite against `:edge` and opens an issue when it fails.

## Rules

- Pre-1.0 breaking changes need a CHANGELOG migration note with before/after code.
- `docs/versioning.md` keeps a server/SDK compatibility table once the first release exists.
- Deprecated fields and methods keep working, with a warning, for at least one minor release.
- Version bumps and tags happen only in a `release/<version>` PR (see `docs/release.md`).
