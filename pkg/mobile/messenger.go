package mobile

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

var (
	msgSvcMu  sync.Mutex
	activeMsg *messenger.Service
)

func getMessengerSvc() (*messenger.Service, error) {
	msgSvcMu.Lock()
	defer msgSvcMu.Unlock()
	if activeMsg == nil {
		return nil, errors.New("mobile: messenger service is not started")
	}
	return activeMsg, nil
}

// MessengerGenerateIdentityHex generates a standalone 32-byte secp256k1 private key hex
// for users who start Rosaria Messenger before linking a wallet.
func MessengerGenerateIdentityHex() (string, error) {
	priv, _, err := crypto.GenerateKey()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(priv.Serialize()), nil
}

// WalletExportMessengerBridgeJSON derives ONLY the isolated account-1 E2EE messenger key
// (never exposing the wallet seed or L1 spending key) along with node/relay settings so the
// standalone Messenger app can link to the user's wallet and node.
func WalletExportMessengerBridgeJSON(backupJSON []byte, passphrase, rpcURL, rpcToken, relayMaddr string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	mPriv, mPub, err := w.DeriveMessengerKey()
	if err != nil {
		return "", err
	}
	wPub := w.PrimaryAddress()
	b, err := json.Marshal(map[string]any{
		"network_id":         w.Summary().NetworkID,
		"wallet_address":     hex.EncodeToString(wPub[:]),
		"messenger_pub":      hex.EncodeToString(mPub[:]),
		"messenger_priv_hex": hex.EncodeToString(mPriv.Serialize()),
		"rpc_url":            strings.TrimSpace(rpcURL),
		"rpc_token":          strings.TrimSpace(rpcToken),
		"relay":              strings.TrimSpace(relayMaddr),
	})
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// MessengerStart initializes the SQLite-backed E2EE messenger service with identityPrivHex.
func MessengerStart(dbPath, identityPrivHex, listenAddr string) (string, error) {
	rawPriv, err := hex.DecodeString(strings.TrimSpace(identityPrivHex))
	if err != nil || len(rawPriv) != 32 {
		return "", errors.New("mobile: identityPrivHex must be 64-char hex")
	}
	priv := secp256k1.PrivKeyFromBytes(rawPriv)
	if priv.Key.IsZero() {
		return "", errors.New("mobile: zero identity key")
	}

	msgSvcMu.Lock()
	defer msgSvcMu.Unlock()
	if activeMsg != nil {
		_ = activeMsg.Close()
		activeMsg = nil
	}
	var addrs []string
	if strings.TrimSpace(listenAddr) != "" {
		addrs = []string{strings.TrimSpace(listenAddr)}
	}
	svc, err := messenger.NewService(context.Background(), messenger.ServiceConfig{
		DBPath:      dbPath,
		Identity:    priv,
		ListenAddrs: addrs,
	})
	if err != nil {
		return "", err
	}
	activeMsg = svc
	b, _ := json.Marshal(map[string]any{
		"running": true,
		"pubkey":  svc.PubKey(),
		"addrs":   svc.Addrs(),
	})
	return string(b), nil
}

// MessengerStop stops the active messenger service and closes its SQLite database.
func MessengerStop() error {
	msgSvcMu.Lock()
	svc := activeMsg
	activeMsg = nil
	msgSvcMu.Unlock()
	if svc == nil {
		return nil
	}
	return svc.Close()
}

// MessengerStatusJSON returns the active messenger service pubkey and multiaddrs.
func MessengerStatusJSON() (string, error) {
	msgSvcMu.Lock()
	svc := activeMsg
	msgSvcMu.Unlock()
	if svc == nil {
		return `{"running":false}`, nil
	}
	b, _ := json.Marshal(map[string]any{
		"running": true,
		"pubkey":  svc.PubKey(),
		"addrs":   svc.Addrs(),
	})
	return string(b), nil
}

func MessengerUpsertContact(pubHex, alias, walletAddr, note, relayAddr string) error {
	svc, err := getMessengerSvc()
	if err != nil {
		return err
	}
	if _, err := crypto.ParsePubKeyHex(pubHex); err != nil {
		return err
	}
	return svc.Store().UpsertContact(messenger.Contact{
		PubKey:     pubHex,
		Alias:      alias,
		WalletAddr: walletAddr,
		Note:       note,
		RelayAddr:  relayAddr,
	})
}

func MessengerListContactsJSON() (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	list, err := svc.Store().ListContacts()
	if err != nil {
		return "", err
	}
	if list == nil {
		list = []messenger.Contact{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

func MessengerDeleteContact(pubHex string) error {
	svc, err := getMessengerSvc()
	if err != nil {
		return err
	}
	return svc.Store().DeleteContact(pubHex)
}

func MessengerOpenDirectChat(peerPubHex, alias string) (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	ch, err := svc.OpenDirectChat(peerPubHex, alias)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(ch)
	return string(b), err
}

func MessengerCreateGroupChat(title, membersCSV string) (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	var members []string
	for _, s := range strings.Split(membersCSV, ",") {
		if t := strings.TrimSpace(s); t != "" {
			members = append(members, t)
		}
	}
	ch, err := svc.CreateGroupChat(title, members)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(ch)
	return string(b), err
}

func MessengerListChatsJSON() (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	list, err := svc.Store().ListChats()
	if err != nil {
		return "", err
	}
	if list == nil {
		list = []messenger.Chat{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

func MessengerMarkChatRead(chatID string) error {
	svc, err := getMessengerSvc()
	if err != nil {
		return err
	}
	return svc.Store().MarkChatRead(chatID)
}

func MessengerDeleteChat(chatID string) error {
	svc, err := getMessengerSvc()
	if err != nil {
		return err
	}
	return svc.Store().DeleteChat(chatID)
}

func MessengerListMessagesJSON(chatID string, limit int64) (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	list, err := svc.Store().ListMessages(chatID, int(limit))
	if err != nil {
		return "", err
	}
	if list == nil {
		list = []messenger.StoredMessage{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

func MessengerSendText(chatID, text string) (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	msg, err := svc.SendText(ctx, chatID, text)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(msg)
	return string(b), err
}

func MessengerSendAttachment(chatID, filename, mimeType string, data []byte) (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	msg, err := svc.SendAttachment(ctx, chatID, filename, mimeType, data)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(msg)
	return string(b), err
}

func MessengerAddRelay(maddr, label string, isDefault bool) error {
	svc, err := getMessengerSvc()
	if err != nil {
		return err
	}
	return svc.Store().AddRelay(maddr, label, isDefault)
}

func MessengerRemoveRelay(maddr string) error {
	svc, err := getMessengerSvc()
	if err != nil {
		return err
	}
	return svc.Store().RemoveRelay(maddr)
}

func MessengerListRelaysJSON() (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	list, err := svc.Store().ListRelays()
	if err != nil {
		return "", err
	}
	if list == nil {
		list = []messenger.RelayEntry{}
	}
	b, err := json.Marshal(list)
	return string(b), err
}

func MessengerSyncRelaysJSON() (string, error) {
	svc, err := getMessengerSvc()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	n, err := svc.SyncRelays(ctx)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(map[string]any{"synced": n})
	return string(b), nil
}
