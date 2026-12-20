package messenger

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

func TestMessengerServiceChatsGroupsAttachmentsAndPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	relay, err := NewNode(ctx, Config{EnableRelay: true})
	if err != nil {
		t.Fatalf("relay NewNode: %v", err)
	}
	defer relay.Close()
	relayAddr := relay.Addrs()[0]

	alicePriv, _, _ := crypto.GenerateKey()
	bobPriv, _, _ := crypto.GenerateKey()
	carolPriv, _, _ := crypto.GenerateKey()

	dir := t.TempDir()
	aliceDB := filepath.Join(dir, "alice.db")
	bobDB := filepath.Join(dir, "bob.db")
	carolDB := filepath.Join(dir, "carol.db")

	alice, err := NewService(ctx, ServiceConfig{DBPath: aliceDB, Identity: alicePriv})
	if err != nil {
		t.Fatalf("alice NewService: %v", err)
	}
	bob, err := NewService(ctx, ServiceConfig{DBPath: bobDB, Identity: bobPriv})
	if err != nil {
		t.Fatalf("bob NewService: %v", err)
	}
	carol, err := NewService(ctx, ServiceConfig{DBPath: carolDB, Identity: carolPriv})
	if err != nil {
		t.Fatalf("carol NewService: %v", err)
	}
	defer bob.Close()
	defer carol.Close()

	for _, svc := range []*Service{alice, bob, carol} {
		if err := svc.Store().AddRelay(relayAddr, "local-relay", true); err != nil {
			t.Fatalf("AddRelay: %v", err)
		}
	}

	// 1. Contacts & direct chat (OpenDirectChat must preserve existing wallet_addr/note).
	if err := alice.Store().UpsertContact(Contact{
		PubKey:     bob.PubKey(),
		Alias:      "Bob",
		WalletAddr: bob.PubKey(),
		Note:       "core dev",
	}); err != nil {
		t.Fatalf("UpsertContact alice->bob: %v", err)
	}
	if err := bob.Store().UpsertContact(Contact{PubKey: alice.PubKey(), Alias: "Alice"}); err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	chatAB, err := alice.OpenDirectChat(bob.PubKey(), "Bob")
	if err != nil {
		t.Fatalf("OpenDirectChat: %v", err)
	}
	if c, ok, err := alice.Store().GetContact(bob.PubKey()); err != nil || !ok || c.WalletAddr != bob.PubKey() || c.Note != "core dev" {
		t.Fatalf("OpenDirectChat clobbered contact metadata: ok=%v c=%+v err=%v", ok, c, err)
	}
	if _, err := alice.SendText(ctx, chatAB.ChatID, "Привет, Боб!"); err != nil {
		t.Fatalf("SendText direct: %v", err)
	}
	if _, err := alice.SendAttachment(ctx, chatAB.ChatID, "note.txt", "text/plain", []byte("secret attachment")); err != nil {
		t.Fatalf("SendAttachment: %v", err)
	}

	n, err := bob.SyncRelays(ctx)
	if err != nil || n != 2 {
		t.Fatalf("bob SyncRelays: n=%d err=%v", n, err)
	}
	bobChats, err := bob.Store().ListChats()
	if err != nil || len(bobChats) != 1 || bobChats[0].Title != "Alice" || bobChats[0].UnreadCount != 2 {
		t.Fatalf("unexpected bob chats: %+v (err=%v)", bobChats, err)
	}
	msgs, err := bob.Store().ListMessages(bobChats[0].ChatID, 50)
	if err != nil || len(msgs) != 2 || msgs[0].Body != "Привет, Боб!" || msgs[1].AttachmentName != "note.txt" {
		t.Fatalf("unexpected bob messages: %+v (err=%v)", msgs, err)
	}
	if err := bob.Store().MarkChatRead(bobChats[0].ChatID); err != nil {
		t.Fatalf("MarkChatRead: %v", err)
	}

	// 2. Group chat fan-out to Bob and Carol.
	grp, err := alice.CreateGroupChat("Rosaria Core", []string{bob.PubKey(), carol.PubKey()})
	if err != nil {
		t.Fatalf("CreateGroupChat: %v", err)
	}
	if _, err := alice.SendText(ctx, grp.ChatID, "Welcome to group!"); err != nil {
		t.Fatalf("SendText group: %v", err)
	}
	if n, err := bob.SyncRelays(ctx); err != nil || n != 1 {
		t.Fatalf("bob group sync: n=%d err=%v", n, err)
	}
	if n, err := carol.SyncRelays(ctx); err != nil || n != 1 {
		t.Fatalf("carol group sync: n=%d err=%v", n, err)
	}
	carolChats, _ := carol.Store().ListChats()
	if len(carolChats) != 1 || carolChats[0].Kind != ChatKindGroup || carolChats[0].Title != "Rosaria Core" {
		t.Fatalf("unexpected carol group chats: %+v", carolChats)
	}

	// 3. Verify SQLite persistence across restart.
	_ = alice.Close()
	alice2, err := NewService(ctx, ServiceConfig{DBPath: aliceDB, Identity: alicePriv})
	if err != nil {
		t.Fatalf("alice reopen: %v", err)
	}
	defer alice2.Close()
	reChats, _ := alice2.Store().ListChats()
	if len(reChats) != 2 {
		t.Fatalf("expected 2 persisted chats after reopen, got %d", len(reChats))
	}

	// 4. Verify DecryptEnvelope rejects recipient mismatch (key confusion defense).
	bobPub := crypto.PubKeyCompressed(bobPriv)
	env, err := EncryptEnvelope(alicePriv, bobPub, MsgKindText, [32]byte{}, []byte("for bob only"), time.Hour)
	if err != nil {
		t.Fatalf("EncryptEnvelope: %v", err)
	}
	if _, _, _, _, err := DecryptEnvelope(carolPriv, env); err == nil {
		t.Fatalf("expected DecryptEnvelope to reject wrong recipient")
	}

	// 5. Verify an outsider cannot hijack an existing group's member roster.
	malloryPriv, _, _ := crypto.GenerateKey()
	mallory, err := NewService(ctx, ServiceConfig{
		DBPath:   filepath.Join(t.TempDir(), "mallory.db"),
		Identity: malloryPriv,
	})
	if err != nil {
		t.Fatalf("mallory service: %v", err)
	}
	defer mallory.Close()
	_ = mallory.Store().AddRelay(relayAddr, "local", true)

	var gid [32]byte
	rawGid, _ := hex.DecodeString(grp.GroupID)
	copy(gid[:], rawGid)
	hijackBody, _ := json.Marshal(groupWirePayload{
		Title:   "Hijacked Group",
		Members: []string{carol.PubKey(), mallory.PubKey()},
		Text:    "pwned",
	})
	carolPub := crypto.PubKeyCompressed(carolPriv)
	hijackEnv, err := EncryptEnvelope(malloryPriv, carolPub, MsgKindGroup, gid, hijackBody, time.Hour)
	if err != nil {
		t.Fatalf("EncryptEnvelope hijack: %v", err)
	}
	if err := mallory.node.SendEnvelope(ctx, relayAddr, hijackEnv); err != nil {
		t.Fatalf("SendEnvelope hijack: %v", err)
	}
	_, _ = carol.SyncRelays(ctx)
	carolGrp, ok, _ := carol.Store().GetChat(grp.ChatID)
	if !ok || carolGrp.Title != "Rosaria Core" {
		t.Fatalf("group title was overwritten by outsider: %+v", carolGrp)
	}
	for _, mem := range carolGrp.Members {
		if mem == mallory.PubKey() {
			t.Fatalf("outsider mallory injected into group roster: %+v", carolGrp.Members)
		}
	}
}
