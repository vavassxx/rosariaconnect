package ledger

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

func makeCoinbase(netID uint32, height uint64, pub [crypto.PubKeySize]byte, value uint64) types.Tx {
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], height)
	return types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: netID,
		Type:      types.TxTypeCoinbase,
		Inputs: []types.TxInput{
			{Signature: hbuf[:]},
		},
		Outputs: []types.TxOutput{
			{Value: value, RecipientPubKey: pub[:]},
		},
	}
}

func makeBlock(netID uint32, height uint64, prev types.Hash, txs []types.Tx) types.Block {
	txids := make([]types.Hash, len(txs))
	for i := range txs {
		txids[i] = txs[i].TxID()
	}
	return types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    netID,
			Height:       height,
			PreviousHash: prev,
			MerkleRoot:   types.ComputeMerkleRoot(netID, types.CurrentSchemaVersion, txids),
			Timestamp:    1765650000 + height*60,
			Bits:         0x207fffff,
		},
		Transactions: txs,
	}
}

func signTx(t *testing.T, tx *types.Tx, keys ...*secp256k1.PrivateKey) {
	t.Helper()
	for i := range tx.Inputs {
		sh, err := tx.SigHash(i)
		if err != nil {
			t.Fatalf("SigHash(%d): %v", i, err)
		}
		sig, err := crypto.Sign(keys[i], sh)
		if err != nil {
			t.Fatalf("Sign(%d): %v", i, err)
		}
		tx.Inputs[i].Signature = sig[:]
	}
}

func TestTransferBurnAndFees(t *testing.T) {
	alicePriv, alicePub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey alice: %v", err)
	}
	bobPriv, bobPub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey bob: %v", err)
	}
	_ = bobPriv

	u := NewUTXOSet()

	// Block 1: coinbase to Alice (50 RSRIA).
	cb1 := makeCoinbase(types.NetworkRegtest, 1, alicePub, RegtestBlockReward)
	b1 := makeBlock(types.NetworkRegtest, 1, types.Hash{}, []types.Tx{cb1})
	if err := u.ApplyBlock(&b1, types.NetworkRegtest, RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b1: %v", err)
	}
	if u.Len() != 1 {
		t.Fatalf("expected 1 UTXO, got %d", u.Len())
	}

	// Alice sends 20 RSRIA to Bob, 29 RSRIA change, 1 RSRIA fee.
	cb1Out := types.OutPoint{TxID: cb1.TxID(), Vout: 0}
	tx1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs: []types.TxInput{
			{PrevOut: cb1Out, PubKey: alicePub[:]},
		},
		Outputs: []types.TxOutput{
			{Value: 20 * types.Coin, RecipientPubKey: bobPub[:]},
			{Value: 29 * types.Coin, RecipientPubKey: alicePub[:]},
		},
	}
	signTx(t, &tx1, alicePriv)

	fee, burned, err := u.ValidateTx(&tx1, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("ValidateTx tx1: %v", err)
	}
	if fee != 1*types.Coin || burned != 0 {
		t.Fatalf("got fee=%d burned=%d, want fee=%d burned=0", fee, burned, 1*types.Coin)
	}

	// Block 2: miner claims RegtestBlockReward + 1 RSRIA fee.
	cb2 := makeCoinbase(types.NetworkRegtest, 2, alicePub, RegtestBlockReward+fee)
	b2 := makeBlock(types.NetworkRegtest, 2, b1.Header.Hash(), []types.Tx{cb2, tx1})
	if err := u.ApplyBlock(&b2, types.NetworkRegtest, RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b2: %v", err)
	}
	if _, ok := u.Get(cb1Out); ok {
		t.Fatalf("spent UTXO still present")
	}

	// Block 3: Bob burns 5 RSRIA, keeps 14.5 RSRIA change, pays 0.5 RSRIA fee.
	bobOut := types.OutPoint{TxID: tx1.TxID(), Vout: 0}
	burnTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeBurn,
		Inputs: []types.TxInput{
			{PrevOut: bobOut, PubKey: bobPub[:]},
		},
		Outputs: []types.TxOutput{
			{Value: 5 * types.Coin, RecipientPubKey: nil},
			{Value: 14*types.Coin + types.Coin/2, RecipientPubKey: bobPub[:]},
		},
		Payload: []byte("voluntary burn"),
	}
	signTx(t, &burnTx, bobPriv)

	fee, burned, err = u.ValidateTx(&burnTx, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("ValidateTx burnTx: %v", err)
	}
	if fee != types.Coin/2 || burned != 5*types.Coin {
		t.Fatalf("got fee=%d burned=%d", fee, burned)
	}

	cb3 := makeCoinbase(types.NetworkRegtest, 3, alicePub, RegtestBlockReward+fee)
	b3 := makeBlock(types.NetworkRegtest, 3, b2.Header.Hash(), []types.Tx{cb3, burnTx})
	if err := u.ApplyBlock(&b3, types.NetworkRegtest, RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b3: %v", err)
	}
	// Burn output (vout 0) must never enter UTXO set; change (vout 1) must.
	if _, ok := u.Get(types.OutPoint{TxID: burnTx.TxID(), Vout: 0}); ok {
		t.Fatalf("burn output entered UTXO set")
	}
	if _, ok := u.Get(types.OutPoint{TxID: burnTx.TxID(), Vout: 1}); !ok {
		t.Fatalf("burn change output missing from UTXO set")
	}
}

func TestDoubleSpendAndReplayProtection(t *testing.T) {
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	u := NewUTXOSet()
	cb := makeCoinbase(types.NetworkRegtest, 1, pub, RegtestBlockReward)
	b1 := makeBlock(types.NetworkRegtest, 1, types.Hash{}, []types.Tx{cb})
	if err := u.ApplyBlock(&b1, types.NetworkRegtest, RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b1: %v", err)
	}
	utxo := types.OutPoint{TxID: cb.TxID(), Vout: 0}

	// 1. Intra-tx duplicate input.
	dupTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs: []types.TxInput{
			{PrevOut: utxo, PubKey: pub[:]},
			{PrevOut: utxo, PubKey: pub[:]},
		},
		Outputs: []types.TxOutput{{Value: 10 * types.Coin, RecipientPubKey: pub[:]}},
	}
	signTx(t, &dupTx, priv, priv)
	if _, _, err := u.ValidateTx(&dupTx, types.NetworkRegtest); !errors.Is(err, ErrDuplicateInput) {
		t.Fatalf("expected ErrDuplicateInput, got %v", err)
	}

	// 2. Cross-network replay protection.
	validTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: utxo, PubKey: pub[:]}},
		Outputs:   []types.TxOutput{{Value: 49 * types.Coin, RecipientPubKey: pub[:]}},
	}
	signTx(t, &validTx, priv)

	// Replay as-is onto mainnet.
	if _, _, err := u.ValidateTx(&validTx, types.NetworkMainnet); !errors.Is(err, ErrNetworkMismatch) {
		t.Fatalf("expected ErrNetworkMismatch, got %v", err)
	}
	// Replay with mutated NetworkID without re-signing.
	mutatedTx := validTx
	mutatedTx.NetworkID = types.NetworkMainnet
	if _, _, err := u.ValidateTx(&mutatedTx, types.NetworkMainnet); err == nil {
		t.Fatalf("expected signature failure on mutated network_id")
	}

	// 3. Intra-block double spend must fail atomically without mutating UTXOSet.
	competingTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: utxo, PubKey: pub[:]}},
		Outputs:   []types.TxOutput{{Value: 48 * types.Coin, RecipientPubKey: pub[:]}},
	}
	signTx(t, &competingTx, priv)

	beforeHash := u.StateHash(types.NetworkRegtest, types.CurrentSchemaVersion)
	cb2 := makeCoinbase(types.NetworkRegtest, 2, pub, RegtestBlockReward+3*types.Coin)
	b2 := makeBlock(types.NetworkRegtest, 2, b1.Header.Hash(), []types.Tx{cb2, validTx, competingTx})
	if err := u.ApplyBlock(&b2, types.NetworkRegtest, RegtestBlockReward); !errors.Is(err, ErrMissingUTXO) {
		t.Fatalf("expected ErrMissingUTXO for intra-block double spend, got %v", err)
	}
	if u.StateHash(types.NetworkRegtest, types.CurrentSchemaVersion) != beforeHash {
		t.Fatalf("UTXOSet mutated after failed ApplyBlock")
	}

	// 4. Spend in b2, then attempt double-spend in b3.
	cb2ok := makeCoinbase(types.NetworkRegtest, 2, pub, RegtestBlockReward+1*types.Coin)
	b2ok := makeBlock(types.NetworkRegtest, 2, b1.Header.Hash(), []types.Tx{cb2ok, validTx})
	if err := u.ApplyBlock(&b2ok, types.NetworkRegtest, RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b2ok: %v", err)
	}
	if _, _, err := u.ValidateTx(&competingTx, types.NetworkRegtest); !errors.Is(err, ErrMissingUTXO) {
		t.Fatalf("expected ErrMissingUTXO after spend, got %v", err)
	}
}

func TestConsensusHardeningGuards(t *testing.T) {
	priv, pub, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	u := NewUTXOSet()
	cb1 := makeCoinbase(types.NetworkRegtest, 1, pub, RegtestBlockReward)
	b1 := makeBlock(types.NetworkRegtest, 1, types.Hash{}, []types.Tx{cb1})
	if err := u.ApplyBlock(&b1, types.NetworkRegtest, RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock b1: %v", err)
	}
	utxo := types.OutPoint{TxID: cb1.TxID(), Vout: 0}

	// 1. Coinbase without height commitment at height > 0 must fail (BIP-34).
	badCB := makeCoinbase(types.NetworkRegtest, 99, pub, RegtestBlockReward)
	badB2 := makeBlock(types.NetworkRegtest, 2, b1.Header.Hash(), []types.Tx{badCB})
	if err := u.ApplyBlock(&badB2, types.NetworkRegtest, RegtestBlockReward); !errors.Is(err, ErrInvalidCoinbase) {
		t.Fatalf("expected ErrInvalidCoinbase for missing height commitment, got %v", err)
	}

	// 2. TRANSFER with non-empty Payload must fail.
	payloadTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: utxo, PubKey: pub[:]}},
		Outputs:   []types.TxOutput{{Value: 49 * types.Coin, RecipientPubKey: pub[:]}},
		Payload:   []byte("unwanted data"),
	}
	signTx(t, &payloadTx, priv)
	if _, _, err := u.ValidateTx(&payloadTx, types.NetworkRegtest); !errors.Is(err, ErrPayloadTooLarge) {
		t.Fatalf("expected ErrPayloadTooLarge for TRANSFER payload, got %v", err)
	}

	// 3. LockTime > blockHeight must fail in block application.
	lockedTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: utxo, PubKey: pub[:]}},
		Outputs:   []types.TxOutput{{Value: 49 * types.Coin, RecipientPubKey: pub[:]}},
		LockTime:  10,
	}
	signTx(t, &lockedTx, priv)
	cb2 := makeCoinbase(types.NetworkRegtest, 2, pub, RegtestBlockReward+1*types.Coin)
	b2Locked := makeBlock(types.NetworkRegtest, 2, b1.Header.Hash(), []types.Tx{cb2, lockedTx})
	if err := u.ApplyBlock(&b2Locked, types.NetworkRegtest, RegtestBlockReward); !errors.Is(err, ErrLockTimeNotReached) {
		t.Fatalf("expected ErrLockTimeNotReached, got %v", err)
	}
}
