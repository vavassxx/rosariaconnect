package weight

import (
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/types"
)

func TestDynamicBlockWeightBounds(t *testing.T) {
	// Never drops below MinBlockWeight.
	if got := NextBlockWeightLimit(MinBlockWeight, []uint64{1000, 2000, 3000}); got != MinBlockWeight {
		t.Fatalf("expected MinBlockWeight %d, got %d", MinBlockWeight, got)
	}

	// Sudden spam (MaxBlockWeightCeiling) must be capped to +12.5% (1/8) per step.
	got := NextBlockWeightLimit(MinBlockWeight, []uint64{MaxBlockWeightCeiling, MaxBlockWeightCeiling, MaxBlockWeightCeiling})
	wantMax := MinBlockWeight + MinBlockWeight/8
	if got != wantMax {
		t.Fatalf("expected step-limited %d, got %d", wantMax, got)
	}

	// Never exceeds MaxBlockWeightCeiling.
	if got := NextBlockWeightLimit(MaxBlockWeightCeiling, []uint64{MaxBlockWeightCeiling * 2}); got != MaxBlockWeightCeiling {
		t.Fatalf("expected ceiling %d, got %d", MaxBlockWeightCeiling, got)
	}
}

func TestTxWeightIncludesSigCost(t *testing.T) {
	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PubKey: make([]byte, 33), Signature: make([]byte, 64)}},
		Outputs:   []types.TxOutput{{Value: 100, RecipientPubKey: make([]byte, 33)}},
	}
	rawLen := uint64(len(tx.MarshalCanonical()))
	if got := TxWeight(&tx); got != rawLen+SigVerifyWeight {
		t.Fatalf("TxWeight=%d, want %d", got, rawLen+SigVerifyWeight)
	}
}
