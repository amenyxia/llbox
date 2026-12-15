#!/usr/bin/env bash
set -euo pipefail

DATA_DIR="${LLBOX_DATA_DIR:-/data}"
mkdir -p "$DATA_DIR"

if [ ! -f "$DATA_DIR/config.yaml" ]; then
  cat > "$DATA_DIR/config.yaml" <<'EOF'
listen:
  llbox: 0.0.0.0:8470
  gateway: 0.0.0.0:8471
EOF
fi

exec /usr/local/bin/llbox "$@"
