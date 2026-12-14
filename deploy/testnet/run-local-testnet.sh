#!/usr/bin/env bash
set -euo pipefail

BIN="${ROSARIAD_BIN:-./bin/rosariad}"
WORKDIR="${ROSARIA_TESTNET_DIR:-/tmp/rosaria-local-testnet}"

if [[ ! -x "$BIN" ]]; then
  echo "rosariad binary not found at $BIN; build with: go build -o ./bin/rosariad ./cmd/rosariad" >&2
  exit 1
fi

rm -rf "$WORKDIR"
mkdir -p "$WORKDIR/n1" "$WORKDIR/n2" "$WORKDIR/n3"

PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
}
trap cleanup EXIT INT TERM

"$BIN" node --devnet --db "$WORKDIR/n1/chain.db" --listen /ip4/127.0.0.1/tcp/29771 --rpc-addr 127.0.0.1:29781 >"$WORKDIR/n1/out.json" 2>"$WORKDIR/n1/err.log" &
PIDS+=($!)

for _ in $(seq 1 30); do
  if grep -q '"addrs"' "$WORKDIR/n1/out.json" 2>/dev/null; then
    break
  fi
  sleep 0.2
done

BOOT_ADDR=$(python3 -c 'import json,sys; d=json.load(open(sys.argv[1])); print(d["addrs"][0])' "$WORKDIR/n1/out.json")
echo "Node 1 started: $BOOT_ADDR (RPC/metrics: http://127.0.0.1:29781/metrics)"

"$BIN" node --devnet --db "$WORKDIR/n2/chain.db" --listen /ip4/127.0.0.1/tcp/29772 --bootstrap "$BOOT_ADDR" --rpc-addr 127.0.0.1:29782 >"$WORKDIR/n2/out.json" 2>"$WORKDIR/n2/err.log" &
PIDS+=($!)
"$BIN" node --devnet --db "$WORKDIR/n3/chain.db" --listen /ip4/127.0.0.1/tcp/29773 --bootstrap "$BOOT_ADDR" --rpc-addr 127.0.0.1:29783 >"$WORKDIR/n3/out.json" 2>"$WORKDIR/n3/err.log" &
PIDS+=($!)

echo "Local 3-node devnet running. Press Ctrl+C to stop."
wait
