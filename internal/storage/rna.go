package storage

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

// GetAsset returns the registered AssetRecord for id if present.
func (s *Store) GetAsset(id types.Hash) (ledger.AssetRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.GetAsset(id)
}

// ListAssets returns all registered RNA assets currently in state.
func (s *Store) ListAssets() []ledger.AssetRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.utxo.ListAssets()
}

type assetUndoItem struct {
	AssetID types.Hash         `json:"asset_id"`
	Existed bool               `json:"existed"`
	Record  ledger.AssetRecord `json:"record"`
}

func extractTouchedAssetIDs(tx *types.Tx) []types.Hash {
	switch tx.Type {
	case types.TxTypeAssetCreate:
		var cp types.AssetCreatePayload
		if err := cp.UnmarshalCanonical(tx.Payload); err == nil {
			return []types.Hash{types.ComputeAssetID(tx.NetworkID, tx.Version, cp.CreatorPubKey, cp.Nonce)}
		}
	case types.TxTypeAssetMint:
		var mp types.AssetMintPayload
		if err := mp.UnmarshalCanonical(tx.Payload); err == nil {
			return []types.Hash{mp.AssetID}
		}
	case types.TxTypeAssetBurn:
		seen := make(map[types.Hash]struct{})
		var out []types.Hash
		for _, o := range tx.Outputs {
			if len(o.RecipientPubKey) == 0 && o.AssetID != (types.Hash{}) {
				if _, ok := seen[o.AssetID]; !ok {
					seen[o.AssetID] = struct{}{}
					out = append(out, o.AssetID)
				}
			}
		}
		return out
	case types.TxTypeAssetAuthTransfer:
		var ap types.AssetAuthTransferPayload
		if err := ap.UnmarshalCanonical(tx.Payload); err == nil {
			return []types.Hash{ap.AssetID}
		}
	case types.TxTypeAssetAuthRevoke:
		var rp types.AssetAuthRevokePayload
		if err := rp.UnmarshalCanonical(tx.Payload); err == nil {
			return []types.Hash{rp.AssetID}
		}
	}
	return nil
}

func buildAssetUndo(preBlock *ledger.UTXOSet, blk *types.Block) ([]byte, error) {
	var items []assetUndoItem
	for i := 1; i < len(blk.Transactions); i++ {
		for _, aid := range extractTouchedAssetIDs(&blk.Transactions[i]) {
			rec, existed := preBlock.GetAsset(aid)
			items = append(items, assetUndoItem{
				AssetID: aid,
				Existed: existed,
				Record:  rec,
			})
		}
	}
	return json.Marshal(items)
}

func upsertAssetTx(tx *sql.Tx, r *ledger.AssetRecord) error {
	meta := r.MetadataHash
	if meta == nil {
		meta = []byte{}
	}
	authFlag := 0
	if r.AuthActive {
		authFlag = 1
	}
	_, err := tx.Exec(
		`INSERT OR REPLACE INTO assets (asset_id, creator_pub, issuer_pub, name, symbol, decimals, supply, max_supply, auth_active, metadata_hash, created_height)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.AssetID[:], r.CreatorPubKey[:], r.IssuerPubKey[:], r.Name, r.Symbol, r.Decimals,
		encodeUint64(r.Supply), encodeUint64(r.MaxSupply), authFlag, meta, encodeUint64(r.CreatedHeight),
	)
	return err
}

func applyAssetBlockTx(tx *sql.Tx, staged *ledger.UTXOSet, t *types.Tx) error {
	if staged == nil {
		return nil
	}
	for _, aid := range extractTouchedAssetIDs(t) {
		if rec, found := staged.GetAsset(aid); found {
			if err := upsertAssetTx(tx, &rec); err != nil {
				return err
			}
		}
	}
	return nil
}

func restoreAssetUndoTx(tx *sql.Tx, staged *ledger.UTXOSet, blkHash types.Hash) error {
	var data []byte
	if err := tx.QueryRow(`SELECT data FROM asset_undo WHERE hash = ?`, blkHash[:]).Scan(&data); err != nil {
		return nil
	}
	var items []assetUndoItem
	if err := json.Unmarshal(data, &items); err != nil {
		return err
	}
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if !it.Existed {
			staged.RemoveAsset(it.AssetID)
			if _, err := tx.Exec(`DELETE FROM assets WHERE asset_id = ?`, it.AssetID[:]); err != nil {
				return err
			}
		} else {
			staged.InsertAsset(it.Record)
			if err := upsertAssetTx(tx, &it.Record); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) loadAssets() error {
	rows, err := s.db.Query(`SELECT asset_id, creator_pub, issuer_pub, name, symbol, decimals, supply, max_supply, auth_active, metadata_hash, created_height FROM assets`)
	if err != nil {
		return err
	}
	defer rows.Close()

	for rows.Next() {
		var aidBytes, crBytes, isBytes, supBytes, maxBytes, metaHash, chBytes []byte
		var name, symbol string
		var decimals uint32
		var authFlag int
		if err := rows.Scan(&aidBytes, &crBytes, &isBytes, &name, &symbol, &decimals, &supBytes, &maxBytes, &authFlag, &metaHash, &chBytes); err != nil {
			return err
		}
		if len(aidBytes) != 32 || len(crBytes) != crypto.PubKeySize || len(isBytes) != crypto.PubKeySize ||
			len(supBytes) != 8 || len(maxBytes) != 8 || len(chBytes) != 8 {
			return errors.New("storage: corrupt asset row")
		}
		var rec ledger.AssetRecord
		copy(rec.AssetID[:], aidBytes)
		copy(rec.CreatorPubKey[:], crBytes)
		copy(rec.IssuerPubKey[:], isBytes)
		rec.Name = name
		rec.Symbol = symbol
		rec.Decimals = decimals
		rec.Supply = binary.LittleEndian.Uint64(supBytes)
		rec.MaxSupply = binary.LittleEndian.Uint64(maxBytes)
		rec.AuthActive = authFlag != 0
		rec.MetadataHash = append([]byte(nil), metaHash...)
		rec.CreatedHeight = binary.LittleEndian.Uint64(chBytes)
		s.utxo.InsertAsset(rec)
	}
	return rows.Err()
}
