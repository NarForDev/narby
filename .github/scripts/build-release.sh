#!/usr/bin/env bash
# Cross-compiles narby for every release platform into dist/ with the version
# stamped in, then writes dist/SHA256SUMS. Run from the repository root:
#   .github/scripts/build-release.sh 0.2.0
set -euo pipefail

version="${1:?usage: build-release.sh <version>}"
case "$version" in
  *[!A-Za-z0-9.+_-]* | [!0-9]*) echo "invalid version '$version': use something like 0.2.0 or 0.2.0-rc.1" >&2; exit 2 ;;
esac

rm -rf dist
mkdir dist
for target in windows/amd64 windows/arm64 linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do
  goos="${target%/*}" goarch="${target#*/}"
  name="narby_${version}_${goos}_${goarch}"
  if [ "$goos" = windows ]; then name="$name.exe"; fi
  CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" \
    go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/$name" ./cmd/narby
  echo "built dist/$name"
done
(cd dist && sha256sum narby_* > SHA256SUMS)
echo "wrote dist/SHA256SUMS"
