#!/usr/bin/env bash
set -euo pipefail

BIN="${ROSARIAD_BIN:-./bin/rosariad}"
DB_PATH="${ROSARIA_LAN_DB:-./data/lan_devnet.db}"

if [[ ! -x "$BIN" ]]; then
  echo "Building rosariad..."
  go build -o "$BIN" ./cmd/rosariad
fi

mkdir -p "$(dirname "$DB_PATH")"
echo "Starting RosariaConnect LAN node (192.168.x.x / mDNS auto-discovery)..."
exec "$BIN" node --devnet --lan --db "$DB_PATH" --listen /ip4/0.0.0.0/tcp/19777
