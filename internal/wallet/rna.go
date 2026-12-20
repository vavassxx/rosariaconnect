package wallet

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"math/bits"
	"sort"
	"strconv"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/weight"
)

// ParseAssetIDHex decodes a 64-character non-zero RNA AssetID hex string.
func ParseAssetIDHex(s string) (types.Hash, error) {
	var id types.Hash
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != 32 {
		return id, errors.New("wallet: asset_id must be 64-char hex")
	}
	copy(id[:], raw)
	if id == (types.Hash{}) {
		return id, types.ErrZeroAssetID
	}
	return id, nil
}

// AssetBalance returns the wallet's confirmed/loaded balance for a specific RNA AssetID.
func (w *Wallet) AssetBalance(assetID types.Hash) uint64 {
	if assetID == (types.Hash{}) {
		return w.Summary().Balance
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	var total uint64
	for _, u := range w.utxos {
		if u.AssetID != assetID {
			continue
		}
		sum, carry := bits.Add64(total, u.Value, 0)
		if carry == 0 {
			total = sum
		}
	}
	return total
}

// AssetBalances returns a map of all non-zero RNA AssetID balances held by the wallet.
func (w *Wallet) AssetBalances() map[types.Hash]uint64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make(map[types.Hash]uint64)
	for _, u := range w.utxos {
		if u.AssetID == (types.Hash{}) {
			continue
		}
		sum, carry := bits.Add64(out[u.AssetID], u.Value, 0)
		if carry == 0 {
			out[u.AssetID] = sum
		}
	}
	return out
}

// FormatAssetAmount formats an integer token amount with decimals using pure integer arithmetic.
func FormatAssetAmount(amount uint64, decimals uint32) string {
	if decimals == 0 {
		return strconv.FormatUint(amount, 10)
	}
	if decimals > types.MaxAssetDecimals {
		decimals = types.MaxAssetDecimals
	}
	scale := pow10Uint64(decimals)
	whole := amount / scale
	frac := amount % scale
	if frac == 0 {
		return strconv.FormatUint(whole, 10)
	}
	fracStr := fmt.Sprintf("%0*d", decimals, frac)
	fracStr = strings.TrimRight(fracStr, "0")
	return fmt.Sprintf("%d.%s", whole, fracStr)
}

// ParseAssetAmount parses a decimal string into base integer units for the given decimals.
func ParseAssetAmount(raw string, decimals uint32) (uint64, error) {
	if decimals > types.MaxAssetDecimals {
		return 0, fmt.Errorf("wallet: decimals %d > %d", decimals, types.MaxAssetDecimals)
	}
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(s, "-") {
		return 0, errors.New("wallet: invalid amount")
	}
	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, errors.New("wallet: invalid decimal amount")
	}
	wholeStr := parts[0]
	if wholeStr == "" {
		wholeStr = "0"
	}
	whole, err := strconv.ParseUint(wholeStr, 10, 64)
	if err != nil {
		return 0, errors.New("wallet: invalid whole part")
	}
	scale := pow10Uint64(decimals)
	hi, wholeUnits := bits.Mul64(whole, scale)
	if hi > 0 {
		return 0, errors.New("wallet: amount overflow")
	}
	var fracUnits uint64
	if len(parts) == 2 && parts[1] != "" {
		fracStr := parts[1]
		if uint32(len(fracStr)) > decimals {
			return 0, fmt.Errorf("wallet: too many decimal places (max %d)", decimals)
		}
		padded := fracStr + strings.Repeat("0", int(decimals)-len(fracStr))
		fracUnits, err = strconv.ParseUint(padded, 10, 64)
		if err != nil {
			return 0, errors.New("wallet: invalid fractional part")
		}
	}
	total, carry := bits.Add64(wholeUnits, fracUnits, 0)
	if carry != 0 {
		return 0, errors.New("wallet: amount overflow")
	}
	return total, nil
}

func pow10Uint64(n uint32) uint64 {
	v := uint64(1)
	for i := uint32(0); i < n; i++ {
		v *= 10
	}
	return v
}

func (w *Wallet) sortedAssetUTXOsLocked(assetID types.Hash) []ownedUTXO {
	out := make([]ownedUTXO, 0)
	for op, u := range w.utxos {
		if u.AssetID != assetID {
			continue
		}
		priv, ok := w.keys[u.PubKey]
		if !ok {
			continue
		}
		out = append(out, ownedUTXO{op: op, u: u, priv: priv})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].u.Value != out[j].u.Value {
			return out[i].u.Value > out[j].u.Value
		}
		if c := bytes.Compare(out[i].op.TxID[:], out[j].op.TxID[:]); c != 0 {
			return c < 0
		}
		return out[i].op.Vout < out[j].op.Vout
	})
	return out
}

// CreateAsset builds and signs an ASSET_CREATE transaction registering a new RNA token.
// The mandatory consensus registration fee (ledger.AssetCreateMinRegFee = 15,000 RSRIA) plus
// exact weight fee is automatically included when manualFee == 0.
func (w *Wallet) CreateAsset(
	name, symbol string,
	decimals uint32,
	initialSupply, maxSupply, nonce uint64,
	feePerWeight, minFeePerWeight, manualFee uint64,
) (types.Tx, types.Hash, FeeQuote, error) {
	defMin := mempool.DefaultConfig().MinRelayFeePerWeight
	if minFeePerWeight == 0 {
		minFeePerWeight = defMin
	}
	if feePerWeight < minFeePerWeight {
		feePerWeight = minFeePerWeight
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	creatorPub := w.pubOrder[0]
	cp := types.AssetCreatePayload{
		Nonce:         nonce,
		Name:          strings.TrimSpace(name),
		Symbol:        strings.TrimSpace(symbol),
		Decimals:      decimals,
		InitialSupply: initialSupply,
		MaxSupply:     maxSupply,
		CreatorPubKey: creatorPub[:],
	}
	if err := cp.Validate(); err != nil {
		return types.Tx{}, types.Hash{}, FeeQuote{}, err
	}
	payload := cp.MarshalCanonical()
	assetID := types.ComputeAssetID(w.networkID, types.CurrentSchemaVersion, creatorPub[:], nonce)

	candidates := w.sortedNativeUTXOsLocked()
	// Ensure first input belongs to creatorPub (required by consensus).
	for i := range candidates {
		if candidates[i].u.PubKey == creatorPub {
			if i != 0 {
				candidates[0], candidates[i] = candidates[i], candidates[0]
			}
			break
		}
	}
	if len(candidates) == 0 || candidates[0].u.PubKey != creatorPub {
		return types.Tx{}, types.Hash{}, FeeQuote{}, fmt.Errorf("%w: creator address has no RSRIA UTXOs", ErrInsufficientFunds)
	}

	var dummySig [crypto.SignatureSize]byte
	estFee := manualFee
	if estFee == 0 {
		estFee = ledger.AssetCreateMinRegFee
	}

	var chosenInputs []types.TxInput
	var chosenPrivs []*secp256k1.PrivateKey
	var chosenOutputs []types.TxOutput
	var quote FeeQuote
	converged := false

	maxIter := len(candidates) + 4
	if maxIter < 8 {
		maxIter = 8
	}
	for iter := 0; iter < maxIter; iter++ {
		var inputs []types.TxInput
		var privs []*secp256k1.PrivateKey
		var collected uint64
		for _, c := range candidates {
			inputs = append(inputs, types.TxInput{
				PrevOut:   c.op,
				PubKey:    c.u.PubKey[:],
				Signature: dummySig[:],
			})
			privs = append(privs, c.priv)
			sum, ov := bits.Add64(collected, c.u.Value, 0)
			if ov != 0 {
				return types.Tx{}, types.Hash{}, FeeQuote{}, errors.New("wallet: balance overflow")
			}
			collected = sum
			if collected >= estFee {
				break
			}
		}
		if collected < estFee {
			return types.Tx{}, types.Hash{}, FeeQuote{}, fmt.Errorf("%w: have %d, need %d (15,000 RSRIA reg fee + network fee)", ErrInsufficientFunds, collected, estFee)
		}

		var outputs []types.TxOutput
		if change := collected - estFee; change > 0 {
			outputs = append(outputs, types.TxOutput{Value: change, RecipientPubKey: creatorPub[:]})
		}
		if initialSupply > 0 {
			outputs = append(outputs, types.TxOutput{
				Value:           initialSupply,
				RecipientPubKey: creatorPub[:],
				AssetID:         assetID,
			})
		}

		tx := types.Tx{
			Version:   types.CurrentSchemaVersion,
			NetworkID: w.networkID,
			Type:      types.TxTypeAssetCreate,
			Inputs:    inputs,
			Outputs:   outputs,
			Payload:   payload,
		}
		txW := weight.TxWeight(&tx)
		minHi, relayMin := bits.Mul64(minFeePerWeight, txW)
		recHi, relayRec := bits.Mul64(feePerWeight, txW)
		if minHi > 0 || recHi > 0 {
			return types.Tx{}, types.Hash{}, FeeQuote{}, errors.New("wallet: asset relay fee overflow")
		}
		minTotal, ov1 := bits.Add64(ledger.AssetCreateMinRegFee, relayMin, 0)
		recTotal, ov2 := bits.Add64(ledger.AssetCreateMinRegFee, relayRec, 0)
		if ov1 != 0 || ov2 != 0 {
			return types.Tx{}, types.Hash{}, FeeQuote{}, errors.New("wallet: asset fee overflow")
		}
		if recTotal < minTotal {
			recTotal = minTotal
		}
		quote = FeeQuote{
			Inputs:          len(inputs),
			Outputs:         len(outputs),
			Weight:          txW,
			MinFee:          minTotal,
			Fee:             estFee,
			MinFeePerWeight: minFeePerWeight,
			FeePerWeight:    feePerWeight,
		}
		if manualFee > 0 {
			if manualFee < minTotal {
				return types.Tx{}, types.Hash{}, quote, fmt.Errorf("wallet: asset creation fee %d below minimum %d", manualFee, minTotal)
			}
			chosenInputs, chosenPrivs, chosenOutputs = inputs, privs, outputs
			converged = true
			break
		}
		if estFee >= recTotal {
			chosenInputs, chosenPrivs, chosenOutputs = inputs, privs, outputs
			converged = true
			break
		}
		estFee = recTotal
	}
	if !converged {
		return types.Tx{}, types.Hash{}, quote, errors.New("wallet: asset creation fee estimation failed to converge")
	}

	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: w.networkID,
		Type:      types.TxTypeAssetCreate,
		Inputs:    chosenInputs,
		Outputs:   chosenOutputs,
		Payload:   payload,
	}
	for i := range tx.Inputs {
		tx.Inputs[i].Signature = nil
		sh, err := tx.SigHash(i)
		if err != nil {
			return types.Tx{}, types.Hash{}, FeeQuote{}, err
		}
		sig, err := crypto.Sign(chosenPrivs[i], sh)
		if err != nil {
			return types.Tx{}, types.Hash{}, FeeQuote{}, err
		}
		tx.Inputs[i].Signature = sig[:]
	}
	txid := tx.TxID()
	w.txs[txid] = &TrackedTx{TxID: txid, Status: TxStatusUnconfirmed}
	quote.Weight = weight.TxWeight(&tx)
	return tx, assetID, quote, nil
}

// CreateAssetTransfer builds and signs a TRANSFER transaction moving amount units of assetID
// to toPub while paying the exact network fee in native RSRIA.
func (w *Wallet) CreateAssetTransfer(
	assetID types.Hash,
	toPub [crypto.PubKeySize]byte,
	amount uint64,
	feePerWeight, minFeePerWeight, manualFee uint64,
) (types.Tx, FeeQuote, error) {
	if assetID == (types.Hash{}) {
		return types.Tx{}, FeeQuote{}, types.ErrZeroAssetID
	}
	if err := crypto.ValidatePubKey(toPub[:]); err != nil {
		return types.Tx{}, FeeQuote{}, err
	}
	if amount == 0 {
		return types.Tx{}, FeeQuote{}, errors.New("wallet: amount must be > 0")
	}

	defMin := mempool.DefaultConfig().MinRelayFeePerWeight
	if minFeePerWeight == 0 {
		minFeePerWeight = defMin
	}
	if feePerWeight < minFeePerWeight {
		feePerWeight = minFeePerWeight
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	changePub := w.pubOrder[0]
	assetUTXOs := w.sortedAssetUTXOsLocked(assetID)
	var assetInputs []types.TxInput
	var assetPrivs []*secp256k1.PrivateKey
	var assetCollected uint64
	var dummySig [crypto.SignatureSize]byte
	for _, c := range assetUTXOs {
		assetInputs = append(assetInputs, types.TxInput{
			PrevOut:   c.op,
			PubKey:    c.u.PubKey[:],
			Signature: dummySig[:],
		})
		assetPrivs = append(assetPrivs, c.priv)
		sum, ov := bits.Add64(assetCollected, c.u.Value, 0)
		if ov != 0 {
			return types.Tx{}, FeeQuote{}, errors.New("wallet: asset balance overflow")
		}
		assetCollected = sum
		if assetCollected >= amount {
			break
		}
	}
	if assetCollected < amount {
		return types.Tx{}, FeeQuote{}, fmt.Errorf("%w: insufficient token balance: have %d, need %d", ErrInsufficientFunds, assetCollected, amount)
	}

	nativeUTXOs := w.sortedNativeUTXOsLocked()
	if len(nativeUTXOs) == 0 {
		return types.Tx{}, FeeQuote{}, fmt.Errorf("%w: need RSRIA UTXO to pay network fee", ErrInsufficientFunds)
	}

	estFee := manualFee

	var finalInputs []types.TxInput
	var finalPrivs []*secp256k1.PrivateKey
	var finalOutputs []types.TxOutput
	var quote FeeQuote
	converged := false

	maxIter := len(nativeUTXOs) + 4
	if maxIter < 8 {
		maxIter = 8
	}
	for iter := 0; iter < maxIter; iter++ {
		var rsriaInputs []types.TxInput
		var rsriaPrivs []*secp256k1.PrivateKey
		var rsriaCollected uint64
		for _, c := range nativeUTXOs {
			rsriaInputs = append(rsriaInputs, types.TxInput{
				PrevOut:   c.op,
				PubKey:    c.u.PubKey[:],
				Signature: dummySig[:],
			})
			rsriaPrivs = append(rsriaPrivs, c.priv)
			sum, ov := bits.Add64(rsriaCollected, c.u.Value, 0)
			if ov != 0 {
				return types.Tx{}, FeeQuote{}, errors.New("wallet: RSRIA balance overflow")
			}
			rsriaCollected = sum
			if rsriaCollected >= estFee {
				break
			}
		}
		if rsriaCollected < estFee {
			return types.Tx{}, FeeQuote{}, fmt.Errorf("%w: insufficient RSRIA for fee: have %d, need %d", ErrInsufficientFunds, rsriaCollected, estFee)
		}

		inputs := append(append([]types.TxInput(nil), rsriaInputs...), assetInputs...)
		privs := append(append([]*secp256k1.PrivateKey(nil), rsriaPrivs...), assetPrivs...)

		var outputs []types.TxOutput
		if rsriaChange := rsriaCollected - estFee; rsriaChange > 0 {
			outputs = append(outputs, types.TxOutput{Value: rsriaChange, RecipientPubKey: changePub[:]})
		}
		outputs = append(outputs, types.TxOutput{Value: amount, RecipientPubKey: toPub[:], AssetID: assetID})
		if assetChange := assetCollected - amount; assetChange > 0 {
			outputs = append(outputs, types.TxOutput{Value: assetChange, RecipientPubKey: changePub[:], AssetID: assetID})
		}

		tx := types.Tx{
			Version:   types.CurrentSchemaVersion,
			NetworkID: w.networkID,
			Type:      types.TxTypeTransfer,
			Inputs:    inputs,
			Outputs:   outputs,
		}
		txW := weight.TxWeight(&tx)
		minHi, minFee := bits.Mul64(minFeePerWeight, txW)
		recHi, recFee := bits.Mul64(feePerWeight, txW)
		if minHi > 0 || recHi > 0 {
			return types.Tx{}, FeeQuote{}, errors.New("wallet: fee overflow")
		}
		if recFee < minFee {
			recFee = minFee
		}
		quote = FeeQuote{
			Inputs:          len(inputs),
			Outputs:         len(outputs),
			Weight:          txW,
			MinFee:          minFee,
			Fee:             estFee,
			MinFeePerWeight: minFeePerWeight,
			FeePerWeight:    feePerWeight,
		}
		if manualFee > 0 {
			if manualFee < minFee {
				return types.Tx{}, quote, fmt.Errorf("wallet: manual fee %d below minimum %d", manualFee, minFee)
			}
			finalInputs, finalPrivs, finalOutputs = inputs, privs, outputs
			converged = true
			break
		}
		if estFee >= recFee {
			finalInputs, finalPrivs, finalOutputs = inputs, privs, outputs
			converged = true
			break
		}
		estFee = recFee
	}
	if !converged {
		return types.Tx{}, quote, errors.New("wallet: asset transfer fee estimation failed to converge")
	}

	tx := types.Tx{
		Version:   types.CurrentSchemaVersion,
		NetworkID: w.networkID,
		Type:      types.TxTypeTransfer,
		Inputs:    finalInputs,
		Outputs:   finalOutputs,
	}
	for i := range tx.Inputs {
		tx.Inputs[i].Signature = nil
		sh, err := tx.SigHash(i)
		if err != nil {
			return types.Tx{}, FeeQuote{}, err
		}
		sig, err := crypto.Sign(finalPrivs[i], sh)
		if err != nil {
			return types.Tx{}, FeeQuote{}, err
		}
		tx.Inputs[i].Signature = sig[:]
	}
	txid := tx.TxID()
	w.txs[txid] = &TrackedTx{TxID: txid, Status: TxStatusUnconfirmed}
	quote.Weight = weight.TxWeight(&tx)
	return tx, quote, nil
}
