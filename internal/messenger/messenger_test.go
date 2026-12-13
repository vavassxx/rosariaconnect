package messenger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

func TestDirectStoreAndForwardDedupTTLAndGroups(t *testing.T) {
	ctx := t.Context()

	alicePriv, _, _ := crypto.GenerateKey()
	bobPriv, _, _ := crypto.GenerateKey()
	relayPriv, _, _ := crypto.GenerateKey()
	evePriv, _, _ := crypto.GenerateKey()

	alice, err := NewNode(ctx, Config{Identity: alicePriv})
	if err != nil {
		t.Fatalf("NewNode alice: %v", err)
	}
	defer alice.Close()

	bob, err := NewNode(ctx, Config{Identity: bobPriv})
	if err != nil {
		t.Fatalf("NewNode bob: %v", err)
	}
	defer bob.Close()

	relay, err := NewNode(ctx, Config{Identity: relayPriv, EnableRelay: true})
	if err != nil {
		t.Fatalf("NewNode relay: %v", err)
	}
	defer relay.Close()

	eve, err := NewNode(ctx, Config{Identity: evePriv})
	if err != nil {
		t.Fatalf("NewNode eve: %v", err)
	}
	defer eve.Close()

	// 1. Direct E2EE message Alice -> Bob.
	if _, err := alice.SendDirect(ctx, bob.Addrs()[0], bob.PubKey(), MsgKindText, [32]byte{}, []byte("hello direct")); err != nil {
		t.Fatalf("SendDirect: %v", err)
	}
	if got := bob.Inbox(); len(got) != 1 || string(got[0].Body) != "hello direct" || got[0].SenderPub != alice.PubKey() {
		t.Fatalf("unexpected bob direct inbox: %+v", got)
	}

	// 2. Store-and-forward via Relay (Bob offline / unreachable directly).
	attBytes := []byte("encrypted-file-content")
	attSum := sha256.Sum256(attBytes)
	attJSON, _ := json.Marshal(Attachment{
		Filename: "note.txt",
		MimeType: "text/plain",
		SHA256:   hex.EncodeToString(attSum[:]),
		Data:     attBytes,
	})
	groupID := sha256.Sum256([]byte("dev-group-1"))
	env, err := EncryptEnvelope(alicePriv, bob.PubKey(), MsgKindGroup, groupID, attJSON, time.Hour)
	if err != nil {
		t.Fatalf("EncryptEnvelope: %v", err)
	}
	// Relay cannot decrypt Alice's envelope.
	if _, _, _, _, err := DecryptEnvelope(relayPriv, env); err == nil {
		t.Fatalf("relay must not be able to decrypt E2EE envelope")
	}
	if err := alice.SendEnvelope(ctx, relay.Addrs()[0], env); err != nil {
		t.Fatalf("SendEnvelope to relay: %v", err)
	}
	// Duplicate delivery of the same envelope must be deduplicated cleanly.
	if err := alice.SendEnvelope(ctx, relay.Addrs()[0], env); err != nil {
		t.Fatalf("duplicate SendEnvelope to relay: %v", err)
	}

	// Eve fetches from relay -> gets 0 messages (she cannot fetch Bob's queue).
	if n, err := eve.FetchFromRelay(ctx, relay.Addrs()[0]); err != nil || n != 0 {
		t.Fatalf("expected eve fetch=0, got %d (err=%v)", n, err)
	}

	// Bob fetches from relay -> gets 1 group attachment message.
	fetched, err := bob.FetchFromRelay(ctx, relay.Addrs()[0])
	if err != nil || fetched != 1 {
		t.Fatalf("expected bob fetch=1, got %d (err=%v)", fetched, err)
	}
	// Re-delivering the same envelope directly to Bob must be deduplicated.
	if err := alice.SendEnvelope(ctx, bob.Addrs()[0], env); err != nil {
		t.Fatalf("redelivery to bob: %v", err)
	}
	if len(bob.Inbox()) != 2 {
		t.Fatalf("expected 2 unique messages in bob inbox, got %d", len(bob.Inbox()))
	}
	msg2 := bob.Inbox()[1]
	if msg2.Kind != MsgKindGroup || msg2.GroupID != groupID {
		t.Fatalf("unexpected group message metadata: %+v", msg2)
	}
	var gotAtt Attachment
	if err := json.Unmarshal(msg2.Body, &gotAtt); err != nil || !bytes.Equal(gotAtt.Data, attBytes) {
		t.Fatalf("attachment mismatch: %+v (err=%v)", gotAtt, err)
	}

	// 3. Expired TTL envelope must be rejected by relay.
	expiredEnv, err := EncryptEnvelope(alicePriv, bob.PubKey(), MsgKindText, [32]byte{}, []byte("expired"), -1*time.Minute)
	if err != nil {
		t.Fatalf("EncryptEnvelope expired: %v", err)
	}
	if err := alice.SendEnvelope(ctx, relay.Addrs()[0], expiredEnv); err == nil {
		t.Fatalf("expected relay to reject expired envelope")
	}

	// 4. Relay failure fallback: if relay1 is closed, client switches to relay2.
	relay1Addr := relay.Addrs()[0]
	_ = relay.Close()
	relay2, err := NewNode(ctx, Config{EnableRelay: true})
	if err != nil {
		t.Fatalf("NewNode relay2: %v", err)
	}
	defer relay2.Close()

	if err := alice.SendEnvelope(ctx, relay1Addr, env); err == nil {
		t.Fatalf("expected failure sending to closed relay")
	}
	if _, err := alice.SendDirect(ctx, relay2.Addrs()[0], bob.PubKey(), MsgKindText, [32]byte{}, []byte("via relay2")); err != nil {
		t.Fatalf("fallback to relay2 failed: %v", err)
	}
	if n, err := bob.FetchFromRelay(ctx, relay2.Addrs()[0]); err != nil || n != 1 {
		t.Fatalf("bob fetch from relay2: n=%d err=%v", n, err)
	}
}
