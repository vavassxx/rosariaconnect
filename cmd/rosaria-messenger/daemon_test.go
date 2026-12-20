package main

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/messenger"
)

func TestMessengerDaemonEndToEndViaRelay(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	relay, err := messenger.NewNode(ctx, messenger.Config{EnableRelay: true})
	if err != nil {
		t.Fatalf("relay NewNode: %v", err)
	}
	defer relay.Close()
	relayAddr := relay.Addrs()[0]

	dirA := t.TempDir()
	dirB := t.TempDir()
	sockA := filepath.Join(dirA, "a.sock")
	sockB := filepath.Join(dirB, "b.sock")

	dA, err := NewMessengerDaemon(dirA, sockA, "")
	if err != nil {
		t.Fatalf("NewMessengerDaemon A: %v", err)
	}
	if err := dA.Start(); err != nil {
		t.Fatalf("Start A: %v", err)
	}
	defer dA.Close()

	dB, err := NewMessengerDaemon(dirB, sockB, "")
	if err != nil {
		t.Fatalf("NewMessengerDaemon B: %v", err)
	}
	if err := dB.Start(); err != nil {
		t.Fatalf("Start B: %v", err)
	}
	defer dB.Close()

	var stA, stB MessengerStatus
	if err := CallDaemon(sockA, "status", nil, &stA); err != nil {
		t.Fatalf("status A: %v", err)
	}
	if err := CallDaemon(sockB, "status", nil, &stB); err != nil {
		t.Fatalf("status B: %v", err)
	}

	for _, sock := range []string{sockA, sockB} {
		if err := CallDaemon(sock, "add_relay", map[string]any{"maddr": relayAddr, "label": "test", "is_default": true}, nil); err != nil {
			t.Fatalf("add_relay: %v", err)
		}
	}

	var ch messenger.Chat
	if err := CallDaemon(sockA, "open_direct", map[string]string{"peer_pub": stB.PubKey, "alias": "Bob"}, &ch); err != nil {
		t.Fatalf("open_direct: %v", err)
	}
	if err := CallDaemon(sockA, "send_text", map[string]string{"chat_id": ch.ChatID, "text": "hello standalone daemon"}, nil); err != nil {
		t.Fatalf("send_text: %v", err)
	}

	var syncRes map[string]int
	if err := CallDaemon(sockB, "sync_relays", nil, &syncRes); err != nil || syncRes["fetched"] != 1 {
		t.Fatalf("sync_relays B: res=%+v err=%v", syncRes, err)
	}
	var chatsB []messenger.Chat
	if err := CallDaemon(sockB, "list_chats", nil, &chatsB); err != nil || len(chatsB) != 1 || chatsB[0].UnreadCount != 1 {
		t.Fatalf("unexpected chats B: %+v (err=%v)", chatsB, err)
	}
	var msgsB []messenger.StoredMessage
	if err := CallDaemon(sockB, "list_messages", map[string]any{"chat_id": chatsB[0].ChatID, "limit": 20}, &msgsB); err != nil || len(msgsB) != 1 || msgsB[0].Body != "hello standalone daemon" {
		t.Fatalf("unexpected msgs B: %+v (err=%v)", msgsB, err)
	}
}
