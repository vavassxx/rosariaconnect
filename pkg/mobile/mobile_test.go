package mobile

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func TestMobileFacadeRoundTrip(t *testing.T) {
	seed, err := NewSeed()
	if err != nil {
		t.Fatalf("NewSeed: %v", err)
	}
	bk, err := CreateEncryptedWallet(seed, "android-pass", int64(types.NetworkTestnet))
	if err != nil {
		t.Fatalf("CreateEncryptedWallet: %v", err)
	}
	addr, err := PrimaryAddress(bk, "android-pass")
	if err != nil {
		t.Fatalf("PrimaryAddress: %v", err)
	}
	if err := ValidateAddress(addr); err != nil {
		t.Fatalf("ValidateAddress: %v", err)
	}
	sum, err := SummaryJSON(bk, "android-pass")
	if err != nil || len(sum) == 0 {
		t.Fatalf("SummaryJSON: %v", err)
	}

	// Verify devnet chain DB sync via mobile facade.
	dbPath := filepath.Join(t.TempDir(), "devnet.db")
	st, err := storage.OpenNetwork(dbPath, types.NetworkTestnet)
	if err != nil {
		t.Fatalf("OpenNetwork devnet: %v", err)
	}
	_ = st.Close()

	synced, err := SyncSummaryJSON(bk, "android-pass", dbPath)
	if err != nil || len(synced) == 0 {
		t.Fatalf("SyncSummaryJSON: %v", err)
	}

	// Verify explicit block mining via mobile facade (regtest for fast test execution).
	regSeed, _ := NewSeed()
	regBK, _ := CreateEncryptedWallet(regSeed, "p", int64(types.NetworkRegtest))
	regDB := filepath.Join(t.TempDir(), "reg.db")
	mined, err := MineNextBlock(regBK, "p", regDB)
	if err != nil || len(mined) == 0 {
		t.Fatalf("MineNextBlock: %v", err)
	}

	// Verify off-chain E2EE messaging through a store-and-forward relay.
	relay, err := messenger.NewNode(t.Context(), messenger.Config{EnableRelay: true})
	if err != nil {
		t.Fatalf("NewNode relay: %v", err)
	}
	defer relay.Close()

	bobSeed, _ := NewSeed()
	bobBK, _ := CreateEncryptedWallet(bobSeed, "p2", int64(types.NetworkTestnet))
	bobChatPub, err := MessengerPubKey(bobBK, "p2")
	if err != nil {
		t.Fatalf("MessengerPubKey bob: %v", err)
	}

	if _, err := SendEncryptedViaRelay(bk, "android-pass", relay.Addrs()[0], bobChatPub, "hello from mobile"); err != nil {
		t.Fatalf("SendEncryptedViaRelay: %v", err)
	}
	inboxJSON, err := FetchMessagesFromRelay(bobBK, "p2", relay.Addrs()[0])
	if err != nil {
		t.Fatalf("FetchMessagesFromRelay: %v", err)
	}
	var msgs []map[string]any
	if err := json.Unmarshal([]byte(inboxJSON), &msgs); err != nil || len(msgs) != 1 || msgs[0]["text"] != "hello from mobile" {
		t.Fatalf("unexpected mobile inbox: %s (err=%v)", inboxJSON, err)
	}

	// Start full node + relay + Core API server, verify status and live RPC, and stop cleanly.
	statusJSON, err := StartNodeAndRelay(bk, "android-pass", dbPath, "/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/tcp/0", "127.0.0.1:0", "", "", false, false, 0)
	if err != nil {
		t.Fatalf("StartNodeAndRelay: %v", err)
	}
	var stView map[string]any
	if err := json.Unmarshal([]byte(statusJSON), &stView); err != nil || stView["running"] != true || stView["rpc_addr"] == "" {
		t.Fatalf("unexpected node+relay+api status: %s (err=%v)", statusJSON, err)
	}
	if info, err := RemoteNetworkInfoJSON("http://"+stView["rpc_addr"].(string), ""); err != nil || len(info) == 0 {
		t.Fatalf("embedded Core API unreachable: %v", err)
	}
	if err := StopNodeAndRelay(); err != nil {
		t.Fatalf("StopNodeAndRelay: %v", err)
	}

	// Verify continuous background CPU miner mines at least 1 block and stops cleanly.
	if _, err := StartBackgroundMiner(regBK, "p", regDB, 1); err != nil {
		t.Fatalf("StartBackgroundMiner: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	minedBG := false
	for time.Now().Before(deadline) {
		ms, err := MinerStatusJSON()
		if err == nil {
			var mv map[string]any
			if json.Unmarshal([]byte(ms), &mv) == nil {
				if cnt, ok := mv["blocks_mined"].(float64); ok && cnt >= 1 {
					minedBG = true
					break
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := StopBackgroundMiner(); err != nil {
		t.Fatalf("StopBackgroundMiner: %v", err)
	}
	if !minedBG {
		t.Fatalf("expected background miner to mine at least 1 regtest block")
	}

	// Devnet mining must be rejected when offline (no embedded node or 0 connected peers).
	if _, err := MineNextBlock(bk, "android-pass", dbPath); err == nil {
		t.Fatalf("expected MineNextBlock on devnet without node to fail")
	}
	if _, err := StartBackgroundMiner(bk, "android-pass", dbPath, 1); err == nil {
		t.Fatalf("expected StartBackgroundMiner on devnet without node to fail")
	}
	if _, err := StartNodeAndRelay(bk, "android-pass", dbPath, "/ip4/127.0.0.1/tcp/0", "/ip4/127.0.0.1/tcp/0", "127.0.0.1:0", "", "", false, false, 0); err != nil {
		t.Fatalf("StartNodeAndRelay for offline check: %v", err)
	}
	defer func() { _ = StopNodeAndRelay() }()
	if _, err := StartBackgroundMiner(bk, "android-pass", dbPath, 1); err == nil {
		t.Fatalf("expected StartBackgroundMiner on devnet with 0 peers to fail")
	}
}
