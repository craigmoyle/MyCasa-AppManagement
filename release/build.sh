#!/usr/bin/env bash
# Builds linux-amd64-casaos-app-management-<version>.tar.gz with the same layout as the upstream release asset
# (upstream: goreleaser). amd64 only; binaries are not UPX-packed.
# The asset holds casaos-app-management and appfile2compose (post-build hook upstream) plus the build/ tree.
#
# Local, reproducible build:
#   docker run --rm --platform linux/amd64 -e GOTOOLCHAIN=go1.26.12 -e GOFLAGS=-buildvcs=false \
#     -e COMMIT="$(git rev-parse HEAD)" -e SOURCE_DATE_EPOCH="$(git log -1 --format=%ct)" \
#     -v "$PWD":/src -w /src golang:1 release/build.sh
# Output: dist/linux-amd64-casaos-app-management-<version>.tar.gz and .sha256
set -euo pipefail
cd "$(dirname "$0")/.."

VERSION="${VERSION:-$(cat release/VERSION)}"
COMMIT="${COMMIT:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
# commit time (not wall clock) keeps the binary and tar mtimes reproducible
SOURCE_DATE_EPOCH="${SOURCE_DATE_EPOCH:-$(git log -1 --format=%ct 2>/dev/null || date +%s)}"
DATE="$(date -u -d "@${SOURCE_DATE_EPOCH}" +%Y-%m-%dT%H:%M:%SZ)"
NAME="linux-amd64-casaos-app-management-${VERSION}"

# codegen/ is generated, not committed (upstream: `go generate`). Same generator version; the message bus spec is
# pinned to the tag the installer ships (upstream fetched the moving `main`) and checked against a known hash.
OAPI="github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0"
MB_SPEC_URL="https://raw.githubusercontent.com/IceWhaleTech/CasaOS-MessageBus/v0.4.4-3-alpha2/api/message_bus/openapi.yaml"
MB_SPEC_SHA256="cd1f3491f235cfb1233c1e2c5e44fe78d4f3be8f845084ea151b1113b0ddf54e"
rm -rf codegen && mkdir -p codegen/message_bus
go run "$OAPI" -generate types,server,spec -package codegen api/app_management/openapi.yaml > codegen/app_management_api.go
mb_spec="$(mktemp)"
curl -fsSL "$MB_SPEC_URL" -o "$mb_spec"
echo "${MB_SPEC_SHA256}  ${mb_spec}" | sha256sum -c -
go run "$OAPI" -generate types,client -package message_bus "$mb_spec" > codegen/message_bus/api.go
rm -f "$mb_spec"

rm -rf dist && mkdir -p "dist/stage"
cp -a build dist/stage/build
mkdir -p dist/stage/build/sysroot/usr/bin

# same flags as upstream's goreleaser config (static, musl/netgo/osusergo tags)
FLAGS=(-trimpath -tags 'musl netgo osusergo' -ldflags "-s -w -extldflags '-static' -X main.commit=${COMMIT} -X main.date=${DATE}")
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build "${FLAGS[@]}" -o dist/stage/build/sysroot/usr/bin/casaos-app-management .
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build "${FLAGS[@]}" -o dist/stage/build/sysroot/usr/bin/appfile2compose ./cmd/appfile2compose

# files and symlinks only (no directory entries), like the upstream archive
(cd dist/stage && find build \( -type f -o -type l \) -print0 | LC_ALL=C sort -z |
  tar --null --no-recursion --owner=0 --group=0 --numeric-owner \
      --mtime="@${SOURCE_DATE_EPOCH}" -T - -cf - | gzip -9n) > "dist/${NAME}.tar.gz"

(cd dist && sha256sum "${NAME}.tar.gz" > "${NAME}.tar.gz.sha256")
rm -rf dist/stage
ls -l dist
