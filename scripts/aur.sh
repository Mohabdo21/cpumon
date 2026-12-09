#!/usr/bin/env bash
set -euo pipefail

tag=${1-}
expected_commit=${2-}
aur_dir=${3:?Expected AUR checkout directory}
aur_repo=${4:?Expected AUR remote URL}
template_dir=$(cd "$(dirname "${BASH_SOURCE[0]}")/../aur" && pwd)

if [[ ! $tag =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
	echo "Expected release tag vX.Y.Z with no leading zeroes" >&2
	exit 1
fi
if [[ ! $expected_commit =~ ^[0-9a-f]{40}$ ]]; then
	echo "Expected the release commit SHA" >&2
	exit 1
fi
if [[ ! -d $aur_dir ]]; then
	git clone --branch master "$aur_repo" "$aur_dir"
fi
if [[ $(git -C "$aur_dir" remote get-url origin) != "$aur_repo" ]]; then
	echo "AUR checkout has an unexpected origin" >&2
	exit 1
fi
git -C "$aur_dir" fetch origin master
current_info=$(git -C "$aur_dir" show origin/master:.SRCINFO)
current_ver=$(awk '$1 == "pkgver" && $2 == "=" {print $3}' <<<"$current_info")
current_epoch=$(awk '$1 == "epoch" && $2 == "=" {print $3}' <<<"$current_info")
current_epoch=${current_epoch:-0}
if [[ ! $current_ver =~ ^[[:alnum:]_.+]+$ || ! $current_epoch =~ ^[0-9]+$ ]]; then
	echo "Invalid published AUR version metadata" >&2
	exit 1
fi
version=${tag#v}
comparison=$(vercmp "0:$version" "$current_epoch:$current_ver")
if [[ ! $comparison =~ ^-?[0-9]+$ ]]; then
	echo "Invalid vercmp output" >&2
	exit 1
fi
if ((comparison <= 0)); then
	echo "AUR already has $current_epoch:$current_ver; skipping $tag"
	exit 0
fi
git -C "$aur_dir" merge --ff-only origin/master

work_dir=$(mktemp -d "${TMPDIR:-/tmp}/cpumon-aur.XXXXXX")
trap 'rm -rf "$work_dir"' EXIT
cp "$template_dir/PKGBUILD" "$template_dir/cpumon.install" "$work_dir/"
sed -i -e "s/^pkgver=.*/pkgver=$version/" -e 's/^pkgrel=.*/pkgrel=1/' "$work_dir/PKGBUILD"
(
	cd "$work_dir"
	sums=$(makepkg -g)
	checksum_pattern="^sha256sums=\('[0-9a-f]{64}'\)$"
	if [[ ! $sums =~ $checksum_pattern ]]; then
		echo "Invalid source checksum output" >&2
		exit 1
	fi
	source_commit=$(git -C cpumon rev-parse --verify "refs/tags/$tag^{commit}")
	if [[ $source_commit != "$expected_commit" ]]; then
		echo "Source tag $tag does not match release commit $expected_commit" >&2
		exit 1
	fi
	sed -i "s/^sha256sums=.*/$sums/" PKGBUILD
	makepkg --printsrcinfo >.SRCINFO
)
cp "$work_dir/PKGBUILD" "$work_dir/.SRCINFO" "$work_dir/cpumon.install" "$aur_dir/"
echo "Prepared AUR metadata for $tag"
git -C "$aur_dir" add PKGBUILD .SRCINFO cpumon.install
if ! git -C "$aur_dir" diff --cached --quiet -- PKGBUILD .SRCINFO cpumon.install; then
	git -C "$aur_dir" commit -m "chore(aur): update to $tag" -- PKGBUILD .SRCINFO cpumon.install
fi
git -C "$aur_dir" push origin HEAD:master
