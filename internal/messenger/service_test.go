package messenger

import (
	"context"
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

	// 1. Contacts & direct chat.
	if err := bob.Store().UpsertContact(Contact{PubKey: alice.PubKey(), Alias: "Alice"}); err != nil {
		t.Fatalf("UpsertContact: %v", err)
	}
	chatAB, err := alice.OpenDirectChat(bob.PubKey(), "Bob")
	if err != nil {
		t.Fatalf("OpenDirectChat: %v", err)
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
}
