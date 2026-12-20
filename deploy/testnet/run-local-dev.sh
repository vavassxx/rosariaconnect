#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

ROSARIAD_BIN="${ROSARIAD_BIN:-./bin/rosariad}"
DEMO_WALL_BIN="${DEMO_WALL_BIN:-./bin/demo_wall}"
DATA_DIR="${ROSARIA_LOCAL_DIR:-./data/local-dev}"
RPC_ADDR="${ROSARIA_RPC_ADDR:-127.0.0.1:19778}"
P2P_LISTEN="${ROSARIA_P2P_LISTEN:-/ip4/127.0.0.1/tcp/19777}"
WEB_LISTEN="${ROSARIA_WEB_LISTEN:-127.0.0.1:8080}"
MINE_INTERVAL="${ROSARIA_MINE_INTERVAL:-15s}"

if [[ ! -x "$ROSARIAD_BIN" ]]; then
  echo "Building rosariad..."
  mkdir -p "$(dirname "$ROSARIAD_BIN")"
  go build -o "$ROSARIAD_BIN" ./cmd/rosariad
fi
if [[ ! -x "$DEMO_WALL_BIN" ]]; then
  echo "Building demo_wall..."
  mkdir -p "$(dirname "$DEMO_WALL_BIN")"
  go build -o "$DEMO_WALL_BIN" ./examples/demo_wall
fi

mkdir -p "$DATA_DIR"
KEY_FILE="$DATA_DIR/miner.json"
if [[ ! -f "$KEY_FILE" ]]; then
  "$ROSARIAD_BIN" keygen >"$KEY_FILE"
  chmod 600 "$KEY_FILE"
fi

MINER_PUB="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["pub"])' "$KEY_FILE")"

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
}
trap cleanup EXIT INT TERM

"$ROSARIAD_BIN" node --devnet \
  --db "$DATA_DIR/chain.db" \
  --listen "$P2P_LISTEN" \
  --rpc-addr "$RPC_ADDR" \
  --mine-pub "$MINER_PUB" \
  --mine-interval "$MINE_INTERVAL" \
  >"$DATA_DIR/node.out.json" 2>"$DATA_DIR/node.err.log" &
PIDS+=($!)

for _ in $(seq 1 40); do
  if grep -q '"rpc_addr"' "$DATA_DIR/node.out.json" 2>/dev/null; then
    break
  fi
  sleep 0.2
done

"$DEMO_WALL_BIN" \
  --listen "$WEB_LISTEN" \
  --rpc "http://$RPC_ADDR" \
  --tip-pubkey "$MINER_PUB" \
  >"$DATA_DIR/web.log" 2>&1 &
PIDS+=($!)

echo "RosariaConnect local dev stack is running:"
echo "  Node Core API: http://$RPC_ADDR/v1/rpc"
echo "  Node Metrics:  http://$RPC_ADDR/metrics"
echo "  Demo Site:     http://$WEB_LISTEN"
echo "  Miner PubKey:  $MINER_PUB"
echo "  Logs/DB dir:   $DATA_DIR"
echo "Press Ctrl+C to stop."
wait
