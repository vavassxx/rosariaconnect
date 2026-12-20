#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$ROOT_DIR"

ROSARIAD_BIN="${ROSARIAD_BIN:-./bin/rosariad}"
DEMO_WALL_BIN="${DEMO_WALL_BIN:-./bin/demo_wall}"
DATA_DIR="${ROSARIA_LOCAL_DIR:-./data/local-dev}"
RPC_PORT="${ROSARIA_RPC_PORT:-19778}"
WEB_PORT="${ROSARIA_WEB_PORT:-8080}"
P2P_LISTEN="${ROSARIA_P2P_LISTEN:-/ip4/0.0.0.0/tcp/19777}"
MINE_INTERVAL="${ROSARIA_MINE_INTERVAL:-15s}"

LAN_IP="${ROSARIA_LAN_IP:-}"
if [[ -z "$LAN_IP" ]]; then
  LAN_IP="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") {print $(i+1); exit}}' || true)"
fi
if [[ -z "$LAN_IP" ]]; then
  LAN_IP="$(hostname -I 2>/dev/null | awk '{print $1}' || true)"
fi
if [[ -z "$LAN_IP" ]]; then
  LAN_IP="127.0.0.1"
fi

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
TOKEN_FILE="$DATA_DIR/rpc.token"
if [[ ! -f "$TOKEN_FILE" ]]; then
  python3 -c 'import secrets; print(secrets.token_hex(16))' >"$TOKEN_FILE"
  chmod 600 "$TOKEN_FILE"
fi

MINER_PUB="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["pub"])' "$KEY_FILE")"
RPC_TOKEN="$(tr -d '[:space:]' <"$TOKEN_FILE")"
PUBLIC_RPC="http://${LAN_IP}:${RPC_PORT}"

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
}
trap cleanup EXIT INT TERM

"$ROSARIAD_BIN" node --devnet --lan \
  --db "$DATA_DIR/chain.db" \
  --listen "$P2P_LISTEN" \
  --rpc-addr "0.0.0.0:${RPC_PORT}" \
  --rpc-token "$RPC_TOKEN" \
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
  --listen "0.0.0.0:${WEB_PORT}" \
  --rpc "$PUBLIC_RPC" \
  --token "$RPC_TOKEN" \
  --tip-pubkey "$MINER_PUB" \
  --house-key-file "$KEY_FILE" \
  >"$DATA_DIR/web.log" 2>&1 &
PIDS+=($!)

echo "RosariaConnect LAN dev stack is running:"
echo "  Demo Site (phone): http://${LAN_IP}:${WEB_PORT}"
echo "  Core API RPC:      ${PUBLIC_RPC}/v1/rpc"
echo "  RPC Bearer Token:  ${RPC_TOKEN}"
echo "  P2P / LAN Beacon:  ${P2P_LISTEN} (mDNS + UDP discovery enabled)"
echo "  Miner PubKey:      ${MINER_PUB}"
echo "  Logs/DB dir:       ${DATA_DIR}"
echo "Press Ctrl+C to stop."
wait
