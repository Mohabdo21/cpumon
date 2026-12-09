#!/usr/bin/env bash
set -euo pipefail

error() {
	printf '%s\n' "$*" >&2
	exit 1
}

valid_version() {
	[[ "$1" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]
}

suggest_version() {
	local tags tag latest="v0.0.0" base patch
	tags=$(git tag --merged HEAD --list 'v*' --sort=-version:refname)
	while IFS= read -r tag; do
		if valid_version "$tag"; then
			latest="$tag"
			break
		fi
	done <<<"$tags"
	base="${latest%.*}"
	patch="${latest##*.}"
	[ "${#patch}" -le 18 ] || error "Patch too large to suggest; specify vX.Y.Z explicitly."
	printf '%s.%s\n' "$base" "$((patch + 1))"
}

main() {
	[ "$#" -le 1 ] || error "Usage: scripts/release.sh [vX.Y.Z]"
	local version="${1:-}" status branch head remote_head existing input
	if [ -n "$version" ]; then
		valid_version "$version" || error "Version must match vX.Y.Z, got: $version"
	fi

	status=$(git status --porcelain --untracked-files=all)
	[ -z "$status" ] || error "Working tree has uncommitted changes. Commit or stash first."
	branch=$(git rev-parse --abbrev-ref HEAD)
	[ "$branch" = main ] || error "Releases must be cut from main, currently on '$branch'."
	head=$(git rev-parse HEAD)
	remote_head=$(git ls-remote --exit-code --refs origin refs/heads/main)
	remote_head="${remote_head%%[[:space:]]*}"
	[ "$head" = "$remote_head" ] || error "HEAD must match published origin/main. Push or update main first."

	if [ -z "$version" ]; then
		version=$(suggest_version)
		printf 'Press Enter to use %s, or type a different version: ' "$version"
		read -r input
		version="${input:-$version}"
	fi
	valid_version "$version" || error "Version must match vX.Y.Z, got: $version"

	existing=$(git tag --list "$version")
	[ -z "$existing" ] || error "Tag $version already exists locally. Choose a new version."
	existing=$(git ls-remote --tags origin "refs/tags/$version")
	[ -z "$existing" ] || error "Tag $version already exists on origin. Choose a new version."

	git tag -a "$version" "$head" -m "$version"
	git push --no-follow-tags origin "refs/tags/$version:refs/tags/$version"
	printf 'Pushed %s. GitHub Actions handles the release and AUR publication.\n' "$version"
}

main "$@"
