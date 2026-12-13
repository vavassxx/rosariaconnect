package mempool

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

type ledgerValidator struct {
	u     *ledger.UTXOSet
	netID uint32
}

func (v ledgerValidator) ValidateTx(tx *types.Tx) (uint64, uint64, error) {
	return v.u.ValidateTx(tx, v.netID)
}

func setupFundedUTXOs(t *testing.T, count int) (*ledger.UTXOSet, *secp256k1.PrivateKey, [crypto.PubKeySize]byte, []types.OutPoint) {
	t.Helper()
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	u := ledger.NewUTXOSet()
	var outs []types.OutPoint
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], 1)

	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
	}
	for range count {
		cb.Outputs = append(cb.Outputs, types.TxOutput{
			Value:           10 * types.Coin,
			RecipientPubKey: pub[:],
		})
	}
	txids := []types.Hash{cb.TxID()}
	blk := types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  types.NetworkRegtest,
			Height:     1,
			MerkleRoot: types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, txids),
			Timestamp:  1765650060,
			Bits:       0x207fffff,
		},
		Transactions: []types.Tx{cb},
	}
	if err := u.ApplyBlock(&blk, types.NetworkRegtest, uint64(count)*10*types.Coin); err != nil {
		t.Fatalf("ApplyBlock: %v", err)
	}
	for i := range count {
		outs = append(outs, types.OutPoint{TxID: cb.TxID(), Vout: uint32(i)})
	}
	return u, priv, pub, outs
}

func makeSignedTransfer(t *testing.T, priv *secp256k1.PrivateKey, pub [crypto.PubKeySize]byte, in types.OutPoint, fee uint64) types.Tx {
	t.Helper()
	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: in, PubKey: pub[:]}},
		Outputs:   []types.TxOutput{{Value: 10*types.Coin - fee, RecipientPubKey: pub[:]}},
	}
	sh, err := tx.SigHash(0)
	if err != nil {
		t.Fatalf("SigHash: %v", err)
	}
	sig, err := crypto.Sign(priv, sh)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	tx.Inputs[0].Signature = sig[:]
	return tx
}

func TestMempoolOrderingConflictEvictionAndFeeEstimate(t *testing.T) {
	u, priv, pub, outs := setupFundedUTXOs(t, 4)
	val := ledgerValidator{u: u, netID: types.NetworkRegtest}

	// Build a sample tx to know its exact byte size and weight.
	sample := makeSignedTransfer(t, priv, pub, outs[0], 1*types.Coin)
	oneTxBytes := uint64(len(sample.MarshalCanonical()))
	oneTxWeight := weight.TxWeight(&sample)

	// Allow at most 2 transactions in the pool.
	cfg := DefaultConfig()
	cfg.MaxPoolBytes = oneTxBytes*2 + 10
	pool := New(cfg)

	// 1. Fee below MinRelayFeePerWeight must be rejected.
	lowFeeTx := makeSignedTransfer(t, priv, pub, outs[0], 100)
	if err := pool.Add(&lowFeeTx, val); !errors.Is(err, ErrFeeTooLow) {
		t.Fatalf("expected ErrFeeTooLow, got %v", err)
	}

	// 2. Add txA (fee = 1 RSRIA) and txB (fee = 2 RSRIA).
	txA := makeSignedTransfer(t, priv, pub, outs[0], 1*types.Coin)
	txB := makeSignedTransfer(t, priv, pub, outs[1], 2*types.Coin)
	if err := pool.Add(&txA, val); err != nil {
		t.Fatalf("Add txA: %v", err)
	}
	if err := pool.Add(&txB, val); err != nil {
		t.Fatalf("Add txB: %v", err)
	}

	// 3. Conflicting spend of outs[0] must fail with ErrMempoolConflict.
	conflictTx := makeSignedTransfer(t, priv, pub, outs[0], 5*types.Coin)
	if err := pool.Add(&conflictTx, val); !errors.Is(err, ErrMempoolConflict) {
		t.Fatalf("expected ErrMempoolConflict, got %v", err)
	}

	// 4. Adding txC (fee = 3 RSRIA) evicts cheapest txA.
	txC := makeSignedTransfer(t, priv, pub, outs[2], 3*types.Coin)
	if err := pool.Add(&txC, val); err != nil {
		t.Fatalf("Add txC: %v", err)
	}
	if pool.Len() != 2 || pool.Contains(txA.TxID()) || !pool.Contains(txB.TxID()) || !pool.Contains(txC.TxID()) {
		t.Fatalf("unexpected eviction state: len=%d", pool.Len())
	}

	// 5. Adding txD with lower fee than txB (0.5 RSRIA) when pool is full -> ErrMempoolFull.
	txD := makeSignedTransfer(t, priv, pub, outs[3], types.Coin/2)
	if err := pool.Add(&txD, val); !errors.Is(err, ErrMempoolFull) {
		t.Fatalf("expected ErrMempoolFull, got %v", err)
	}

	// 6. SelectForBlock for txC's weight picks highest fee-rate (txC).
	picked := pool.SelectForBlock(weight.TxWeight(&txC))
	if len(picked) != 1 || picked[0].TxID() != txC.TxID() {
		t.Fatalf("SelectForBlock did not pick highest fee-rate tx")
	}

	// 7. EstimateFee under congestion (blockWeightLimit = oneTxWeight) exceeds min fee.
	minEst := cfg.MinRelayFeePerWeight * oneTxWeight
	congestedEst := pool.EstimateFee(oneTxWeight, oneTxWeight)
	if congestedEst <= minEst {
		t.Fatalf("expected congested EstimateFee (%d) > min (%d)", congestedEst, minEst)
	}

	// 8. RemoveConfirmed drops txC.
	pool.RemoveConfirmed([]types.Tx{txC})
	if pool.Len() != 1 || pool.Contains(txC.TxID()) {
		t.Fatalf("RemoveConfirmed failed")
	}
}
