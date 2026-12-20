package storage

import (
	"encoding/binary"
	"path/filepath"
	"testing"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

func signTxInputs(t *testing.T, tx *types.Tx, privs ...*secp256k1.PrivateKey) {
	t.Helper()
	for i := range tx.Inputs {
		sh, err := tx.SigHash(i)
		if err != nil {
			t.Fatalf("SigHash(%d): %v", i, err)
		}
		sig, err := crypto.Sign(privs[i], sh)
		if err != nil {
			t.Fatalf("Sign(%d): %v", i, err)
		}
		tx.Inputs[i].Signature = sig[:]
	}
}

func makeMineBlock(st *Store, minerPub [crypto.PubKeySize]byte, txs []types.Tx, reward uint64) types.Block {
	tipH, tipHash := st.Tip()
	nextH := tipH + 1
	var hbuf [8]byte
	binary.LittleEndian.PutUint64(hbuf[:], nextH)
	var fees uint64
	for i := range txs {
		f, _, err := st.ValidateTx(&txs[i])
		if err == nil {
			fees += f
		}
	}
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: hbuf[:]}},
		Outputs:   []types.TxOutput{{Value: reward + fees, RecipientPubKey: minerPub[:]}},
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
			Height:       nextH,
			PreviousHash: tipHash,
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, txids),
			Timestamp:    1765650000 + nextH*60,
			Bits:         pow.RegtestBits,
		},
		Transactions: all,
	}
	pow.Solve(&blk.Header)
	return blk
}

func TestRNALifecyclePersistenceAndGuards(t *testing.T) {
	privA, pubA, _ := crypto.GenerateKey()
	privB, pubB, _ := crypto.GenerateKey()

	// Seed genesis with 20,000 RSRIA so we can afford the 15,000 RSRIA registration fee.
	genBalance := uint64(20_000) * types.Coin
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("rna-gen")}},
		Outputs:   []types.TxOutput{{Value: genBalance, RecipientPubKey: pubA[:]}},
	}
	gen := types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  types.NetworkRegtest,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: []types.Tx{cb},
	}
	dbPath := filepath.Join(t.TempDir(), "rna.db")
	st, err := Open(dbPath, types.NetworkRegtest, gen, genBalance)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	assetID := types.ComputeAssetID(types.NetworkRegtest, types.CurrentSchemaVersion, pubA[:], 42)
	createPayload := types.AssetCreatePayload{
		Nonce:         42,
		Name:          "Rosaria USD",
		Symbol:        "RUSD",
		Decimals:      6,
		InitialSupply: 1000,
		MaxSupply:     1500,
		CreatorPubKey: pubA[:],
	}.MarshalCanonical()

	genOP := types.OutPoint{TxID: cb.TxID(), Vout: 0}

	// 1. Reject ASSET_CREATE if registration fee is below AssetCreateMinRegFee (15,000 RSRIA) + weight.
	lowFeeTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetCreate,
		Inputs:    []types.TxInput{{PrevOut: genOP, PubKey: pubA[:]}},
		Outputs: []types.TxOutput{
			{Value: genBalance - 100*types.Coin, RecipientPubKey: pubA[:]},
			{Value: 1000, RecipientPubKey: pubA[:], AssetID: assetID},
		},
		Payload: createPayload,
	}
	signTxInputs(t, &lowFeeTx, privA)
	if _, _, err := st.ValidateTx(&lowFeeTx); err == nil {
		t.Fatalf("expected ASSET_CREATE with low fee to be rejected")
	}

	// 2. Valid ASSET_CREATE with >= 15,000 RSRIA + weight fee.
	regFee := ledger.AssetCreateMinRegFee + 2000 // > weight
	createTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetCreate,
		Inputs:    []types.TxInput{{PrevOut: genOP, PubKey: pubA[:]}},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee, RecipientPubKey: pubA[:]},
			{Value: 1000, RecipientPubKey: pubA[:], AssetID: assetID},
		},
		Payload: createPayload,
	}
	signTxInputs(t, &createTx, privA)
	blk1 := makeMineBlock(st, pubA, []types.Tx{createTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock create: %v", err)
	}

	rec, ok := st.GetAsset(assetID)
	if !ok || rec.Supply != 1000 || !rec.AuthActive || rec.Symbol != "RUSD" {
		t.Fatalf("unexpected asset record: ok=%v rec=%+v", ok, rec)
	}

	// 3. Transfer 400 RUSD from A to B (paying RSRIA fee) & verify cross-asset inflation is rejected.
	rsriaOP := types.OutPoint{TxID: createTx.TxID(), Vout: 0}
	assetOP := types.OutPoint{TxID: createTx.TxID(), Vout: 1}
	badXfer := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs: []types.TxInput{
			{PrevOut: rsriaOP, PubKey: pubA[:]},
			{PrevOut: assetOP, PubKey: pubA[:]},
		},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 1000, RecipientPubKey: pubA[:]},
			{Value: 1001, RecipientPubKey: pubB[:], AssetID: assetID}, // inflated by 1!
		},
	}
	signTxInputs(t, &badXfer, privA, privA)
	if _, _, err := st.ValidateTx(&badXfer); err == nil {
		t.Fatalf("expected inflated asset transfer to fail")
	}

	xferTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs: []types.TxInput{
			{PrevOut: rsriaOP, PubKey: pubA[:]},
			{PrevOut: assetOP, PubKey: pubA[:]},
		},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 1000, RecipientPubKey: pubA[:]},
			{Value: 400, RecipientPubKey: pubB[:], AssetID: assetID},
			{Value: 600, RecipientPubKey: pubA[:], AssetID: assetID},
		},
	}
	signTxInputs(t, &xferTx, privA, privA)
	blk2 := makeMineBlock(st, pubA, []types.Tx{xferTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk2, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock xfer: %v", err)
	}

	// 4. Transfer issuer authority from A to B, then mint 500 RUSD as B (reaches MaxSupply=1500).
	rsriaOP2 := types.OutPoint{TxID: xferTx.TxID(), Vout: 0}
	authXferTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetAuthTransfer,
		Inputs:    []types.TxInput{{PrevOut: rsriaOP2, PubKey: pubA[:]}},
		Outputs:   []types.TxOutput{{Value: genBalance - regFee - 2000, RecipientPubKey: pubB[:]}},
		Payload:   types.AssetAuthTransferPayload{AssetID: assetID, NewIssuerPubKey: pubB[:]}.MarshalCanonical(),
	}
	signTxInputs(t, &authXferTx, privA)
	blk3 := makeMineBlock(st, pubA, []types.Tx{authXferTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk3, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock auth transfer: %v", err)
	}

	rsriaB := types.OutPoint{TxID: authXferTx.TxID(), Vout: 0}
	mintTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetMint,
		Inputs:    []types.TxInput{{PrevOut: rsriaB, PubKey: pubB[:]}},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 3000, RecipientPubKey: pubB[:]},
			{Value: 500, RecipientPubKey: pubB[:], AssetID: assetID},
		},
		Payload: types.AssetMintPayload{AssetID: assetID, Amount: 500}.MarshalCanonical(),
	}
	signTxInputs(t, &mintTx, privB)
	blk4 := makeMineBlock(st, pubA, []types.Tx{mintTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk4, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock mint: %v", err)
	}

	// 5. Burn 200 RUSD and revoke issuer authority as B.
	rsriaB2 := types.OutPoint{TxID: mintTx.TxID(), Vout: 0}
	assetB := types.OutPoint{TxID: mintTx.TxID(), Vout: 1}
	burnTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetBurn,
		Inputs: []types.TxInput{
			{PrevOut: rsriaB2, PubKey: pubB[:]},
			{PrevOut: assetB, PubKey: pubB[:]},
		},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 4000, RecipientPubKey: pubB[:]},
			{Value: 200, AssetID: assetID}, // empty RecipientPubKey => burned
			{Value: 300, RecipientPubKey: pubB[:], AssetID: assetID},
		},
	}
	signTxInputs(t, &burnTx, privB, privB)

	rsriaB3 := types.OutPoint{TxID: burnTx.TxID(), Vout: 0}
	revokeTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetAuthRevoke,
		Inputs:    []types.TxInput{{PrevOut: rsriaB3, PubKey: pubB[:]}},
		Outputs:   []types.TxOutput{{Value: genBalance - regFee - 5000, RecipientPubKey: pubB[:]}},
		Payload:   types.AssetAuthRevokePayload{AssetID: assetID}.MarshalCanonical(),
	}
	signTxInputs(t, &revokeTx, privB)
	blk5 := makeMineBlock(st, pubA, []types.Tx{burnTx, revokeTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk5, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock burn+revoke: %v", err)
	}
	_ = weight.TxWeight(&revokeTx)
	_ = st.Close()

	// 6. Reopen SQLite store and verify asset state persisted cleanly.
	reopened, err := Open(dbPath, types.NetworkRegtest, gen, genBalance)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer reopened.Close()

	rec2, ok := reopened.GetAsset(assetID)
	if !ok || rec2.Supply != 1300 || rec2.AuthActive || rec2.IssuerPubKey != pubB || rec2.CreatorPubKey != pubA {
		t.Fatalf("reopened asset mismatch: ok=%v rec=%+v", ok, rec2)
	}
}

func TestReorgPreservesRNAUTXOAssetID(t *testing.T) {
	privA, pubA, _ := crypto.GenerateKey()
	_, pubB, _ := crypto.GenerateKey()

	genBalance := uint64(20_000) * types.Coin
	cb := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: []byte("rna-reorg-gen")}},
		Outputs:   []types.TxOutput{{Value: genBalance, RecipientPubKey: pubA[:]}},
	}
	gen := types.Block{
		Header: types.BlockHeader{
			Version:    types.CurrentSchemaVersion,
			NetworkID:  types.NetworkRegtest,
			Height:     0,
			MerkleRoot: types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb.TxID()}),
			Timestamp:  1765650000,
			Bits:       pow.RegtestBits,
		},
		Transactions: []types.Tx{cb},
	}
	dbPath := filepath.Join(t.TempDir(), "rna_reorg.db")

	st, err := Open(dbPath, types.NetworkRegtest, gen, genBalance)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Block 1: reject phantom RNA mint (InitialSupply > 0 with zero backing asset outputs).
	genTxID := cb.TxID()
	regFee := ledger.AssetCreateMinRegFee
	assetID := types.ComputeAssetID(types.NetworkRegtest, types.CurrentSchemaVersion, pubA[:], 77)
	phantomCreate := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetCreate,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: genTxID, Vout: 0}, PubKey: pubA[:]}},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 1000, RecipientPubKey: pubA[:]},
		},
		Payload: types.AssetCreatePayload{
			Nonce:         77,
			Name:          "Phantom",
			Symbol:        "PHNT",
			Decimals:      0,
			InitialSupply: 1_000_000,
			MaxSupply:     1_000_000,
			CreatorPubKey: pubA[:],
		}.MarshalCanonical(),
	}
	signTxInputs(t, &phantomCreate, privA)
	if _, _, err := st.ValidateTx(&phantomCreate); err == nil {
		t.Fatalf("expected phantom RNA create with zero asset outputs to be rejected")
	}

	// Valid Block 1: create RNA token with 1,000,000 units.
	createTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeAssetCreate,
		Inputs:    []types.TxInput{{PrevOut: types.OutPoint{TxID: genTxID, Vout: 0}, PubKey: pubA[:]}},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 1000, RecipientPubKey: pubA[:]},
			{Value: 1_000_000, RecipientPubKey: pubA[:], AssetID: assetID},
		},
		Payload: types.AssetCreatePayload{
			Nonce:         77,
			Name:          "Reorg Token",
			Symbol:        "RORG",
			Decimals:      0,
			InitialSupply: 1_000_000,
			MaxSupply:     1_000_000,
			CreatorPubKey: pubA[:],
		}.MarshalCanonical(),
	}
	signTxInputs(t, &createTx, privA)
	blk1 := makeMineBlock(st, pubA, []types.Tx{createTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk1, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock blk1: %v", err)
	}

	// Branch A (block 2A): spend the RNA UTXO to B.
	rsriaOP := types.OutPoint{TxID: createTx.TxID(), Vout: 0}
	assetOP := types.OutPoint{TxID: createTx.TxID(), Vout: 1}
	xferTx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeTransfer,
		Inputs: []types.TxInput{
			{PrevOut: rsriaOP, PubKey: pubA[:]},
			{PrevOut: assetOP, PubKey: pubA[:]},
		},
		Outputs: []types.TxOutput{
			{Value: genBalance - regFee - 2000, RecipientPubKey: pubA[:]},
			{Value: 1_000_000, RecipientPubKey: pubB[:], AssetID: assetID},
		},
	}
	signTxInputs(t, &xferTx, privA, privA)
	blk2A := makeMineBlock(st, pubA, []types.Tx{xferTx}, ledger.RegtestBlockReward)
	if err := st.ApplyBlock(&blk2A, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock blk2A: %v", err)
	}

	// Branch B (blocks 2B + 3B built on top of blk1): heavier chain triggers reorg disconnecting blk2A.
	blk1Hash := blk1.Header.Hash()
	var h2, h3 [8]byte
	binary.LittleEndian.PutUint64(h2[:], 2)
	binary.LittleEndian.PutUint64(h3[:], 3)
	cb2B := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: h2[:]}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: pubB[:]}},
	}
	blk2B := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    types.NetworkRegtest,
			Height:       2,
			PreviousHash: blk1Hash,
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb2B.TxID()}),
			Timestamp:    blk1.Header.Timestamp + 10,
			Bits:         blk1.Header.Bits,
		},
		Transactions: []types.Tx{cb2B},
	}
	pow.SolveWith(&blk2B.Header, pow.HashSHA256d)
	if err := st.ApplyBlock(&blk2B, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock blk2B: %v", err)
	}

	cb3B := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: types.NetworkRegtest,
		Type:      types.TxTypeCoinbase,
		Inputs:    []types.TxInput{{Signature: h3[:]}},
		Outputs:   []types.TxOutput{{Value: ledger.RegtestBlockReward, RecipientPubKey: pubB[:]}},
	}
	blk3B := types.Block{
		Header: types.BlockHeader{
			Version:      types.CurrentSchemaVersion,
			NetworkID:    types.NetworkRegtest,
			Height:       3,
			PreviousHash: blk2B.Header.Hash(),
			MerkleRoot:   types.ComputeMerkleRoot(types.NetworkRegtest, types.CurrentSchemaVersion, []types.Hash{cb3B.TxID()}),
			Timestamp:    blk2B.Header.Timestamp + 10,
			Bits:         blk2B.Header.Bits,
		},
		Transactions: []types.Tx{cb3B},
	}
	pow.SolveWith(&blk3B.Header, pow.HashSHA256d)
	if err := st.ApplyBlock(&blk3B, ledger.RegtestBlockReward); err != nil {
		t.Fatalf("ApplyBlock blk3B: %v", err)
	}

	// Verify the restored RNA UTXO kept its exact AssetID and did NOT turn into native RSRIA!
	restored, ok := st.utxo.Get(assetOP)
	if !ok {
		t.Fatalf("expected asset UTXO to be restored after reorg")
	}
	if restored.AssetID != assetID {
		t.Fatalf("CRITICAL: reorg lost RNA AssetID! got %x, want %x", restored.AssetID, assetID)
	}
	if restored.Value != 1_000_000 {
		t.Fatalf("unexpected restored value: %d", restored.Value)
	}
}
