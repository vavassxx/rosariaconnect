// Command rosaria-wallet is the standalone RosariaConnect wallet CLI for Linux/macOS.
package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

const regtestGenesisPubHex = "0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"

func parseNet(name string) (uint32, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "regtest", "":
		return types.NetworkRegtest, nil
	case "testnet":
		return types.NetworkTestnet, nil
	case "mainnet":
		return types.NetworkMainnet, nil
	default:
		return 0, fmt.Errorf("unknown network %q", name)
	}
}

func openChainStore(dbPath string, netID uint32) (*storage.Store, error) {
	if dbPath == "" {
		return nil, errors.New("--db is required")
	}
	rawPub, err := hex.DecodeString(regtestGenesisPubHex)
	if err != nil {
		return nil, err
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("RosariaConnect Genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: rawPub}},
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
	return storage.Open(dbPath, netID, gen, ledger.RegtestBlockReward)
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func loadWallet(walletPath, pass string) (*wallet.Wallet, error) {
	if walletPath == "" || pass == "" {
		return nil, errors.New("--wallet and --pass are required")
	}
	data, err := os.ReadFile(walletPath)
	if err != nil {
		return nil, err
	}
	return wallet.RestoreBackup(data, pass)
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: rosaria-wallet <init|restore|address|balance|send> [flags]")
	}
	switch args[0] {
	case "init":
		return cmdInit(args[1:])
	case "restore":
		return cmdRestore(args[1:])
	case "address":
		return cmdAddress(args[1:])
	case "balance":
		return cmdBalance(args[1:])
	case "send":
		return cmdSend(args[1:])
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "passphrase for wallet encryption")
	netName := fs.String("net", "regtest", "network (regtest|testnet|mainnet)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *wPath == "" || *pass == "" {
		return errors.New("--wallet and --pass are required")
	}
	netID, err := parseNet(*netName)
	if err != nil {
		return err
	}
	seed, err := wallet.NewSeed()
	if err != nil {
		return err
	}
	w, err := wallet.New(seed, netID)
	if err != nil {
		return err
	}
	bk, err := w.ExportBackup(*pass)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*wPath, bk, 0o600); err != nil {
		return err
	}
	pub := w.PrimaryAddress()
	return printJSON(map[string]any{
		"seed":    seed,
		"address": hex.EncodeToString(pub[:]),
		"summary": w.Summary(),
	})
}

func cmdRestore(args []string) error {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	seed := fs.String("seed", "", "72-char hex seed with checksum")
	pass := fs.String("pass", "", "new passphrase for wallet encryption")
	netName := fs.String("net", "regtest", "network (regtest|testnet|mainnet)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *wPath == "" || *seed == "" || *pass == "" {
		return errors.New("--wallet, --seed, and --pass are required")
	}
	netID, err := parseNet(*netName)
	if err != nil {
		return err
	}
	w, err := wallet.New(*seed, netID)
	if err != nil {
		return err
	}
	bk, err := w.ExportBackup(*pass)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*wPath, bk, 0o600); err != nil {
		return err
	}
	pub := w.PrimaryAddress()
	return printJSON(map[string]any{
		"address": hex.EncodeToString(pub[:]),
		"summary": w.Summary(),
	})
}

func cmdAddress(args []string) error {
	fs := flag.NewFlagSet("address", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w, err := loadWallet(*wPath, *pass)
	if err != nil {
		return err
	}
	pub := w.PrimaryAddress()
	return printJSON(map[string]any{
		"address": hex.EncodeToString(pub[:]),
		"summary": w.Summary(),
	})
}

func cmdBalance(args []string) error {
	fs := flag.NewFlagSet("balance", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	dbPath := fs.String("db", "", "chain SQLite database path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w, err := loadWallet(*wPath, *pass)
	if err != nil {
		return err
	}
	st, err := openChainStore(*dbPath, w.Summary().NetworkID)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := w.Sync(st, nil); err != nil {
		return err
	}
	return printJSON(w.Summary())
}

func cmdSend(args []string) error {
	fs := flag.NewFlagSet("send", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	dbPath := fs.String("db", "", "chain SQLite database path")
	toHex := fs.String("to", "", "recipient 33-byte compressed pubkey hex")
	amount := fs.Uint64("amount", 0, "amount in base units")
	fee := fs.Uint64("fee", 0, "fee in base units")
	if err := fs.Parse(args); err != nil {
		return err
	}
	toBytes, err := hex.DecodeString(strings.TrimSpace(*toHex))
	if err != nil {
		return err
	}
	if err := crypto.ValidatePubKey(toBytes); err != nil {
		return err
	}
	var toPub [crypto.PubKeySize]byte
	copy(toPub[:], toBytes)

	w, err := loadWallet(*wPath, *pass)
	if err != nil {
		return err
	}
	st, err := openChainStore(*dbPath, w.Summary().NetworkID)
	if err != nil {
		return err
	}
	defer st.Close()

	if err := w.Sync(st, nil); err != nil {
		return err
	}
	tx, err := w.CreateTransfer(toPub, *amount, *fee)
	if err != nil {
		return err
	}
	txid := tx.TxID()
	return printJSON(map[string]any{
		"txid":   hex.EncodeToString(txid[:]),
		"tx_hex": hex.EncodeToString(tx.MarshalCanonical()),
	})
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
