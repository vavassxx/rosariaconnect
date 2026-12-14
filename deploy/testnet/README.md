# RosariaConnect Testnet / Devnet Launch Guide

This directory contains ready-to-use configuration presets and a local multi-node launcher for running RosariaConnect `devnet`/`testnet` nodes (`Argon2id 16 MiB` PoW + LWMA-120 DAA + Prometheus telemetry).

## Files

- `node1-bootstrap.env` — configuration preset for a bootstrap/seed node with Core API + `/metrics` enabled.
- `node2-peer.env` — configuration preset for a secondary peer/miner node connecting to `node1`.
- `run-local-testnet.sh` — spins up a 3-node local devnet (`node1`, `node2`, `node3`), connects them in a mesh, and prints RPC/metrics endpoints.

## Quick Start (Local 3-Node Devnet)

```bash
go build -o ./bin/rosariad ./cmd/rosariad
./deploy/testnet/run-local-testnet.sh
```

## Telemetry & Energy Profiling

Each `rosariad node` exposes Prometheus metrics on its Core API address (`GET /metrics`, e.g. `http://127.0.0.1:19778/metrics`):
- `rosaria_chain_height` / `rosaria_chain_bits` / `rosaria_utxo_count`
- `rosaria_mempool_size` / `rosaria_p2p_peers` / `rosaria_p2p_banned_peers`
- `rosaria_p2p_blocks_received_total` / `rosaria_p2p_txs_received_total`
- `rosaria_pow_hashes_total` / `rosaria_pow_hash_duration_seconds_total`
- `rosaria_process_cpu_seconds_total` / `rosaria_process_resident_memory_bytes`

Note: If `--rpc-addr` is bound to a non-loopback address (e.g. `0.0.0.0:19778`), `--rpc-token` is mandatory and `/metrics` requires `Authorization: Bearer <token>`.
