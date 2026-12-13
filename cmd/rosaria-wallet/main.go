// Command rosaria-wallet is the standalone RosariaConnect wallet CLI for Linux/macOS.
package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

func parseNet(name string) (uint32, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "regtest", "":
		return types.NetworkRegtest, nil
	case "testnet", "devnet":
		return types.NetworkTestnet, nil
	case "mainnet":
		return types.NetworkMainnet, nil
	default:
		return 0, fmt.Errorf("unknown network %q", name)
	}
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

func usage() string {
	return `RosariaConnect Wallet CLI (rosaria-wallet)

Usage:
  rosaria-wallet <command> [flags]

Commands:
  init        Create a new encrypted wallet (--wallet, --pass, --net regtest|testnet|mainnet)
  restore     Restore an encrypted wallet from seed (--wallet, --seed, --pass, --net)
  address     Print primary address and network identity (--wallet, --pass)
  balance     Sync with chain DB and print balance (--wallet, --pass, --db)
  send        Build and sign a TRANSFER transaction (--wallet, --pass, --db, --to, --amount, --fee)
  burn        Build and sign a BURN transaction (--wallet, --pass, --db, --amount, --fee, --memo)
  status      Check confirmation status of a transaction (--wallet, --pass, --db, --txid)
  chat-relay  Run an off-chain E2EE store-and-forward relay (--listen)
  chat-send   Send an E2EE message via a relay (--wallet, --pass, --relay, --to, --text)
  chat-fetch  Fetch and decrypt E2EE messages from a relay (--wallet, --pass, --relay)
  chat-settle Aggregate delivery receipts into one L1 TRANSFER (--wallet, --pass, --db, --receipts, --fee)`
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Println(usage())
		return nil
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
	case "burn":
		return cmdBurn(args[1:])
	case "status":
		return cmdStatus(args[1:])
	case "chat-relay":
		return cmdChatRelay(args[1:])
	case "chat-send":
		return cmdChatSend(args[1:])
	case "chat-fetch":
		return cmdChatFetch(args[1:])
	case "chat-settle":
		return cmdChatSettle(args[1:])
	default:
		return fmt.Errorf("unknown subcommand %q\n\n%s", args[0], usage())
	}
}

func cmdInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "passphrase for wallet encryption")
	netName := fs.String("net", "regtest", "network (regtest|testnet|devnet|mainnet)")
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
	netName := fs.String("net", "regtest", "network (regtest|testnet|devnet|mainnet)")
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
	_, chatPub, err := w.DeriveMessengerKey()
	if err != nil {
		return err
	}
	return printJSON(map[string]any{
		"address":     hex.EncodeToString(pub[:]),
		"chat_pubkey": hex.EncodeToString(chatPub[:]),
		"summary":     w.Summary(),
	})
}

func syncWithDB(wPath, pass, dbPath string) (*wallet.Wallet, *storage.Store, error) {
	if dbPath == "" {
		return nil, nil, errors.New("--db is required")
	}
	w, err := loadWallet(wPath, pass)
	if err != nil {
		return nil, nil, err
	}
	st, err := storage.OpenNetwork(dbPath, w.Summary().NetworkID)
	if err != nil {
		return nil, nil, err
	}
	if err := w.Sync(st, nil); err != nil {
		_ = st.Close()
		return nil, nil, err
	}
	return w, st, nil
}

func cmdBalance(args []string) error {
	fs := flag.NewFlagSet("balance", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	dbPath := fs.String("db", "", "chain SQLite database path")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w, st, err := syncWithDB(*wPath, *pass, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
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
	toPub, err := crypto.ParsePubKeyHex(*toHex)
	if err != nil {
		return err
	}
	w, st, err := syncWithDB(*wPath, *pass, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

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

func cmdBurn(args []string) error {
	fs := flag.NewFlagSet("burn", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	dbPath := fs.String("db", "", "chain SQLite database path")
	amount := fs.Uint64("amount", 0, "amount in base units to burn")
	fee := fs.Uint64("fee", 0, "fee in base units")
	memo := fs.String("memo", "", "optional burn memo (<= 256 bytes)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w, st, err := syncWithDB(*wPath, *pass, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	tx, err := w.CreateBurn(*amount, *fee, *memo)
	if err != nil {
		return err
	}
	txid := tx.TxID()
	return printJSON(map[string]any{
		"txid":   hex.EncodeToString(txid[:]),
		"tx_hex": hex.EncodeToString(tx.MarshalCanonical()),
	})
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	dbPath := fs.String("db", "", "chain SQLite database path")
	txidHex := fs.String("txid", "", "transaction ID hex")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rawID, err := hex.DecodeString(strings.TrimSpace(*txidHex))
	if err != nil || len(rawID) != 32 {
		return errors.New("--txid must be a 32-byte hex hash")
	}
	var id types.Hash
	copy(id[:], rawID)

	w, st, err := syncWithDB(*wPath, *pass, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	tracked, ok := w.GetTxStatus(id)
	if !ok {
		return errors.New("transaction not found in wallet history")
	}
	return printJSON(tracked)
}

func cmdChatRelay(args []string) error {
	fs := flag.NewFlagSet("chat-relay", flag.ContinueOnError)
	listen := fs.String("listen", "/ip4/0.0.0.0/tcp/19779", "libp2p relay listen multiaddr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	relay, err := messenger.NewNode(ctx, messenger.Config{
		ListenAddrs: []string{*listen},
		EnableRelay: true,
	})
	if err != nil {
		return err
	}
	defer relay.Close()

	pub := relay.PubKey()
	if err := printJSON(map[string]any{
		"relay_pubkey": hex.EncodeToString(pub[:]),
		"addrs":        relay.Addrs(),
	}); err != nil {
		return err
	}
	<-ctx.Done()
	return nil
}

func cmdChatSend(args []string) error {
	fs := flag.NewFlagSet("chat-send", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	relayAddr := fs.String("relay", "", "relay multiaddr")
	toHex := fs.String("to", "", "recipient chat pubkey hex")
	text := fs.String("text", "", "plaintext message")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *relayAddr == "" || *text == "" {
		return errors.New("--relay and --text are required")
	}
	recPub, err := crypto.ParsePubKeyHex(*toHex)
	if err != nil {
		return err
	}
	w, err := loadWallet(*wPath, *pass)
	if err != nil {
		return err
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	node, err := messenger.NewNode(ctx, messenger.Config{Identity: priv})
	if err != nil {
		return err
	}
	defer node.Close()

	msgID, err := node.SendDirect(ctx, *relayAddr, recPub, messenger.MsgKindText, [32]byte{}, []byte(*text))
	if err != nil {
		return err
	}
	return printJSON(map[string]string{
		"msg_id": hex.EncodeToString(msgID[:]),
	})
}

func cmdChatFetch(args []string) error {
	fs := flag.NewFlagSet("chat-fetch", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	relayAddr := fs.String("relay", "", "relay multiaddr")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *relayAddr == "" {
		return errors.New("--relay is required")
	}
	w, err := loadWallet(*wPath, *pass)
	if err != nil {
		return err
	}
	priv, _, err := w.DeriveMessengerKey()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	node, err := messenger.NewNode(ctx, messenger.Config{Identity: priv})
	if err != nil {
		return err
	}
	defer node.Close()

	if _, err := node.FetchFromRelay(ctx, *relayAddr); err != nil {
		return err
	}
	inbox := node.Inbox()
	type viewMsg struct {
		MsgID     string `json:"msg_id"`
		SenderPub string `json:"sender_pub"`
		Text      string `json:"text"`
	}
	out := make([]viewMsg, len(inbox))
	for i, m := range inbox {
		out[i] = viewMsg{
			MsgID:     hex.EncodeToString(m.MsgID[:]),
			SenderPub: hex.EncodeToString(m.SenderPub[:]),
			Text:      string(m.Body),
		}
	}
	return printJSON(out)
}

func cmdChatSettle(args []string) error {
	fs := flag.NewFlagSet("chat-settle", flag.ContinueOnError)
	wPath := fs.String("wallet", "", "encrypted wallet file path")
	pass := fs.String("pass", "", "wallet passphrase")
	dbPath := fs.String("db", "", "chain SQLite database path")
	receiptsPath := fs.String("receipts", "", "JSON file with DeliveryReceipt array")
	fee := fs.Uint64("fee", 0, "fee in base units")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *receiptsPath == "" {
		return errors.New("--receipts is required")
	}
	raw, err := os.ReadFile(*receiptsPath)
	if err != nil {
		return err
	}
	var receipts []messenger.DeliveryReceipt
	if err := json.Unmarshal(raw, &receipts); err != nil {
		return err
	}
	agg := messenger.NewReceiptAggregator()
	for _, r := range receipts {
		if err := agg.AddReceipt(r); err != nil {
			return err
		}
	}

	w, st, err := syncWithDB(*wPath, *pass, *dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	outputs, settledIDs, err := agg.BuildSettlementOutputs(w.PrimaryAddress())
	if err != nil {
		return err
	}
	tx, err := w.CreateMultiTransfer(outputs, *fee)
	if err != nil {
		return err
	}
	txid := tx.TxID()
	return printJSON(map[string]any{
		"txid":             hex.EncodeToString(txid[:]),
		"settled_receipts": len(settledIDs),
		"tx_hex":           hex.EncodeToString(tx.MarshalCanonical()),
	})
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
