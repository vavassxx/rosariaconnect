package mobile

import (
	"path/filepath"
	"testing"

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
}
