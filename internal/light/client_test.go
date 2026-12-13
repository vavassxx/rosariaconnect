package light

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"path/filepath"
	"testing"

	"github.com/vavassxx/rosariaconnect/internal/api"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/daa"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/storage"
	"github.com/vavassxx/rosariaconnect/internal/types"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

func TestLightClientHeaderSyncDAAAndMerkleProof(t *testing.T) {
	alicePriv, alicePub, _ := crypto.GenerateKey()
	_, bobPub, _ := crypto.GenerateKey()

	p := daa.Params{
		TargetBlockTime:     60,
		Window:              4,
		MaxAdjustmentFactor: 4,
		PowLimitBits:        pow.RegtestBits,
	}

	cb0 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("spv-genesis")}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: alicePub[:]}},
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

	st, err := storage.OpenWithOptions(filepath.Join(t.TempDir(), "full.db"), types.NetworkRegtest, gen, ledger.RegtestBlockReward, storage.Options{
		PoWFunc:   pow.HashSHA256d,
		DAAParams: &p,
	})
	if err != nil {
		t.Fatalf("OpenWithOptions: %v", err)
	}
	defer st.Close()

	// Block 1 contains a TRANSFER tx from Alice to Bob; blocks 2..4 advance past DAA window.
	tx1 := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: cb0.TxID(), Vout: 0}, PubKey: alicePub[:]}},
		Outputs: []types.TxOutput{
			{Value: 15 * types.Coin, RecipientPubKey: bobPub[:]},
			{Value: 34 * types.Coin, RecipientPubKey: alicePub[:]},
		},
	}
	sh, _ := tx1.SigHash(0)
	sig, _ := crypto.Sign(alicePriv, sh)
	tx1.Inputs[0].Signature = sig[:]

	prevHash := gen.Header.Hash()
	prevTS := gen.Header.Timestamp
	for h := uint64(1); h <= 5; h++ {
		nextBits, _, err := st.ExpectedNextBits()
		if err != nil {
			t.Fatalf("ExpectedNextBits h=%d: %v", h, err)
		}
		var hbuf [8]byte
		binary.LittleEndian.PutUint64(hbuf[:], h)
		var txs []types.Tx
		var fee uint64
		if h == 1 {
			fee = 1 * types.Coin
			txs = []types.Tx{tx1}
		}
		cb := types.Tx{
			Version:   types.CurrentSchemaVersion,
			NetworkID: types.NetworkRegtest,
			Type:      types.TxTypeCoinbase,
			Inputs:    []types.TxInput{{Signature: hbuf[:]}},
			Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward + fee, RecipientPubKey: alicePub[:]}},
		}
		all := append([]types.Tx{cb}, txs...)
		txids := make([]types.Hash, len(all))
		for i := range all {
			txids[i] = all[i].TxID()
		}
		blk := types.Block{
			Header: types.BlockHeader{
				Version:      types.CurrentSchemaVersion,
				NetworkID:    types.NetworkRegtest,
				Height:       h,
				PreviousHash: prevHash,
				MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, txids),
				Timestamp:    prevTS + 60,
				Bits:         nextBits,
			},
			Transactions: all,
		}
		pow.Solve(&blk.Header)
		if err := st.ApplyBlock(&blk, ledger.RegtestBlockReward); err != nil {
			t.Fatalf("ApplyBlock h=%d: %v", h, err)
		}
		prevHash = blk.Header.Hash()
		prevTS = blk.Header.Timestamp
	}

	srv, err := api.NewServer(api.Config{ListenAddr: "127.0.0.1:0", NetworkID: types.NetworkRegtest}, st, mempool.New(mempool.DefaultConfig()), nil)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer srv.Close(context.Background())

	// Light Client starts only with genesis header and syncs headers via Core API.
	lc, err := New(gen.Header, types.NetworkRegtest, pow.HashSHA256d, &p)
	if err != nil {
		t.Fatalf("light.New: %v", err)
	}
	rpc := rosaria.NewClient("http://"+srv.Addr(), "")
	if err := lc.SyncFromRPC(context.Background(), rpc); err != nil {
		t.Fatalf("SyncFromRPC: %v", err)
	}
	tipH, tipHash := lc.Tip()
	if tipH != 5 || tipHash != prevHash {
		t.Fatalf("light tip mismatch: got (%d, %x), want (5, %x)", tipH, tipHash, prevHash)
	}

	// Fetch Merkle proof for tx1 (included in block 1) and verify without full block body.
	txid := tx1.TxID()
	proofResp, err := rpc.GetTxProof(context.Background(), hex.EncodeToString(txid[:]))
	if err != nil {
		t.Fatalf("GetTxProof: %v", err)
	}
	confs, err := lc.VerifyTxProof(proofResp)
	if err != nil || confs != 5 {
		t.Fatalf("VerifyTxProof: confs=%d err=%v (want 5)", confs, err)
	}

	// Tampered proof must fail.
	badResp := proofResp
	badResp.TxID = hex.EncodeToString(prevHash[:])
	if _, err := lc.VerifyTxProof(badResp); !errors.Is(err, ErrInvalidTxProof) {
		t.Fatalf("expected ErrInvalidTxProof, got %v", err)
	}
}
