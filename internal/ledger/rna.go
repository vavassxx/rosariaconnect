package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

// AssetCreateMinRegFee is the mandatory consensus registration fee in RSRIA (devnet/regtest)
// required for ASSET_CREATE on top of the normal transaction weight fee.
const AssetCreateMinRegFee uint64 = 15_000 * types.Coin

var ErrInvalidAsset = errors.New("ledger: invalid RNA asset operation")

// AssetRecord holds the on-chain consensus state of a registered Rosaria Native Asset.
type AssetRecord struct {
	AssetID       types.Hash
	CreatorPubKey [crypto.PubKeySize]byte
	IssuerPubKey  [crypto.PubKeySize]byte
	Name          string
	Symbol        string
	Decimals      uint32
	Supply        uint64
	MaxSupply     uint64
	AuthActive    bool
	MetadataHash  []byte
	CreatedHeight uint64
}

// GetAsset returns an AssetRecord if registered.
func (u *UTXOSet) GetAsset(id types.Hash) (AssetRecord, bool) {
	r, ok := u.assets[id]
	return r, ok
}

// ListAssets returns all registered RNA assets in deterministic AssetID order.
func (u *UTXOSet) ListAssets() []AssetRecord {
	out := make([]AssetRecord, 0, len(u.assets))
	for _, r := range u.assets {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		return bytes.Compare(out[i].AssetID[:], out[j].AssetID[:]) < 0
	})
	return out
}

// InsertAsset sets an AssetRecord in the state (used when restoring or rolling back).
func (u *UTXOSet) InsertAsset(rec AssetRecord) {
	u.assets[rec.AssetID] = rec
}

// RemoveAsset deletes an AssetRecord from the state (used during block rollback on reorg).
func (u *UTXOSet) RemoveAsset(id types.Hash) {
	delete(u.assets, id)
}

func isAssetTxType(t types.TxType) bool {
	switch t {
	case types.TxTypeAssetCreate,
		types.TxTypeAssetMint,
		types.TxTypeAssetBurn,
		types.TxTypeAssetAuthTransfer,
		types.TxTypeAssetAuthRevoke:
		return true
	default:
		return false
	}
}

func (u *UTXOSet) validateAssetConservation(
	tx *types.Tx,
	feeRSRIA uint64,
	inByAsset, outByAsset, burnedByAsset map[types.Hash]uint64,
) error {
	var mintedAsset types.Hash
	var mintedAmount uint64

	switch tx.Type {
	case types.TxTypeAssetCreate:
		var cp types.AssetCreatePayload
		if err := cp.UnmarshalCanonical(tx.Payload); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidAsset, err)
		}
		if len(tx.Inputs) == 0 || !bytes.Equal(tx.Inputs[0].PubKey, cp.CreatorPubKey) {
			return fmt.Errorf("%w: first input must be signed by creator", ErrInvalidAsset)
		}
		minRegFee, err := safeAdd(AssetCreateMinRegFee, weight.TxWeight(tx))
		if err != nil || feeRSRIA < minRegFee {
			return fmt.Errorf("%w: registration fee %d < required %d", ErrInvalidAsset, feeRSRIA, minRegFee)
		}
		newID := types.ComputeAssetID(tx.NetworkID, tx.Version, cp.CreatorPubKey, cp.Nonce)
		if _, exists := u.assets[newID]; exists {
			return fmt.Errorf("%w: asset_id already exists", ErrInvalidAsset)
		}
		mintedAsset = newID
		mintedAmount = cp.InitialSupply

	case types.TxTypeAssetMint:
		var mp types.AssetMintPayload
		if err := mp.UnmarshalCanonical(tx.Payload); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidAsset, err)
		}
		rec, exists := u.assets[mp.AssetID]
		if !exists {
			return fmt.Errorf("%w: unknown asset_id", ErrInvalidAsset)
		}
		if !rec.AuthActive {
			return fmt.Errorf("%w: issuer authority has been revoked", ErrInvalidAsset)
		}
		if len(tx.Inputs) == 0 || !bytes.Equal(tx.Inputs[0].PubKey, rec.IssuerPubKey[:]) {
			return fmt.Errorf("%w: first input must be signed by current issuer", ErrInvalidAsset)
		}
		nextSupply, err := safeAdd(rec.Supply, mp.Amount)
		if err != nil {
			return fmt.Errorf("%w: supply overflow", ErrInvalidAsset)
		}
		if rec.MaxSupply > 0 && nextSupply > rec.MaxSupply {
			return fmt.Errorf("%w: mint exceeds max_supply %d", ErrInvalidAsset, rec.MaxSupply)
		}
		mintedAsset = mp.AssetID
		mintedAmount = mp.Amount

	case types.TxTypeAssetBurn:
		if len(tx.Payload) > maxBurnPayloadLen {
			return fmt.Errorf("%w: burn payload exceeds %d", ErrPayloadTooLarge, maxBurnPayloadLen)
		}
		if len(burnedByAsset) == 0 {
			return fmt.Errorf("%w: asset burn tx must burn at least one asset output", ErrInvalidAsset)
		}
		for id, bAmt := range burnedByAsset {
			rec, exists := u.assets[id]
			if !exists || rec.Supply < bAmt {
				return fmt.Errorf("%w: invalid asset burn supply", ErrInvalidAsset)
			}
		}

	case types.TxTypeAssetAuthTransfer:
		var ap types.AssetAuthTransferPayload
		if err := ap.UnmarshalCanonical(tx.Payload); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidAsset, err)
		}
		rec, exists := u.assets[ap.AssetID]
		if !exists || !rec.AuthActive {
			return fmt.Errorf("%w: asset unknown or authority revoked", ErrInvalidAsset)
		}
		if len(tx.Inputs) == 0 || !bytes.Equal(tx.Inputs[0].PubKey, rec.IssuerPubKey[:]) {
			return fmt.Errorf("%w: first input must be signed by current issuer", ErrInvalidAsset)
		}

	case types.TxTypeAssetAuthRevoke:
		var rp types.AssetAuthRevokePayload
		if err := rp.UnmarshalCanonical(tx.Payload); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidAsset, err)
		}
		rec, exists := u.assets[rp.AssetID]
		if !exists || !rec.AuthActive {
			return fmt.Errorf("%w: asset unknown or authority already revoked", ErrInvalidAsset)
		}
		if len(tx.Inputs) == 0 || !bytes.Equal(tx.Inputs[0].PubKey, rec.IssuerPubKey[:]) {
			return fmt.Errorf("%w: first input must be signed by current issuer", ErrInvalidAsset)
		}
	}

	// Verify strict per-AssetID conservation for all non-zero AssetIDs.
	for id, inAmt := range inByAsset {
		if id == (types.Hash{}) {
			continue
		}
		wantOut := inAmt
		if id == mintedAsset {
			var err error
			wantOut, err = safeAdd(inAmt, mintedAmount)
			if err != nil {
				return fmt.Errorf("%w: output overflow", ErrInvalidAsset)
			}
		}
		if outByAsset[id] != wantOut {
			return fmt.Errorf("%w: asset %x conservation mismatch: got %d want %d", ErrInvalidAsset, id[:4], outByAsset[id], wantOut)
		}
	}
	for id, outAmt := range outByAsset {
		if id == (types.Hash{}) {
			continue
		}
		if _, seenIn := inByAsset[id]; seenIn {
			continue
		}
		if id == mintedAsset && outAmt == mintedAmount {
			continue
		}
		return fmt.Errorf("%w: unbacked output for asset %x", ErrInvalidAsset, id[:4])
	}
	if mintedAmount > 0 {
		wantOut, err := safeAdd(inByAsset[mintedAsset], mintedAmount)
		if err != nil || outByAsset[mintedAsset] != wantOut {
			return fmt.Errorf("%w: minted asset %x output %d != expected %d", ErrInvalidAsset, mintedAsset[:4], outByAsset[mintedAsset], wantOut)
		}
	}
	return nil
}

func (u *UTXOSet) applyAssetTx(tx *types.Tx, height uint64) {
	switch tx.Type {
	case types.TxTypeAssetCreate:
		var cp types.AssetCreatePayload
		if err := cp.UnmarshalCanonical(tx.Payload); err == nil {
			id := types.ComputeAssetID(tx.NetworkID, tx.Version, cp.CreatorPubKey, cp.Nonce)
			var pk [crypto.PubKeySize]byte
			copy(pk[:], cp.CreatorPubKey)
			u.assets[id] = AssetRecord{
				AssetID:       id,
				CreatorPubKey: pk,
				IssuerPubKey:  pk,
				Name:          cp.Name,
				Symbol:        cp.Symbol,
				Decimals:      cp.Decimals,
				Supply:        cp.InitialSupply,
				MaxSupply:     cp.MaxSupply,
				AuthActive:    true,
				MetadataHash:  append([]byte(nil), cp.MetadataHash...),
				CreatedHeight: height,
			}
		}
	case types.TxTypeAssetMint:
		var mp types.AssetMintPayload
		if err := mp.UnmarshalCanonical(tx.Payload); err == nil {
			if rec, ok := u.assets[mp.AssetID]; ok {
				rec.Supply += mp.Amount
				u.assets[mp.AssetID] = rec
			}
		}
	case types.TxTypeAssetBurn:
		for _, out := range tx.Outputs {
			if len(out.RecipientPubKey) == 0 && out.AssetID != (types.Hash{}) {
				if rec, ok := u.assets[out.AssetID]; ok && rec.Supply >= out.Value {
					rec.Supply -= out.Value
					u.assets[out.AssetID] = rec
				}
			}
		}
	case types.TxTypeAssetAuthTransfer:
		var ap types.AssetAuthTransferPayload
		if err := ap.UnmarshalCanonical(tx.Payload); err == nil {
			if rec, ok := u.assets[ap.AssetID]; ok {
				copy(rec.IssuerPubKey[:], ap.NewIssuerPubKey)
				u.assets[ap.AssetID] = rec
			}
		}
	case types.TxTypeAssetAuthRevoke:
		var rp types.AssetAuthRevokePayload
		if err := rp.UnmarshalCanonical(tx.Payload); err == nil {
			if rec, ok := u.assets[rp.AssetID]; ok {
				rec.AuthActive = false
				u.assets[rp.AssetID] = rec
			}
		}
	}
}
