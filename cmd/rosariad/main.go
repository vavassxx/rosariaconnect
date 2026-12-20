// Command rosariad is the RosariaConnect node and regtest/devnet CLI.
package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/bits"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/api"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/economics"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/p2p"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

func networkConfig(devnet bool) (uint32, pow.HashFunc) {
	if devnet {
		return types.NetworkTestnet, pow.HashArgon2id
	}
	return types.NetworkRegtest, pow.HashSHA256d
}

func parseRPCPort(addr string) int {
	addr = strings.TrimSpace(addr)
	if addr == "" || strings.HasPrefix(addr, "unix://") {
		return 0
	}
	_, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(portStr)
	if err != nil || p <= 0 || p > 65535 {
		return 0
	}
	return p
}

func openStore(dbPath string, devnet bool, pruneKeep uint64) (*storage.Store, uint32, pow.HashFunc, error) {
	if dbPath == "" {
		return nil, 0, nil, errors.New("--db is required")
	}
	netID, powFn := networkConfig(devnet)
	st, err := storage.OpenNetworkWithPruning(dbPath, netID, pruneKeep)
	if err != nil {
		return nil, 0, nil, err
	}
	return st, netID, powFn, nil
}

func parsePrivKeyHex(s string) (*secp256k1.PrivateKey, [crypto.PubKeySize]byte, error) {
	var pub [crypto.PubKeySize]byte
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != 32 {
		return nil, pub, errors.New("invalid 32-byte privkey hex")
	}
	priv := secp256k1.PrivKeyFromBytes(raw)
	if priv.Key.IsZero() {
		return nil, pub, errors.New("zero private key")
	}
	return priv, crypto.PubKeyCompressed(priv), nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func usage() string {
	return `RosariaConnect Core CLI (rosariad)

Usage:
  rosariad <command> [flags]

Commands:
  keygen       Generate a secp256k1 keypair
  status       Show chain tip, bits, UTXO count, and state hash (--db, --devnet)
  balance      Show balance for a compressed pubkey (--db, --pub, --devnet)
  mine         Mine a block with optional transactions (--db, --pub, --txs, --devnet)
  apply-block  Validate and apply a canonical hex block (--db, --block, --devnet)
  send         Build and sign a TRANSFER or BURN transaction (--db, --priv, --to, --amount, --fee, --burn, --devnet)
  node         Run a libp2p node (--db, --listen, --bootstrap, --lan, --devnet, --tui)
  tui          Launch the interactive Node Configuration & Dashboard TUI`
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println(usage())
		return nil
	}
	switch args[0] {
	case "keygen":
		return cmdKeygen()
	case "status":
		return cmdStatus(args[1:])
	case "balance":
		return cmdBalance(args[1:])
	case "mine":
		return cmdMine(args[1:])
	case "apply-block":
		return cmdApplyBlock(args[1:])
	case "send":
		return cmdSend(args[1:])
	case "node":
		return cmdNode(args[1:])
	case "tui":
		return cmdNodeTUI()
	default:
		return fmt.Errorf("unknown subcommand %q\n\n%s", args[0], usage())
	}
}

func cmdKeygen() error {
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		return err
	}
	return printJSON(map[string]string{
		"priv": hex.EncodeToString(priv.Serialize()),
		"pub":  hex.EncodeToString(pub[:]),
	})
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	devnet := fs.Bool("devnet", false, "use devnet (testnet + Argon2id + DAA)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, netID, _, err := openStore(*dbPath, *devnet, 0)
	if err != nil {
		return err
	}
	defer st.Close()

	h, hash := st.Tip()
	nextBits, _, err := st.ExpectedNextBits()
	if err != nil {
		return err
	}
	state := st.StateHash()
	return printJSON(map[string]any{
		"network_id": netID,
		"tip_height": h,
		"tip_hash":   hex.EncodeToString(hash[:]),
		"next_bits":  fmt.Sprintf("0x%08x", nextBits),
		"utxo_count": st.UTXOCount(),
		"state_hash": hex.EncodeToString(state[:]),
	})
}

func cmdBalance(args []string) error {
	fs := flag.NewFlagSet("balance", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	pubHex := fs.String("pub", "", "33-byte compressed pubkey hex")
	devnet := fs.Bool("devnet", false, "use devnet (testnet + Argon2id + DAA)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, err := crypto.ParsePubKeyHex(*pubHex)
	if err != nil {
		return err
	}
	st, _, _, err := openStore(*dbPath, *devnet, 0)
	if err != nil {
		return err
	}
	defer st.Close()

	utxos := st.ListUTXOsForPubKey(pub)
	var total uint64
	nativeCount := 0
	for _, u := range utxos {
		if u.Entry.AssetID != (types.Hash{}) {
			continue
		}
		sum, carry := bits.Add64(total, u.Entry.Value, 0)
		if carry != 0 {
			return errors.New("balance overflow")
		}
		total = sum
		nativeCount++
	}
	return printJSON(map[string]any{
		"balance": total,
		"utxos":   nativeCount,
	})
}

func cmdMine(args []string) error {
	fs := flag.NewFlagSet("mine", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	pubHex := fs.String("pub", "", "miner 33-byte compressed pubkey hex")
	nodePubHex := fs.String("node-pub", "", "optional node operator pubkey hex (2% holding reward)")
	relayPubHex := fs.String("relay-pub", "", "optional relay operator pubkey hex (1% holding reward)")
	txsHex := fs.String("txs", "", "comma-separated canonical tx hex strings")
	threads := fs.Int("threads", 1, "number of mining worker threads")
	devnet := fs.Bool("devnet", false, "use devnet (testnet + Argon2id + DAA)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	minerPub, err := crypto.ParsePubKeyHex(*pubHex)
	if err != nil {
		return err
	}
	var nodePub, relayPub [crypto.PubKeySize]byte
	hasNode := strings.TrimSpace(*nodePubHex) != ""
	if hasNode {
		nodePub, err = crypto.ParsePubKeyHex(*nodePubHex)
		if err != nil {
			return fmt.Errorf("node-pub: %w", err)
		}
	}
	hasRelay := strings.TrimSpace(*relayPubHex) != ""
	if hasRelay {
		relayPub, err = crypto.ParsePubKeyHex(*relayPubHex)
		if err != nil {
			return fmt.Errorf("relay-pub: %w", err)
		}
	}
	st, netID, powFn, err := openStore(*dbPath, *devnet, 0)
	if err != nil {
		return err
	}
	defer st.Close()

	var rawTxs []types.Tx
	if strings.TrimSpace(*txsHex) != "" {
		for _, part := range strings.Split(*txsHex, ",") {
			raw, err := hex.DecodeString(strings.TrimSpace(part))
			if err != nil {
				return fmt.Errorf("decode tx hex: %w", err)
			}
			var tx types.Tx
			if err := tx.UnmarshalCanonical(raw); err != nil {
				return fmt.Errorf("unmarshal tx: %w", err)
			}
			rawTxs = append(rawTxs, tx)
		}
	}
	txs, totalFees := st.FilterBlockTxs(rawTxs)
	if len(txs) != len(rawTxs) {
		return errors.New("validate tx: one or more supplied transactions are invalid or conflict")
	}

	tipHeight, tipHash := st.Tip()
	nextHeight := tipHeight + 1
	nextBits, prevTS, err := st.ExpectedNextBits()
	if err != nil {
		return err
	}
	ts := uint64(time.Now().Unix())
	if ts < prevTS {
		ts = prevTS
	}

	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextHeight)
	subsidy := economics.BlockSubsidy(netID, nextHeight)
	minerSub, nodeReward, relayReward := economics.SplitBlockSubsidy(subsidy, hasNode, hasRelay)
	minerTotal, carry := bits.Add64(minerSub, totalFees, 0)
	if carry != 0 {
		return errors.New("reward overflow")
	}
	cbOutputs := []types.TxOutput{{Value: minerTotal, RecipientPubKey: minerPub[:]}}
	if hasNode && nodeReward > 0 {
		cbOutputs = append(cbOutputs, types.TxOutput{Value: nodeReward, RecipientPubKey: nodePub[:]})
	}
	if hasRelay && relayReward > 0 {
		cbOutputs = append(cbOutputs, types.TxOutput{Value: relayReward, RecipientPubKey: relayPub[:]})
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   cbOutputs,
	}

	allTxs := append([]types.Tx{cb}, txs...)
	txids := make([]types.Hash, len(allTxs))
	for i := range allTxs {
		txids[i] = allTxs[i].TxID()
	}

	blk := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       nextHeight,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    ts,
			Bits:         nextBits,
		},
		Transactions: allTxs,
	}
	if err := pow.SolveContext(context.Background(), &blk.Header, powFn, pow.WorkerConfig{Threads: *threads}); err != nil {
		return err
	}

	if err := st.ApplyBlock(&blk, subsidy); err != nil {
		return err
	}
	blkHash := blk.Header.Hash()
	state := st.StateHash()
	return printJSON(map[string]any{
		"height":     blk.Header.Height,
		"bits":       fmt.Sprintf("0x%08x", blk.Header.Bits),
		"hash":       hex.EncodeToString(blkHash[:]),
		"state_hash": hex.EncodeToString(state[:]),
		"block_hex":  hex.EncodeToString(blk.MarshalCanonical()),
	})
}

func cmdApplyBlock(args []string) error {
	fs := flag.NewFlagSet("apply-block", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	blkHex := fs.String("block", "", "canonical block hex")
	devnet := fs.Bool("devnet", false, "use devnet (testnet + Argon2id + DAA)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	raw, err := hex.DecodeString(strings.TrimSpace(*blkHex))
	if err != nil {
		return fmt.Errorf("decode block hex: %w", err)
	}
	var blk types.Block
	if err := blk.UnmarshalCanonical(raw); err != nil {
		return fmt.Errorf("unmarshal block: %w", err)
	}

	st, netID, _, err := openStore(*dbPath, *devnet, 0)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := st.ApplyBlock(&blk, economics.BlockSubsidy(netID, blk.Header.Height)); err != nil {
		return err
	}
	blkHash := blk.Header.Hash()
	state := st.StateHash()
	return printJSON(map[string]any{
		"height":     blk.Header.Height,
		"hash":       hex.EncodeToString(blkHash[:]),
		"state_hash": hex.EncodeToString(state[:]),
	})
}

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	privHex := fs.String("priv", "", "sender 32-byte private key hex")
	toHex := fs.String("to", "", "recipient 33-byte compressed pubkey hex")
	amount := fs.Uint64("amount", 0, "amount in base units")
	fee := fs.Uint64("fee", 0, "fee in base units")
	isBurn := fs.Bool("burn", false, "create a BURN transaction instead of TRANSFER")
	devnet := fs.Bool("devnet", false, "use devnet (testnet + Argon2id + DAA)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *amount == 0 {
		return errors.New("--amount must be > 0")
	}
	needed, carry := bits.Add64(*amount, *fee, 0)
	if carry != 0 {
		return errors.New("amount + fee overflow")
	}

	priv, senderPub, err := parsePrivKeyHex(*privHex)
	if err != nil {
		return err
	}

	var outputs []types.TxOutput
	txType := types.TxTypeTransfer
	if *isBurn {
		txType = types.TxTypeBurn
		outputs = append(outputs, types.TxOutput{Value: *amount, RecipientPubKey: nil})
	} else {
		toPub, err := crypto.ParsePubKeyHex(*toHex)
		if err != nil {
			return fmt.Errorf("--to: %w", err)
		}
		outputs = append(outputs, types.TxOutput{Value: *amount, RecipientPubKey: toPub[:]})
	}

	st, netID, _, err := openStore(*dbPath, *devnet, 0)
	if err != nil {
		return err
	}
	defer st.Close()

	utxos := st.ListUTXOsForPubKey(senderPub)
	var inputs []types.TxInput
	var collected uint64
	for _, u := range utxos {
		if u.Entry.AssetID != (types.Hash{}) {
			continue
		}
		inputs = append(inputs, types.TxInput{
			PrevOut: u.OutPoint,
			PubKey:  senderPub[:],
		})
		sum, carry := bits.Add64(collected, u.Entry.Value, 0)
		if carry != 0 {
			return errors.New("input sum overflow")
		}
		collected = sum
		if collected >= needed {
			break
		}
	}
	if collected < needed {
		return fmt.Errorf("insufficient funds: have %d, need %d", collected, needed)
	}
	if change := collected - needed; change > 0 {
		outputs = append(outputs, types.TxOutput{Value: change, RecipientPubKey: senderPub[:]})
	}

	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      txType,
		Inputs:    inputs,
		Outputs:   outputs,
	}
	for i := range tx.Inputs {
		sh, err := tx.SigHash(i)
		if err != nil {
			return err
		}
		sig, err := crypto.Sign(priv, sh)
		if err != nil {
			return err
		}
		tx.Inputs[i].Signature = sig[:]
	}

	gotFee, gotBurned, err := st.ValidateTx(&tx)
	if err != nil {
		return err
	}
	txid := tx.TxID()
	return printJSON(map[string]any{
		"txid":   hex.EncodeToString(txid[:]),
		"fee":    gotFee,
		"burned": gotBurned,
		"tx_hex": hex.EncodeToString(tx.MarshalCanonical()),
	})
}

func cmdNode(args []string) error {
	fs := flag.NewFlagSet("node", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	listen := fs.String("listen", "/ip4/0.0.0.0/tcp/19777", "libp2p listen multiaddr")
	bootstrap := fs.String("bootstrap", "", "comma-separated bootstrap peer multiaddrs")
	rpcAddr := fs.String("rpc-addr", "127.0.0.1:19778", "Core API listen address (TCP or unix:///path, empty to disable)")
	rpcToken := fs.String("rpc-token", "", "Core API Bearer auth token")
	rpcWrite := fs.Bool("rpc-write", true, "allow SubmitTransaction via Core API")
	pruneKeep := fs.Uint64("prune-keep", 0, "keep only N recent block bodies (0 = archive mode)")
	devnet := fs.Bool("devnet", false, "run with devnet (testnet + Argon2id + DAA)")
	lan := fs.Bool("lan", false, "bind Core API on 0.0.0.0 for LAN (192.168.x.x) and enable mDNS auto-discovery")
	minePubHex := fs.String("mine-pub", "", "optional miner 33-byte compressed pubkey hex to enable background block mining")
	mineInterval := fs.Duration("mine-interval", 15*time.Second, "interval between mined blocks when --mine-pub is set")
	mineThreads := fs.Int("mine-threads", 1, "worker threads when --mine-pub is set")
	tuiMode := fs.Bool("tui", false, "launch interactive Node Configuration & Dashboard TUI")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *tuiMode {
		return cmdNodeTUI()
	}

	if *lan && *rpcAddr == "127.0.0.1:19778" {
		*rpcAddr = "0.0.0.0:19778"
	}
	if *lan && *rpcToken == "" && *rpcAddr != "" {
		var tok [16]byte
		if _, err := rand.Read(tok[:]); err != nil {
			return err
		}
		*rpcToken = hex.EncodeToString(tok[:])
	}

	st, netID, powFn, err := openStore(*dbPath, *devnet, *pruneKeep)
	if err != nil {
		return err
	}
	defer st.Close()

	var peers []string
	if strings.TrimSpace(*bootstrap) != "" {
		for _, a := range strings.Split(*bootstrap, ",") {
			if s := strings.TrimSpace(a); s != "" {
				peers = append(peers, s)
			}
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool := mempool.New(mempool.DefaultConfig())
	node, err := p2p.NewNode(ctx, p2p.Config{
		NetworkID:        netID,
		ListenAddrs:      []string{*listen},
		Bootstrap:        peers,
		BlockReward:      ledger.RegtestBlockReward,
		PoWFunc:          powFn,
		EnableMDNS:       true,
		AdvertiseRPCPort: parseRPCPort(*rpcAddr),
	}, st, pool)
	if err != nil {
		return err
	}
	defer node.Close()

	var minerPub [crypto.PubKeySize]byte
	mineEnabled := strings.TrimSpace(*minePubHex) != ""
	if mineEnabled {
		var err error
		minerPub, err = crypto.ParsePubKeyHex(*minePubHex)
		if err != nil {
			return fmt.Errorf("--mine-pub: %w", err)
		}
		if *mineInterval <= 0 {
			*mineInterval = 15 * time.Second
		}
		if *mineThreads < 1 {
			*mineThreads = 1
		}
	}

	var boundRPC string
	var apiSrv *api.Server
	if *rpcAddr != "" {
		apiSrv, err = api.NewServer(api.Config{
			ListenAddr: *rpcAddr,
			AuthToken:  *rpcToken,
			NetworkID:  netID,
			AllowWrite: *rpcWrite,
		}, st, pool, node)
		if err != nil {
			return err
		}
		if err := apiSrv.Start(); err != nil {
			return err
		}
		node.SetOnBlock(apiSrv.PublishBlock)
		defer func() {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = apiSrv.Close(closeCtx)
			closeCancel()
		}()
		boundRPC = apiSrv.Addr()
	}

	var minerWG sync.WaitGroup
	if mineEnabled {
		minerWG.Add(1)
		go func() {
			defer minerWG.Done()
			runNodeMinerLoop(ctx, st, pool, node, apiSrv, netID, powFn, minerPub, *mineInterval, *mineThreads)
		}()
	}
	defer minerWG.Wait()

	var lanAddrs []string
	for _, a := range node.Addrs() {
		if strings.Contains(a, "/ip4/192.168.") || strings.Contains(a, "/ip4/10.") || strings.Contains(a, "/ip4/172.") {
			lanAddrs = append(lanAddrs, a)
		}
	}
	out := map[string]any{
		"network_id": netID,
		"addrs":      node.Addrs(),
		"lan_addrs":  lanAddrs,
		"rpc_addr":   boundRPC,
		"metrics":    node.Metrics(),
	}
	if *lan && *rpcToken != "" {
		out["rpc_token"] = *rpcToken
	}
	if err := printJSON(out); err != nil {
		return err
	}

	<-ctx.Done()
	return nil
}

func runNodeMinerLoop(
	ctx context.Context,
	st *storage.Store,
	pool *mempool.Pool,
	node *p2p.Node,
	apiSrv *api.Server,
	netID uint32,
	powFn pow.HashFunc,
	minerPub [crypto.PubKeySize]byte,
	interval time.Duration,
	threads int,
) {
	mineOnce := func() {
		tipH, tipHash := st.Tip()
		nextH := tipH + 1
		nextBits, prevTS, err := st.ExpectedNextBits()
		if err != nil {
			return
		}
		ts := uint64(time.Now().Unix())
		if ts < prevTS {
			ts = prevTS
		}
		selected, totalFees := st.FilterBlockTxs(pool.SelectForBlock(weight.MinBlockWeight))
		subsidy := economics.BlockSubsidy(netID, nextH)
		cbValue, ov := bits.Add64(subsidy, totalFees, 0)
		if ov != 0 {
			cbValue = subsidy
			selected = nil
		}
		var hbuf [8]byte
		binary.LittleEndian.PutUint64(hbuf[:], nextH)
		cb := types.Tx{
			Version:   types.CurrentSchemaVersion,
			NetworkID: netID,
			Type:      types.TxTypeCoinbase,
			Inputs:    []types.TxInput{{Signature: hbuf[:]}},
			Outputs:   []types.TxOutput{{Value: cbValue, RecipientPubKey: minerPub[:]}},
		}
		allTxs := append([]types.Tx{cb}, selected...)
		txids := make([]types.Hash, len(allTxs))
		for i := range allTxs {
			txids[i] = allTxs[i].TxID()
		}
		blk := types.Block{
			Header: types.BlockHeader{
				Version:      types.CurrentSchemaVersion,
				NetworkID:    netID,
				Height:       nextH,
				PreviousHash: tipHash,
				MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
				Timestamp:    ts,
				Bits:         nextBits,
			},
			Transactions: allTxs,
		}
		if err := pow.SolveContext(ctx, &blk.Header, powFn, pow.WorkerConfig{
			Threads:       threads,
			ThrottlePause: 2 * time.Millisecond,
		}); err != nil {
			return
		}
		if curH, curHash := st.Tip(); curH != tipH || curHash != tipHash {
			return
		}
		if err := st.ApplyBlock(&blk, subsidy); err != nil {
			return
		}
		pool.RemoveConfirmed(selected)
		if apiSrv != nil {
			apiSrv.PublishBlock(&blk)
		}
		node.BroadcastBlock(&blk)
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			mineOnce()
		}
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
