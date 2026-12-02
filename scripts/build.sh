#!/usr/bin/env bash
# Build the web UI into internal/webui/dist, then llbox for one or all
# platforms. Usage: scripts/build.sh [--all] [--version vX.Y.Z]
set -euo pipefail
cd "$(dirname "$0")/.."
version="dev"
all=0
while [ $# -gt 0 ]; do
  case "$1" in
    --all) all=1 ;;
    --version) version="$2"; shift ;;
    *) echo "unknown flag $1" >&2; exit 2 ;;
  esac
  shift
done

(cd web && npm ci --no-audit --no-fund && npx tsc -b && npx vite build)

ldflags="-s -w -X main.version=$version"
# The default remote catalog (the repository's catalog/index.yaml, served raw).
LLBOX_CATALOG_URL="${LLBOX_CATALOG_URL-https://raw.githubusercontent.com/amenyxia/llbox/main/catalog/index.yaml}"
if [ -n "${LLBOX_CATALOG_URL:-}" ]; then
  ldflags="$ldflags -X github.com/amenyxia/llbox/internal/catalog.defaultCatalog=$LLBOX_CATALOG_URL"
fi
if [ "$all" = 1 ]; then
  mkdir -p dist
  for os in linux darwin windows; do for arch in amd64 arm64; do
    ext=""; [ "$os" = windows ] && ext=".exe"
    GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "dist/llbox-$os-$arch$ext" ./cmd/llbox
  done; done
  ls -lh dist
else
  CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o llbox ./cmd/llbox
  echo "built ./llbox ($version)"
fi
