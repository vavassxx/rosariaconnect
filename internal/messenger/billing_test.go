package messenger_test

import (
	"encoding/binary"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

func TestAggregatedDeliverySettlementOnChain(t *testing.T) {
	// Alice (payer) creates a funded wallet; Bob is recipient; Relay1 and Relay2 deliver messages.
	alicePriv, alicePub, _ := crypto.GenerateKey()
	bobPriv, bobPub, _ := crypto.GenerateKey()
	_, relay1Pub, _ := crypto.GenerateKey()
	_, relay2Pub, _ := crypto.GenerateKey()

	// Create a deterministic seed wallet for Alice and fund its primary address in genesis.
	seed, _ := wallet.NewSeed()
	aliceWallet, err := wallet.New(seed, types.NetworkRegtest)
	if err != nil {
		t.Fatalf("wallet.New: %v", err)
	}
	wPub := aliceWallet.PrimaryAddress()

	cb0 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("settlement-genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: wPub[:]}},
	}
	gen := types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  types.NetworkRegtest,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb0.TxID()}),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: []types.Tx{cb0},
	}
	pow.Solve(&gen.Header)

	st, err := storage.Open(filepath.Join(t.TempDir(), "settle.db"), types.NetworkRegtest, gen, ledger.RegtestBlockReward)
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer st.Close()
	if err := aliceWallet.Sync(st, nil); err != nil {
		t.Fatalf("aliceWallet.Sync: %v", err)
	}

	agg := messenger.NewReceiptAggregator()
	const rewardPerMsg = types.Coin / 10 // 0.1 RSRIA per delivered message

	// 3 deliveries via Relay1, 2 deliveries via Relay2.
	for i := range 5 {
		relayPub := relay1Pub
		if i >= 3 {
			relayPub = relay2Pub
		}
		var msgID [32]byte
		msgID[0] = byte(i + 1)
		v, err := messenger.CreateVoucher(alicePriv, msgID, bobPub, relayPub, rewardPerMsg, time.Hour)
		if err != nil {
			t.Fatalf("CreateVoucher %d: %v", i, err)
		}
		rec, err := messenger.AcknowledgeDelivery(bobPriv, v)
		if err != nil {
			t.Fatalf("AcknowledgeDelivery %d: %v", i, err)
		}
		if err := agg.AddReceipt(rec); err != nil {
			t.Fatalf("AddReceipt %d: %v", i, err)
		}
		// Replay of the same voucher must be rejected.
		if err := agg.AddReceipt(rec); !errors.Is(err, messenger.ErrDuplicateVoucher) {
			t.Fatalf("expected ErrDuplicateVoucher, got %v", err)
		}
	}

	// Forged receipt signed by wrong recipient must be rejected.
	vBad, _ := messenger.CreateVoucher(alicePriv, [32]byte{99}, bobPub, relay1Pub, rewardPerMsg, time.Hour)
	if _, err := messenger.AcknowledgeDelivery(alicePriv, vBad); !errors.Is(err, messenger.ErrInvalidReceipt) {
		t.Fatalf("expected ErrInvalidReceipt for wrong recipient signer, got %v", err)
	}

	// Aggregate all 5 receipts into ONE L1 TRANSFER transaction.
	outputs, settledIDs, err := agg.BuildSettlementOutputs(alicePub)
	if err != nil {
		t.Fatalf("BuildSettlementOutputs: %v", err)
	}
	if len(outputs) != 2 || len(settledIDs) != 5 {
		t.Fatalf("expected 2 aggregated outputs and 5 settled receipts, got %d / %d", len(outputs), len(settledIDs))
	}

	const txFee = types.Coin / 100
	tx, err := aliceWallet.CreateMultiTransfer(outputs, txFee)
	if err != nil {
		t.Fatalf("CreateMultiTransfer: %v", err)
	}

	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], 1)
	cb1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward + txFee, RecipientPubKey: wPub[:]}},
	}
	all := []types.Tx{cb1, tx}
	blk1 := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    types.NetworkRegtest,
			Height:       1,
			PreviousHash: gen.Header.Hash(),
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb1.TxID(), tx.TxID()}),
			Timestamp:    1765650060,
			Bits:         pow.RegtestBits,
		},
		Transactions: all,
	}
	pow.Solve(&blk1.Header)
	if err := st.ApplyBlock(&blk1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock: %v", err)
	}

	// Verify exact balances for Relay1 (0.3 RSRIA) and Relay2 (0.2 RSRIA).
	r1 := st.ListUTXOsForPubKey(relay1Pub)
	r2 := st.ListUTXOsForPubKey(relay2Pub)
	if len(r1) != 1 || r1[0].Entry.Value != 3*rewardPerMsg {
		t.Fatalf("unexpected Relay1 payout: %+v", r1)
	}
	if len(r2) != 1 || r2[0].Entry.Value != 2*rewardPerMsg {
		t.Fatalf("unexpected Relay2 payout: %+v", r2)
	}
}
