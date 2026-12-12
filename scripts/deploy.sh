#!/usr/bin/env bash
# Cross-compile llbox (linux/amd64 and darwin/arm64) into /tmp/llbox-deploy and
# deploy to desktop (local), server, and/or mac with atomic binary replacement.
#
# Usage:
#   scripts/deploy.sh [--skip-ui] [--hotswap] [--version vX.Y.Z] [desktop|server|mac|all ...]
set -euo pipefail
cd "$(dirname "$0")/.."

DEPLOY_DIR="${DEPLOY_DIR:-/tmp/llbox-deploy}"
SERVER_HOST="${SERVER_HOST:-server}"
SERVER_BIN="${SERVER_BIN:-/usr/local/bin/llbox}"
MAC_HOST="${MAC_HOST:-mac}"
MAC_BIN="${MAC_BIN:-/usr/local/bin/llbox}"

skip_ui=0
hotswap=0
version="dev"
targets=()

usage() {
  sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'
}

while [ $# -gt 0 ]; do
  case "$1" in
    --skip-ui) skip_ui=1 ;;
    --hotswap) hotswap=1 ;;
    --version)
      [ $# -ge 2 ] || { echo "--version requires an argument" >&2; exit 2; }
      version="$2"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    desktop|server|mac)
      targets+=("$1")
      ;;
    all)
      targets+=(desktop server mac)
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
  shift
done

if [ "$skip_ui" = 0 ]; then
  ./scripts/build.sh --version "$version"
fi

ldflags="-s -w -X main.version=$version"
LLBOX_CATALOG_URL="${LLBOX_CATALOG_URL-https://raw.githubusercontent.com/amenyxia/llbox/main/catalog/index.yaml}"
if [ -n "${LLBOX_CATALOG_URL:-}" ]; then
  ldflags="$ldflags -X github.com/amenyxia/llbox/internal/catalog.defaultCatalog=$LLBOX_CATALOG_URL"
fi

mkdir -p "$DEPLOY_DIR"
for pair in "linux/amd64" "darwin/arm64"; do
  os="${pair%/*}"
  arch="${pair#*/}"
  out="$DEPLOY_DIR/llbox-$os-$arch"
  echo "building $os/$arch -> $out"
  GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 go build -trimpath -ldflags "$ldflags" -o "$out" ./cmd/llbox
done

if [ "${#targets[@]}" = 0 ]; then
  echo "built artifacts in $DEPLOY_DIR (pass desktop, server, mac, or all to deploy)"
  exit 0
fi

trigger_local_hotswap() {
  if [ -n "${LLBOX_API_KEY:-}" ]; then
    local url="${LLBOX_URL:-http://127.0.0.1:8470}"
    if curl -fsS -X POST -H "Authorization: Bearer $LLBOX_API_KEY" "$url/api/v2/system/hotswap" >/dev/null; then
      echo "triggered hotswap via $url"
      return 0
    fi
  fi
  for sock in "${XDG_DATA_HOME:-$HOME/.local/share}/llbox/control.sock" "/var/lib/llbox/control.sock"; do
    if [ -S "$sock" ] && curl --unix-socket "$sock" -fsS -X POST "http://localhost/api/v2/system/hotswap" >/dev/null 2>&1; then
      echo "triggered hotswap via $sock"
      return 0
    fi
  done
  return 1
}

restart_linux_local() {
  if systemctl --user is-active --quiet llbox 2>/dev/null || systemctl --user cat llbox >/dev/null 2>&1; then
    systemctl --user restart llbox
  elif systemctl is-active --quiet llbox 2>/dev/null || systemctl cat llbox >/dev/null 2>&1; then
    sudo systemctl restart llbox
  else
    echo "warning: no local systemd llbox service found; binary replaced only" >&2
  fi
}

deploy_desktop() {
  local src="$DEPLOY_DIR/llbox-linux-amd64"
  local bin="${DESKTOP_BIN:-}"
  if [ -z "$bin" ]; then
    if [ -e "$HOME/.local/bin/llbox" ] || [ ! -e "/usr/local/bin/llbox" ]; then
      bin="$HOME/.local/bin/llbox"
    else
      bin="/usr/local/bin/llbox"
    fi
  fi
  local dir
  dir="$(dirname "$bin")"
  mkdir -p "$dir" 2>/dev/null || sudo mkdir -p "$dir"
  if [ -w "$dir" ]; then
    cp "$src" "${bin}.new"
    chmod 0755 "${bin}.new"
    mv -f "${bin}.new" "$bin"
  else
    sudo cp "$src" "${bin}.new"
    sudo chmod 0755 "${bin}.new"
    sudo mv -f "${bin}.new" "$bin"
  fi
  echo "installed desktop binary -> $bin"
  if [ "$hotswap" = 1 ] && trigger_local_hotswap; then
    return 0
  fi
  restart_linux_local
}

deploy_remote_linux() {
  local host="$1"
  local bin="$2"
  local src="$DEPLOY_DIR/llbox-linux-amd64"
  local tmp="/tmp/llbox-upload.$$"
  scp -q "$src" "${host}:${tmp}"
  ssh "$host" bash -s -- "$tmp" "$bin" "$hotswap" "${LLBOX_URL:-}" "${LLBOX_API_KEY:-}" <<'EOF'
set -euo pipefail
tmp="$1"; bin="$2"; hotswap="$3"; api_url="$4"; api_key="$5"
dir="$(dirname "$bin")"
mkdir -p "$dir" 2>/dev/null || sudo mkdir -p "$dir"
chmod 0755 "$tmp"
if [ -w "$dir" ]; then
  mv -f "$tmp" "${bin}.new"
  mv -f "${bin}.new" "$bin"
else
  sudo mv -f "$tmp" "${bin}.new"
  sudo mv -f "${bin}.new" "$bin"
fi
if [ "$hotswap" = 1 ]; then
  if [ -n "$api_key" ]; then
    url="${api_url:-http://127.0.0.1:8470}"
    if curl -fsS -X POST -H "Authorization: Bearer $api_key" "$url/api/v2/system/hotswap" >/dev/null; then
      exit 0
    fi
  fi
  for sock in "${XDG_DATA_HOME:-$HOME/.local/share}/llbox/control.sock" "/var/lib/llbox/control.sock"; do
    if [ -S "$sock" ] && curl --unix-socket "$sock" -fsS -X POST "http://localhost/api/v2/system/hotswap" >/dev/null 2>&1; then
      exit 0
    fi
  done
fi
if systemctl --user is-active --quiet llbox 2>/dev/null || systemctl --user cat llbox >/dev/null 2>&1; then
  systemctl --user restart llbox
elif systemctl is-active --quiet llbox 2>/dev/null || systemctl cat llbox >/dev/null 2>&1; then
  sudo systemctl restart llbox
fi
EOF
  echo "deployed linux/amd64 -> ${host}:${bin}"
}

deploy_remote_mac() {
  local host="$1"
  local bin="$2"
  local src="$DEPLOY_DIR/llbox-darwin-arm64"
  local tmp="/tmp/llbox-upload.$$"
  scp -q "$src" "${host}:${tmp}"
  ssh "$host" bash -s -- "$tmp" "$bin" "$hotswap" "${LLBOX_URL:-}" "${LLBOX_API_KEY:-}" <<'EOF'
set -euo pipefail
tmp="$1"; bin="$2"; hotswap="$3"; api_url="$4"; api_key="$5"
dir="$(dirname "$bin")"
mkdir -p "$dir" 2>/dev/null || sudo mkdir -p "$dir"
chmod 0755 "$tmp"
if [ -w "$dir" ]; then
  mv -f "$tmp" "${bin}.new"
  mv -f "${bin}.new" "$bin"
else
  sudo mv -f "$tmp" "${bin}.new"
  sudo mv -f "${bin}.new" "$bin"
fi
if [ "$hotswap" = 1 ]; then
  if [ -n "$api_key" ]; then
    url="${api_url:-http://127.0.0.1:8470}"
    if curl -fsS -X POST -H "Authorization: Bearer $api_key" "$url/api/v2/system/hotswap" >/dev/null; then
      exit 0
    fi
  fi
  for sock in "$HOME/Library/Application Support/llbox/control.sock" "/Library/Application Support/llbox/control.sock"; do
    if [ -S "$sock" ] && curl --unix-socket "$sock" -fsS -X POST "http://localhost/api/v2/system/hotswap" >/dev/null 2>&1; then
      exit 0
    fi
  done
fi
uid="$(id -u)"
if launchctl print "gui/${uid}/llbox" >/dev/null 2>&1; then
  launchctl kickstart -k "gui/${uid}/llbox"
elif launchctl print "system/llbox" >/dev/null 2>&1; then
  sudo launchctl kickstart -k "system/llbox"
fi
EOF
  echo "deployed darwin/arm64 -> ${host}:${bin}"
}

for target in "${targets[@]}"; do
  case "$target" in
    desktop) deploy_desktop ;;
    server)  deploy_remote_linux "$SERVER_HOST" "$SERVER_BIN" ;;
    mac)     deploy_remote_mac "$MAC_HOST" "$MAC_BIN" ;;
  esac
done
