# Contributing

Thanks for contributing to cpumon. Small, focused PRs land fastest.

## Setup

```sh
make build   # debug build
make run     # build + run
```

Use the Go version in `go.mod` on Linux. The test suite uses fixtures; checking live hardware readings requires a machine with supported sensors.

## Development

- **Zero external deps** - stdlib only. New dependencies need a strong justification in the PR.
- **Linux only** - this project targets `/sys`, `/proc`, hwmon, and sensors.
- Keep changes small and scoped. No unrelated refactors.
- Run `make test` for the Go suite and release regressions.

## Lint & Format

```sh
make lint   # go vet + golangci-lint
make check  # fmt + fix + lint, auto-fixes
```

Branch pushes and pull requests run `make check` when they change Go files, `go.mod`, or `go.sum`. Release tags still run the full check. Commit any fixes it makes: CI fails if the check changes tracked files.

## Commits

Follow [Conventional Commits](https://www.conventionalcommits.org/):

```
fix(db): resolve connection pool leak
feat(ui): add dark mode
chore(release): bump version to 0.2.6
```

One logical change per commit. Lowercase, no trailing period.

## Pull Requests

- Keep the PR description template filled in: What & Why, Verification, Breaking Changes.
- Link the issue you close (`Closes #123`).
- Run `make lint` and verify on real hardware before requesting review.

## Release

From a clean, pushed `main`, run `make release RELEASE_VERSION=vX.Y.Z` (replace `X.Y.Z` with the new version). This pushes the tag. You can also push a new `vX.Y.Z` tag directly on a commit reachable from `main`. Pushing a branch, moving a tag, or deleting one does not publish a release.

Actions checks the tagged commit, publishes the Linux amd64 and arm64 binaries and `checksums.txt` to GitHub Releases, then updates `cpumon` on AUR. Do not move or recreate the tag.

If AUR publication fails for a reason outside the repository, such as a network error or a wrong secret, use **Re-run failed jobs** on the original run. A re-run [uses the tagged commit](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs), so it cannot pick up a workflow or script fix. In that case, fix `main` for the next release and publish the existing tag from an Arch machine whose SSH key can update the AUR package:

```sh
bash scripts/aur.sh vX.Y.Z "$(git rev-parse 'vX.Y.Z^{commit}')" \
  "$(mktemp -d)/cpumon-aur" ssh://aur@aur.archlinux.org/cpumon.git
```

**One-time setup:**

1. Enable Actions and [create an environment](https://docs.github.com/en/actions/how-tos/deploy/configure-and-manage-deployments/manage-environments) named `aur`. Under deployment branches and tags, allow only **tags** matching `v*`.
2. Register a dedicated SSH public key on the AUR account that can update `cpumon` (see [Arch's AUR submission guide](https://wiki.archlinux.org/title/AUR_submission_guidelines#Authentication)). Store the private key as the `AUR_SSH_PRIVATE_KEY` **environment secret** in `aur`. The key must work without an interactive passphrase.
3. [Create a tag ruleset](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-rulesets/creating-rulesets-for-a-repository) for `v*` to restrict creation to release maintainers and block updates and deletion. The workflow in the tagged commit controls publication.
