#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 2 ]]; then
	printf 'Usage: %s TAG COMMIT\n' "$0" >&2
	exit 1
fi

tag=$1
commit=$2
version=${tag#v}
ldflags="-s -w -X main.version=$version -X main.commit=$commit"

export CGO_ENABLED=0 GOOS=linux

mkdir -p dist
GOARCH=amd64 go build -trimpath -ldflags="$ldflags" -buildmode=pie -o dist/cpumon-linux-amd64 .
GOARCH=arm64 go build -trimpath -ldflags="$ldflags" -buildmode=pie -o dist/cpumon-linux-arm64 .

cd dist
sha256sum cpumon-linux-amd64 cpumon-linux-arm64 >checksums.txt
sha256sum --check --strict checksums.txt
