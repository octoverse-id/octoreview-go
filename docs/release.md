# Release runbook

Releases of octoreview-go are cut from `main` through a dedicated PR and published by
`.github/workflows/publish.yml` when the tag is pushed.

## Invariants

- A release PR is named `release/<version>` and only bumps the version and moves the
  `[Unreleased]` CHANGELOG entries under the new version heading. The version lives in
  `version.go` (`const Version`, sent in the User-Agent); `make version-check` fails until it and
  a `## [<version>] - <date>` CHANGELOG heading agree, and always on a `-dev` version.
- The tag `v<version>` is created on the merge commit of that PR after its CI is green.
- Release tags never move: the `release tags: never move` ruleset rejects re-pointing or
  force-pushing a `v*` tag, admins included. Only repo admins can delete a wrong tag
  (`release tags: deletion is admin-only`), and the version is then re-cut, not re-used.
- `make release-check` must pass on the release commit.
- Before the tag exists, never ask proxy.golang.org for the version itself: no
  `go list -m github.com/octoverse-id/octoreview-go@vX.Y.Z`, no `go get …@vX.Y.Z`, no
  `/@v/vX.Y.Z.info`. The proxy caches the not-found for up to 30 minutes, and the publish run
  then waits that long (the first `v0.2.0` run failed this way, before the wait existed). To show
  a version is unpublished, read the version list
  (`https://proxy.golang.org/github.com/octoverse-id/octoreview-go/@v/list`) or
  `git ls-remote --tags origin`.

## Steps

1. Open an issue for the release and a `release/<version>` branch from `main`.
2. Bump the version and update `CHANGELOG.md`; open the PR with `Closes #<issue-number>`.
   `make version-check` passes on the branch.
3. Merge when CI is green and `make release-check` passes on the merge commit, then wait for
   that commit's CI run on `main`. Tag the merge commit `v<version>` and push the tag.
4. The tag starts `.github/workflows/publish.yml`. Before checking out the tree it refuses a
   commit that is not on `main` or has no green CI push run on `main`; then it refuses stamps
   that disagree with the tag (`scripts/version-check.sh`) and a commit that is not the release
   merge (`scripts/check-release-merge.sh`). It makes proxy.golang.org fetch the tag
   (`go mod download`, which also checks the checksum database) and creates the GitHub release
   from the CHANGELOG section (`scripts/release-notes.sh`), marked pre-release for `-rc.N`. The
   fetch retries for up to 35 minutes: every 30 seconds for 3 minutes, then every 2 minutes.
   That outlasts the proxy's cache of a not-found, which lasts up to 30 minutes.
5. A failed run is re-run from the Actions tab, never re-tagged. If the tag itself is wrong, the
   version is burned and the next one is cut: a module version, once fetched, is cached by the
   proxy and recorded in the checksum database for good.

`make release-tooling-check` (part of `make check`) proves the three scripts pass and fail as
documented, against real merge commits.

## Rehearsing a release

Run the Publish workflow from `main` (Actions, "Run workflow"). It runs the main and CI gates
and extracts the `[Unreleased]` notes (or, right after a release, the newest section), but skips
the two release-commit checks, the proxy fetch and the GitHub release. Rehearse after changing
`publish.yml` or the release scripts.

## Who can publish

Anyone who can push a `v*` tag. GitHub loads `publish.yml` from the pushed tag, so the gates
above guard against mistakes, not against someone with write access, who could push a tag whose
workflow skips them. The `release tags: never move` and `release tags: deletion is admin-only`
rulesets keep a published tag in place.
