// Command rosariad is the RosariaConnect regtest node and wallet CLI.
package main

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"math/bits"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/p2p"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

// Fixed regtest genesis pubkey (secp256k1 generator point G, compressed).
const regtestGenesisPubHex = "0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"

func regtestGenesis() (types.Block, error) {
	pub, err := parsePubKeyHex(regtestGenesisPubHex)
	if err != nil {
		return types.Block{}, err
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("RosariaConnect Regtest Genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: pub[:]}},
	}
	txs := []types.Tx{cb}
	txids := []types.Hash{cb.TxID()}
	return types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  types.NetworkRegtest,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, txids),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: txs,
	}, nil
}

func openRegtestStore(dbPath string) (*storage.Store, error) {
	if dbPath == "" {
		return nil, errors.New("--db is required")
	}
	gen, err := regtestGenesis()
	if err != nil {
		return nil, err
	}
	return storage.Open(dbPath, types.NetworkRegtest, gen, ledger.RegtestBlockReward)
}

func parsePubKeyHex(s string) ([crypto.PubKeySize]byte, error) {
	var pub [crypto.PubKeySize]byte
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return pub, fmt.Errorf("invalid pubkey hex: %w", err)
	}
	if err := crypto.ValidatePubKey(raw); err != nil {
		return pub, err
	}
	copy(pub[:], raw)
	return pub, nil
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

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: rosariad <keygen|status|balance|mine|apply-block|send|node> [flags]")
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
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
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
	if err := fs.Parse(args); err != nil {
		return err
	}
	st, err := openRegtestStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	h, hash := st.Tip()
	state := st.StateHash()
	return printJSON(map[string]any{
		"tip_height": h,
		"tip_hash":   hex.EncodeToString(hash[:]),
		"utxo_count": st.UTXOCount(),
		"state_hash": hex.EncodeToString(state[:]),
	})
}

func cmdBalance(args []string) error {
	fs := flag.NewFlagSet("balance", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	pubHex := fs.String("pub", "", "33-byte compressed pubkey hex")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pub, err := parsePubKeyHex(*pubHex)
	if err != nil {
		return err
	}
	st, err := openRegtestStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	utxos := st.ListUTXOsForPubKey(pub)
	var total uint64
	for _, u := range utxos {
		sum, carry := bits.Add64(total, u.Entry.Value, 0)
		if carry != 0 {
			return errors.New("balance overflow")
		}
		total = sum
	}
	return printJSON(map[string]any{
		"balance": total,
		"utxos":   len(utxos),
	})
}

func cmdMine(args []string) error {
	fs := flag.NewFlagSet("mine", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	pubHex := fs.String("pub", "", "miner 33-byte compressed pubkey hex")
	txsHex := fs.String("txs", "", "comma-separated canonical tx hex strings")
	if err := fs.Parse(args); err != nil {
		return err
	}
	minerPub, err := parsePubKeyHex(*pubHex)
	if err != nil {
		return err
	}
	st, err := openRegtestStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	var txs []types.Tx
	var totalFees uint64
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
			fee, _, err := st.ValidateTx(&tx)
			if err != nil {
				return fmt.Errorf("validate tx: %w", err)
			}
			sum, carry := bits.Add64(totalFees, fee, 0)
			if carry != 0 {
				return errors.New("fee overflow")
			}
			totalFees = sum
			txs = append(txs, tx)
		}
	}

	tipHeight, tipHash := st.Tip()
	nextHeight := tipHeight + 1

	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextHeight)
	reward, carry := bits.Add64(ledger.RegtestBlockReward, totalFees, 0)
	if carry != 0 {
		return errors.New("reward overflow")
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: reward, RecipientPubKey: minerPub[:]}},
	}

	allTxs := append([]types.Tx{cb}, txs...)
	txids := make([]types.Hash, len(allTxs))
	for i := range allTxs {
		txids[i] = allTxs[i].TxID()
	}

	blk := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    types.NetworkRegtest,
			Height:       nextHeight,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, txids),
			Timestamp:    uint64(time.Now().Unix()),
			Bits:         pow.RegtestBits,
		},
		Transactions: allTxs,
	}
	pow.Solve(&blk.Header)

	if err := st.ApplyBlock(&blk, ledger.RegtestBlockReward); err != nil {
		return err
	}
	blkHash := blk.Header.Hash()
	state := st.StateHash()
	return printJSON(map[string]any{
		"height":     blk.Header.Height,
		"hash":       hex.EncodeToString(blkHash[:]),
		"state_hash": hex.EncodeToString(state[:]),
		"block_hex":  hex.EncodeToString(blk.MarshalCanonical()),
	})
}

func cmdApplyBlock(args []string) error {
	fs := flag.NewFlagSet("apply-block", flag.ContinueOnError)
	dbPath := fs.String("db", "", "SQLite database path")
	blkHex := fs.String("block", "", "canonical block hex")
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
	if err := pow.Check(&blk.Header); err != nil {
		return err
	}

	st, err := openRegtestStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := st.ApplyBlock(&blk, ledger.RegtestBlockReward); err != nil {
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
		toPub, err := parsePubKeyHex(*toHex)
		if err != nil {
			return fmt.Errorf("--to: %w", err)
		}
		outputs = append(outputs, types.TxOutput{Value: *amount, RecipientPubKey: toPub[:]})
	}

	st, err := openRegtestStore(*dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	utxos := st.ListUTXOsForPubKey(senderPub)
	var inputs []types.TxInput
	var collected uint64
	for _, u := range utxos {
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
		NetworkID: types.NetworkRegtest,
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
	devnet := fs.Bool("devnet", false, "run with devnet (testnet network_id and Argon2id PoW)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dbPath == "" {
		return errors.New("--db is required")
	}

	netID := types.NetworkRegtest
	powFn := pow.HashSHA256d
	if *devnet {
		netID = types.NetworkTestnet
		powFn = pow.HashArgon2id
	}

	pub, err := parsePubKeyHex(regtestGenesisPubHex)
	if err != nil {
		return err
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("RosariaConnect Genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: pub[:]}},
	}
	gen := types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  netID,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: []types.Tx{cb},
	}

	st, err := storage.Open(*dbPath, netID, gen, ledger.RegtestBlockReward)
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
		NetworkID:   netID,
		ListenAddrs: []string{*listen},
		Bootstrap:   peers,
		BlockReward: ledger.RegtestBlockReward,
		PoWFunc:     powFn,
	}, st, pool)
	if err != nil {
		return err
	}
	defer node.Close()

	if err := printJSON(map[string]any{
		"addrs":   node.Addrs(),
		"metrics": node.Metrics(),
	}); err != nil {
		return err
	}

	<-ctx.Done()
	return nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
