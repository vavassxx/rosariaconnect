package main

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"math/bits"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/ledger"
	"github.com/vavassxx/rosariaconnect/internal/mempool"
	"github.com/vavassxx/rosariaconnect/internal/types"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
	"github.com/vavassxx/rosariaconnect/internal/weight"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

const defaultSwapFeeBps uint64 = 30 // 0.30%

type pendingAssetCreate struct {
	ID        string
	PubKey    string
	AssetID   string
	Name      string
	Symbol    string
	Decimals  uint32
	Done      bool
	TxID      string
	ExpiresAt time.Time
}

type swapPool struct {
	AssetID      string `json:"asset_id"`
	Name         string `json:"name"`
	Symbol       string `json:"symbol"`
	Decimals     uint32 `json:"decimals"`
	ReserveRSRIA uint64 `json:"reserve_rsria"`
	ReserveAsset uint64 `json:"reserve_asset"`
	FeeBps       uint64 `json:"fee_bps"`
	CreatedAt    int64  `json:"created_at"`
}

type swapOrder struct {
	ID           string    `json:"id"`
	Direction    string    `json:"direction"` // "rsria_to_rna" or "rna_to_rsria"
	AssetID      string    `json:"asset_id"`
	Symbol       string    `json:"symbol"`
	UserPub      string    `json:"user_pub"`
	AmountIn     uint64    `json:"amount_in"`
	AmountOut    uint64    `json:"amount_out"`
	FormattedIn  string    `json:"formatted_in"`
	FormattedOut string    `json:"formatted_out"`
	InTxID       string    `json:"in_txid,omitempty"`
	PayoutTxID   string    `json:"payout_txid,omitempty"`
	PayoutNote   string    `json:"payout_note,omitempty"`
	Done         bool      `json:"done"`
	CreatedAt    int64     `json:"created_at"`
	ExpiresAt    time.Time `json:"-"`
}

// calcSwapOut computes exact integer constant-product (x*y=k) swap output with feeBps.
func calcSwapOut(amountIn, reserveIn, reserveOut, feeBps uint64) (uint64, uint64) {
	if amountIn == 0 || reserveIn == 0 || reserveOut == 0 || feeBps >= 10_000 {
		return 0, 0
	}
	inWithFee := new(big.Int).Mul(new(big.Int).SetUint64(amountIn), new(big.Int).SetUint64(10_000-feeBps))
	num := new(big.Int).Mul(inWithFee, new(big.Int).SetUint64(reserveOut))
	den := new(big.Int).Mul(new(big.Int).SetUint64(reserveIn), big.NewInt(10_000))
	den.Add(den, inWithFee)
	if den.Sign() <= 0 {
		return 0, 0
	}
	out := new(big.Int).Div(num, den)
	if !out.IsUint64() {
		return 0, 0
	}
	amountOut := out.Uint64()
	if amountOut >= reserveOut {
		return 0, 0
	}
	// Approximate price impact in bps: amountIn * 10000 / (reserveIn + amountIn).
	impNum := new(big.Int).Mul(new(big.Int).SetUint64(amountIn), big.NewInt(10_000))
	impDen := new(big.Int).Add(new(big.Int).SetUint64(reserveIn), new(big.Int).SetUint64(amountIn))
	imp := new(big.Int).Div(impNum, impDen).Uint64()
	return amountOut, imp
}

func loadHouseKeyFile(path string) (*secp256k1.PrivateKey, string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, "", err
	}
	var kf struct {
		Priv string `json:"priv"`
		Pub  string `json:"pub"`
	}
	if err := json.Unmarshal(raw, &kf); err != nil {
		return nil, "", err
	}
	b, err := hex.DecodeString(strings.TrimSpace(kf.Priv))
	if err != nil || len(b) != 32 {
		return nil, "", errors.New("invalid 32-byte priv key in house-key-file")
	}
	priv := secp256k1.PrivKeyFromBytes(b)
	if priv.Key.IsZero() {
		return nil, "", errors.New("zero private key in house-key-file")
	}
	pub := crypto.PubKeyCompressed(priv)
	return priv, hex.EncodeToString(pub[:]), nil
}

func (s *wallServer) registerRNASwapRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/rna/assets", s.handleRNAListAssets)
	mux.HandleFunc("GET /api/rna/asset", s.handleRNAGetAsset)
	mux.HandleFunc("POST /api/rna/create/start", s.handleRNACreateStart)
	mux.HandleFunc("POST /api/rna/create/callback", s.handleRNACreateCallback)
	mux.HandleFunc("GET /api/rna/create/poll", s.handleRNACreatePoll)

	mux.HandleFunc("GET /api/swap/pools", s.handleSwapPools)
	mux.HandleFunc("POST /api/swap/pool", s.handleSwapUpsertPool)
	mux.HandleFunc("GET /api/swap/quote", s.handleSwapQuote)
	mux.HandleFunc("POST /api/swap/start", s.handleSwapStart)
	mux.HandleFunc("POST /api/swap/callback", s.handleSwapCallback)
	mux.HandleFunc("GET /api/swap/poll", s.handleSwapPoll)
}

func (s *wallServer) handleRNAListAssets(w http.ResponseWriter, r *http.Request) {
	cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	assets, err := s.client.ListAssets(cctx)
	if err != nil {
		assets = []rosaria.AssetInfo{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"assets":            assets,
		"reg_fee_base":      ledger.AssetCreateMinRegFee,
		"reg_fee_rsria":     ledger.AssetCreateMinRegFee / types.Coin,
		"house_pubkey":      s.tipPubKey,
		"house_live_payout": s.housePriv != nil,
	})
}

func (s *wallServer) handleRNAGetAsset(w http.ResponseWriter, r *http.Request) {
	assetID := strings.TrimSpace(r.URL.Query().Get("id"))
	if _, err := wallet.ParseAssetIDHex(assetID); err != nil {
		writeErr(w, http.StatusBadRequest, "asset id must be 64-char hex")
		return
	}
	cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	info, err := s.client.GetAsset(cctx, assetID)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Sprintf("asset not found on node: %v", err))
		return
	}

	pubHex := strings.TrimSpace(r.URL.Query().Get("pub"))
	if pubHex == "" {
		if sess, ok := s.authSession(r); ok {
			pubHex = sess.PubKey
		}
	}
	var bal uint64
	if pubHex != "" {
		if utxos, err := s.client.GetUTXO(cctx, pubHex); err == nil {
			for _, u := range utxos {
				if strings.EqualFold(u.AssetID, info.AssetID) {
					bal += u.Value
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"asset":             info,
		"balance":           bal,
		"formatted_balance": wallet.FormatAssetAmount(bal, info.Decimals),
		"formatted_supply":  wallet.FormatAssetAmount(info.Supply, info.Decimals),
		"formatted_max":     wallet.FormatAssetAmount(info.MaxSupply, info.Decimals),
	})
}

func (s *wallServer) handleRNACreateStart(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "sign in with your wallet first")
		return
	}
	var req struct {
		Name          string `json:"name"`
		Symbol        string `json:"symbol"`
		Decimals      uint32 `json:"decimals"`
		InitialSupply string `json:"initial_supply"`
		MaxSupply     string `json:"max_supply"`
		Nonce         uint64 `json:"nonce"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Symbol = strings.ToUpper(strings.TrimSpace(req.Symbol))
	if req.Name == "" || len(req.Name) > types.MaxAssetNameLen {
		writeErr(w, http.StatusBadRequest, "invalid token name")
		return
	}
	if req.Symbol == "" || len(req.Symbol) > types.MaxAssetSymbolLen {
		writeErr(w, http.StatusBadRequest, "invalid token symbol")
		return
	}
	if req.Decimals > types.MaxAssetDecimals {
		writeErr(w, http.StatusBadRequest, "decimals must be 0..12")
		return
	}
	initUnits, err := wallet.ParseAssetAmount(req.InitialSupply, req.Decimals)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid initial_supply: "+err.Error())
		return
	}
	var maxUnits uint64
	if strings.TrimSpace(req.MaxSupply) != "" && strings.TrimSpace(req.MaxSupply) != "0" {
		maxUnits, err = wallet.ParseAssetAmount(req.MaxSupply, req.Decimals)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "invalid max_supply: "+err.Error())
			return
		}
		if initUnits > maxUnits {
			writeErr(w, http.StatusBadRequest, "initial_supply cannot exceed max_supply")
			return
		}
	}
	if req.Nonce == 0 {
		req.Nonce = uint64(time.Now().Unix())
	}

	pub, err := crypto.ParsePubKeyHex(sess.PubKey)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid session pubkey")
		return
	}
	netID := s.networkID
	if snap := s.queryNode(r.Context()); snap.Online {
		netID = snap.NetworkID
	}
	assetID := types.ComputeAssetID(netID, types.CurrentSchemaVersion, pub[:], req.Nonce)
	aidHex := hex.EncodeToString(assetID[:])

	cid := randomHex(10)
	exp := time.Now().Add(15 * time.Minute)
	s.mu.Lock()
	if len(s.pendingCreates) >= maxChallenges {
		clear(s.pendingCreates)
	}
	s.pendingCreates[cid] = &pendingAssetCreate{
		ID:        cid,
		PubKey:    sess.PubKey,
		AssetID:   aidHex,
		Name:      req.Name,
		Symbol:    req.Symbol,
		Decimals:  req.Decimals,
		ExpiresAt: exp,
	}
	s.mu.Unlock()

	cbURL := requestBaseURL(r) + "/api/rna/create/callback?cid=" + url.QueryEscape(cid)
	q := url.Values{}
	q.Set("name", "Rosaria Home RNA Studio")
	q.Set("asset_name", req.Name)
	q.Set("symbol", req.Symbol)
	q.Set("decimals", strconv.FormatUint(uint64(req.Decimals), 10))
	q.Set("supply", strconv.FormatUint(initUnits, 10))
	if maxUnits > 0 {
		q.Set("max_supply", strconv.FormatUint(maxUnits, 10))
	}
	q.Set("nonce", strconv.FormatUint(req.Nonce, 10))
	q.Set("callback", cbURL)
	createURI := "rosaria://asset-create?" + q.Encode()

	writeJSON(w, http.StatusOK, map[string]any{
		"create_id":     cid,
		"asset_id":      aidHex,
		"nonce":         req.Nonce,
		"initial_units": initUnits,
		"max_units":     maxUnits,
		"reg_fee_rsria": ledger.AssetCreateMinRegFee / types.Coin,
		"create_uri":    createURI,
	})
}

func (s *wallServer) handleRNACreateCallback(w http.ResponseWriter, r *http.Request) {
	cid := strings.TrimSpace(r.URL.Query().Get("cid"))
	if cid == "" {
		writeErr(w, http.StatusBadRequest, "missing cid")
		return
	}
	var req struct {
		TxID    string `json:"txid"`
		AssetID string `json:"asset_id"`
		TxHex   string `json:"tx_hex"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	txid := strings.TrimSpace(req.TxID)
	if req.TxHex != "" {
		cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		if subID, err := s.client.SubmitTransaction(cctx, req.TxHex); err == nil && subID != "" {
			txid = subID
		}
		cancel()
	}
	if len(txid) != 64 {
		writeErr(w, http.StatusBadRequest, "txid must be 64-char hex")
		return
	}

	s.mu.Lock()
	pc, ok := s.pendingCreates[cid]
	if !ok || time.Now().After(pc.ExpiresAt) {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "creation session expired")
		return
	}
	pc.Done = true
	pc.TxID = txid
	if strings.TrimSpace(req.AssetID) != "" {
		pc.AssetID = strings.TrimSpace(req.AssetID)
	}
	aid := pc.AssetID
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "txid": txid, "asset_id": aid})
}

func (s *wallServer) handleRNACreatePoll(w http.ResponseWriter, r *http.Request) {
	cid := strings.TrimSpace(r.URL.Query().Get("cid"))
	s.mu.Lock()
	pc, ok := s.pendingCreates[cid]
	if !ok || time.Now().After(pc.ExpiresAt) {
		delete(s.pendingCreates, cid)
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "session not found")
		return
	}
	resp := map[string]any{
		"done":     pc.Done,
		"txid":     pc.TxID,
		"asset_id": pc.AssetID,
		"symbol":   pc.Symbol,
		"name":     pc.Name,
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, resp)
}

// --- RNA Swap Desk (RSRIA <-> RNA) ---

func (s *wallServer) handleSwapPools(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	pools := make([]swapPool, 0, len(s.swapPools))
	for _, p := range s.swapPools {
		pools = append(pools, *p)
	}
	recent := make([]swapOrder, 0, len(s.recentSwaps))
	recent = append(recent, s.recentSwaps...)
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"pools":             pools,
		"recent_orders":     recent,
		"house_pubkey":      s.tipPubKey,
		"house_live_payout": s.housePriv != nil,
	})
}

func (s *wallServer) isAdminRequest(r *http.Request) bool {
	if s.adminToken == "" {
		return false
	}
	tok := strings.TrimSpace(r.Header.Get("X-Admin-Token"))
	if tok == "" {
		if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
			tok = strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
		}
	}
	return subtle.ConstantTimeCompare([]byte(tok), []byte(s.adminToken)) == 1
}

// verifyPaymentTx confirms that a payment transaction actually pays >= minAmount of expectedAssetHex
// (empty for native RSRIA) to s.tipPubKey, backed either by a valid signed tx_hex accepted by the
// Core API node or by a confirmed UTXO + Merkle proof on the node.
func (s *wallServer) verifyPaymentTx(
	ctx context.Context,
	txid, txHex, expectedAssetHex string,
	minAmount uint64,
	requireConfirmed bool,
) (string, uint64, string, error) {
	txid = strings.ToLower(strings.TrimSpace(txid))
	expectedAssetHex = strings.ToLower(strings.TrimSpace(expectedAssetHex))
	tipPub, err := crypto.ParsePubKeyHex(s.tipPubKey)
	if err != nil {
		return "", 0, "", errors.New("server tip pubkey invalid")
	}
	var wantAsset types.Hash
	if expectedAssetHex != "" {
		aid, err := wallet.ParseAssetIDHex(expectedAssetHex)
		if err != nil {
			return "", 0, "", errors.New("invalid expected asset id")
		}
		wantAsset = aid
	}

	if strings.TrimSpace(txHex) != "" {
		raw, err := hex.DecodeString(strings.TrimSpace(txHex))
		if err != nil {
			return "", 0, "", errors.New("invalid tx_hex encoding")
		}
		var tx types.Tx
		if err := tx.UnmarshalCanonical(raw); err != nil {
			return "", 0, "", fmt.Errorf("invalid canonical transaction: %w", err)
		}
		actualID := tx.TxID()
		actualHex := hex.EncodeToString(actualID[:])
		if txid != "" && txid != actualHex {
			return "", 0, "", errors.New("txid does not match tx_hex")
		}
		txid = actualHex

		var paid uint64
		for _, out := range tx.Outputs {
			if len(out.RecipientPubKey) == crypto.PubKeySize &&
				string(out.RecipientPubKey) == string(tipPub[:]) &&
				out.AssetID == wantAsset {
				if paid+out.Value < paid {
					return "", 0, "", errors.New("output sum overflow")
				}
				paid += out.Value
			}
		}
		if paid < minAmount {
			return "", 0, "", fmt.Errorf("tx pays %d to house, need at least %d", paid, minAmount)
		}
		if !requireConfirmed {
			subID, subErr := s.client.SubmitTransaction(ctx, strings.TrimSpace(txHex))
			if subErr == nil && subID != "" {
				return strings.ToLower(subID), 0, "", nil
			}
			// Wallets broadcast the signed tx to the node before firing the HTTP callback,
			// so mempool.ErrAlreadyInPool proves the node already validated & accepted this exact tx.
			if subErr != nil && strings.Contains(subErr.Error(), mempool.ErrAlreadyInPool.Error()) {
				return actualHex, 0, "", nil
			}
			// Fallback: tx may already be confirmed on chain.
		}
	}

	if len(txid) != 64 {
		return "", 0, "", errors.New("txid must be 64-char hex")
	}
	if _, err := hex.DecodeString(txid); err != nil {
		return "", 0, "", errors.New("invalid txid hex")
	}
	proof, err := s.client.GetTxProof(ctx, txid)
	if err != nil {
		return "", 0, "", fmt.Errorf("tx not confirmed on node: %w", err)
	}
	utxos, err := s.client.GetUTXO(ctx, s.tipPubKey)
	if err != nil {
		return "", 0, "", fmt.Errorf("failed to inspect house UTXOs: %w", err)
	}
	var confirmedPaid uint64
	for _, u := range utxos {
		if strings.EqualFold(u.TxID, txid) && strings.EqualFold(u.AssetID, expectedAssetHex) {
			confirmedPaid += u.Value
		}
	}
	if confirmedPaid < minAmount {
		return "", 0, "", fmt.Errorf("confirmed tx %s pays %d to house, need at least %d", txid[:12], confirmedPaid, minAmount)
	}
	return txid, proof.BlockHeight, proof.BlockHash, nil
}

func (s *wallServer) handleSwapUpsertPool(w http.ResponseWriter, r *http.Request) {
	if !s.isAdminRequest(r) {
		writeErr(w, http.StatusUnauthorized, "admin token required to manage swap pools")
		return
	}
	var req struct {
		AssetID      string `json:"asset_id"`
		ReserveRSRIA string `json:"reserve_rsria"`
		ReserveAsset string `json:"reserve_asset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	aid, err := wallet.ParseAssetIDHex(req.AssetID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "asset_id must be 64-char hex")
		return
	}
	aidHex := hex.EncodeToString(aid[:])

	cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	info, err := s.client.GetAsset(cctx, aidHex)
	cancel()
	if err != nil {
		writeErr(w, http.StatusNotFound, "asset not registered on node yet (wait for block confirmation)")
		return
	}

	resRSRIA, err := wallet.ParseAssetAmount(req.ReserveRSRIA, 12)
	if err != nil || resRSRIA == 0 {
		writeErr(w, http.StatusBadRequest, "reserve_rsria must be > 0")
		return
	}
	resAsset, err := wallet.ParseAssetAmount(req.ReserveAsset, info.Decimals)
	if err != nil || resAsset == 0 {
		writeErr(w, http.StatusBadRequest, "reserve_asset must be > 0")
		return
	}

	s.mu.Lock()
	p := &swapPool{
		AssetID:      aidHex,
		Name:         info.Name,
		Symbol:       info.Symbol,
		Decimals:     info.Decimals,
		ReserveRSRIA: resRSRIA,
		ReserveAsset: resAsset,
		FeeBps:       defaultSwapFeeBps,
		CreatedAt:    time.Now().Unix(),
	}
	s.swapPools[aidHex] = p
	poolResp := *p
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"pool": poolResp})
}

func (s *wallServer) handleSwapQuote(w http.ResponseWriter, r *http.Request) {
	aidHex := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("asset_id")))
	dir := strings.TrimSpace(r.URL.Query().Get("direction"))
	amtStr := strings.TrimSpace(r.URL.Query().Get("amount"))

	s.mu.Lock()
	p, ok := s.swapPools[aidHex]
	var poolCopy swapPool
	if ok {
		poolCopy = *p
	}
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "no swap pool for this asset_id yet — create one below")
		return
	}

	var inUnits, outUnits, impactBps uint64
	var err error
	var fmtIn, fmtOut string
	switch dir {
	case "rsria_to_rna":
		inUnits, err = wallet.ParseAssetAmount(amtStr, 12)
		if err != nil || inUnits == 0 {
			writeErr(w, http.StatusBadRequest, "invalid RSRIA amount")
			return
		}
		outUnits, impactBps = calcSwapOut(inUnits, poolCopy.ReserveRSRIA, poolCopy.ReserveAsset, poolCopy.FeeBps)
		fmtIn = wallet.FormatAssetAmount(inUnits, 12) + " RSRIA"
		fmtOut = wallet.FormatAssetAmount(outUnits, poolCopy.Decimals) + " " + poolCopy.Symbol
	case "rna_to_rsria":
		inUnits, err = wallet.ParseAssetAmount(amtStr, poolCopy.Decimals)
		if err != nil || inUnits == 0 {
			writeErr(w, http.StatusBadRequest, "invalid token amount")
			return
		}
		outUnits, impactBps = calcSwapOut(inUnits, poolCopy.ReserveAsset, poolCopy.ReserveRSRIA, poolCopy.FeeBps)
		fmtIn = wallet.FormatAssetAmount(inUnits, poolCopy.Decimals) + " " + poolCopy.Symbol
		fmtOut = wallet.FormatAssetAmount(outUnits, 12) + " RSRIA"
	default:
		writeErr(w, http.StatusBadRequest, "direction must be rsria_to_rna or rna_to_rsria")
		return
	}
	if outUnits == 0 {
		writeErr(w, http.StatusBadRequest, "amount too small or exceeds pool liquidity")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"asset_id":         poolCopy.AssetID,
		"symbol":           poolCopy.Symbol,
		"direction":        dir,
		"amount_in":        inUnits,
		"amount_out":       outUnits,
		"formatted_in":     fmtIn,
		"formatted_out":    fmtOut,
		"fee_bps":          poolCopy.FeeBps,
		"price_impact_bps": impactBps,
		"reserve_rsria":    poolCopy.ReserveRSRIA,
		"reserve_asset":    poolCopy.ReserveAsset,
	})
}

func (s *wallServer) handleSwapStart(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.authSession(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "sign in with your wallet first")
		return
	}
	var req struct {
		AssetID   string `json:"asset_id"`
		Direction string `json:"direction"`
		Amount    string `json:"amount"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	aidHex := strings.ToLower(strings.TrimSpace(req.AssetID))

	s.mu.Lock()
	p, ok := s.swapPools[aidHex]
	var poolCopy swapPool
	if ok {
		poolCopy = *p
	}
	s.mu.Unlock()
	if !ok {
		writeErr(w, http.StatusNotFound, "swap pool not found")
		return
	}

	var inUnits, outUnits uint64
	var err error
	var fmtIn, fmtOut string
	amtStr := strings.TrimSpace(req.Amount)
	switch req.Direction {
	case "rsria_to_rna":
		inUnits, err = wallet.ParseAssetAmount(amtStr, 12)
		if err != nil || inUnits == 0 {
			writeErr(w, http.StatusBadRequest, "invalid RSRIA amount")
			return
		}
		outUnits, _ = calcSwapOut(inUnits, poolCopy.ReserveRSRIA, poolCopy.ReserveAsset, poolCopy.FeeBps)
		fmtIn = wallet.FormatAssetAmount(inUnits, 12) + " RSRIA"
		fmtOut = wallet.FormatAssetAmount(outUnits, poolCopy.Decimals) + " " + poolCopy.Symbol
	case "rna_to_rsria":
		inUnits, err = wallet.ParseAssetAmount(amtStr, poolCopy.Decimals)
		if err != nil || inUnits == 0 {
			writeErr(w, http.StatusBadRequest, "invalid token amount")
			return
		}
		outUnits, _ = calcSwapOut(inUnits, poolCopy.ReserveAsset, poolCopy.ReserveRSRIA, poolCopy.FeeBps)
		fmtIn = wallet.FormatAssetAmount(inUnits, poolCopy.Decimals) + " " + poolCopy.Symbol
		fmtOut = wallet.FormatAssetAmount(outUnits, 12) + " RSRIA"
	default:
		writeErr(w, http.StatusBadRequest, "invalid direction")
		return
	}
	if outUnits == 0 {
		writeErr(w, http.StatusBadRequest, "insufficient pool output")
		return
	}

	swapID := randomHex(10)
	order := &swapOrder{
		ID:           swapID,
		Direction:    req.Direction,
		AssetID:      aidHex,
		Symbol:       poolCopy.Symbol,
		UserPub:      sess.PubKey,
		AmountIn:     inUnits,
		AmountOut:    outUnits,
		FormattedIn:  fmtIn,
		FormattedOut: fmtOut,
		CreatedAt:    time.Now().Unix(),
		ExpiresAt:    time.Now().Add(15 * time.Minute),
	}
	s.mu.Lock()
	if len(s.pendingSwaps) >= maxChallenges {
		clear(s.pendingSwaps)
	}
	s.pendingSwaps[swapID] = order
	orderResp := *order
	s.mu.Unlock()

	cbURL := requestBaseURL(r) + "/api/swap/callback?sid=" + url.QueryEscape(swapID)
	q := url.Values{}
	q.Set("name", "Rosaria Home Swap")
	q.Set("to", s.tipPubKey)
	q.Set("amount", amtStr)
	if req.Direction == "rna_to_rsria" {
		q.Set("asset", aidHex)
	}
	q.Set("memo", "swap:"+swapID)
	q.Set("callback", cbURL)
	payURI := "rosaria://pay?" + q.Encode()

	writeJSON(w, http.StatusOK, map[string]any{
		"swap_id":       swapID,
		"order":         orderResp,
		"pay_uri":       payURI,
		"formatted_in":  fmtIn,
		"formatted_out": fmtOut,
	})
}

func (s *wallServer) handleSwapCallback(w http.ResponseWriter, r *http.Request) {
	swapID := strings.TrimSpace(r.URL.Query().Get("sid"))
	if swapID == "" {
		writeErr(w, http.StatusBadRequest, "missing sid")
		return
	}
	var req struct {
		TxID  string `json:"txid"`
		TxHex string `json:"tx_hex"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid json")
		return
	}
	txid := strings.TrimSpace(req.TxID)

	s.mu.Lock()
	order, ok := s.pendingSwaps[swapID]
	if !ok || time.Now().After(order.ExpiresAt) {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "swap session expired")
		return
	}
	if order.Done {
		resp := *order
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": resp})
		return
	}
	expectedAsset := ""
	if order.Direction == "rna_to_rsria" {
		expectedAsset = order.AssetID
	}
	minIn := order.AmountIn
	s.mu.Unlock()

	cctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	verifiedTxID, _, _, err := s.verifyPaymentTx(cctx, txid, req.TxHex, expectedAsset, minIn, false)
	cancel()
	if err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unverified swap payment: %v", err))
		return
	}
	txid = verifiedTxID

	s.mu.Lock()
	order, ok = s.pendingSwaps[swapID]
	if !ok || time.Now().After(order.ExpiresAt) {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "swap session expired")
		return
	}
	if order.Done {
		resp := *order
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": resp})
		return
	}
	if s.creditedTxIDs[txid] {
		s.mu.Unlock()
		writeErr(w, http.StatusConflict, "txid already settled")
		return
	}
	pool, poolOK := s.swapPools[order.AssetID]
	if !poolOK {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "swap pool missing")
		return
	}

	// Recompute exact output against current reserves with overflow protection.
	var actualOut uint64
	if order.Direction == "rsria_to_rna" {
		actualOut, _ = calcSwapOut(order.AmountIn, pool.ReserveRSRIA, pool.ReserveAsset, pool.FeeBps)
		if actualOut == 0 || actualOut >= pool.ReserveAsset {
			s.mu.Unlock()
			writeErr(w, http.StatusConflict, "pool liquidity exhausted")
			return
		}
		newRSRIA, ov := bits.Add64(pool.ReserveRSRIA, order.AmountIn, 0)
		if ov != 0 {
			s.mu.Unlock()
			writeErr(w, http.StatusConflict, "pool reserve overflow")
			return
		}
		pool.ReserveRSRIA = newRSRIA
		pool.ReserveAsset -= actualOut
		order.FormattedOut = wallet.FormatAssetAmount(actualOut, pool.Decimals) + " " + pool.Symbol
	} else {
		actualOut, _ = calcSwapOut(order.AmountIn, pool.ReserveAsset, pool.ReserveRSRIA, pool.FeeBps)
		if actualOut == 0 || actualOut >= pool.ReserveRSRIA {
			s.mu.Unlock()
			writeErr(w, http.StatusConflict, "pool liquidity exhausted")
			return
		}
		newAsset, ov := bits.Add64(pool.ReserveAsset, order.AmountIn, 0)
		if ov != 0 {
			s.mu.Unlock()
			writeErr(w, http.StatusConflict, "pool reserve overflow")
			return
		}
		pool.ReserveAsset = newAsset
		pool.ReserveRSRIA -= actualOut
		order.FormattedOut = wallet.FormatAssetAmount(actualOut, 12) + " RSRIA"
	}
	order.AmountOut = actualOut
	order.InTxID = txid
	order.Done = true
	s.creditedTxIDs[txid] = true
	dir := order.Direction
	assetID := order.AssetID
	userPub := order.UserPub
	amtIn := order.AmountIn
	hasHouse := s.housePriv != nil
	s.mu.Unlock()

	// Serialize live house payouts so concurrent swaps never double-spend the same house UTXOs.
	s.payoutMu.Lock()
	payoutTxID, payoutNote := s.executeHousePayout(r.Context(), dir, assetID, userPub, actualOut)
	s.payoutMu.Unlock()

	s.mu.Lock()
	if hasHouse && payoutTxID == "" {
		// Roll back strictly by inverse delta so concurrent settled swaps are preserved.
		if dir == "rsria_to_rna" {
			if pool.ReserveRSRIA >= amtIn {
				pool.ReserveRSRIA -= amtIn
			}
			pool.ReserveAsset += actualOut
		} else {
			if pool.ReserveAsset >= amtIn {
				pool.ReserveAsset -= amtIn
			}
			pool.ReserveRSRIA += actualOut
		}
		order.Done = false
		order.InTxID = ""
		delete(s.creditedTxIDs, txid)
		s.mu.Unlock()
		writeErr(w, http.StatusBadGateway, "live house payout failed: "+payoutNote)
		return
	}
	order.PayoutTxID = payoutTxID
	order.PayoutNote = payoutNote
	s.recentSwaps = append([]swapOrder{*order}, s.recentSwaps...)
	if len(s.recentSwaps) > 40 {
		s.recentSwaps = s.recentSwaps[:40]
	}
	finalOrder := *order
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "order": finalOrder})
}

func (s *wallServer) handleSwapPoll(w http.ResponseWriter, r *http.Request) {
	swapID := strings.TrimSpace(r.URL.Query().Get("sid"))
	s.mu.Lock()
	order, ok := s.pendingSwaps[swapID]
	if !ok || time.Now().After(order.ExpiresAt) {
		delete(s.pendingSwaps, swapID)
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "swap not found")
		return
	}
	cp := *order
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"done": cp.Done, "order": cp})
}

// executeHousePayout signs and submits the counter-leg L1 transaction from the swap desk's
// hot key (--house-key-file) when available and funded on the connected devnet node.
func (s *wallServer) executeHousePayout(ctx context.Context, direction, assetIDHex, recipientPubHex string, amountOut uint64) (string, string) {
	if s.housePriv == nil {
		return "", "order settled in swap ledger (start demo_wall with --house-key-file for live L1 counter-payout)"
	}
	toPub, err := crypto.ParsePubKeyHex(recipientPubHex)
	if err != nil {
		return "", "invalid recipient pubkey"
	}
	housePub := crypto.PubKeyCompressed(s.housePriv)
	housePubHex := hex.EncodeToString(housePub[:])

	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	utxos, err := s.client.GetUTXO(cctx, housePubHex)
	if err != nil {
		return "", "house payout skipped: node unreachable"
	}
	rate, minRate := wallet.FetchFeeRate(cctx, s.rpcURL, s.rpcToken)
	if minRate == 0 {
		minRate = mempool.DefaultConfig().MinRelayFeePerWeight
	}
	if rate < minRate {
		rate = minRate
	}
	netID := s.networkID
	if info, err := s.client.GetNetworkInfo(cctx); err == nil {
		netID = info.NetworkID
	}

	var tx types.Tx
	if direction == "rna_to_rsria" {
		tx, err = buildKeyTransfer(s.housePriv, housePub, netID, types.Hash{}, toPub, amountOut, utxos, rate)
	} else {
		var aid types.Hash
		aid, err = wallet.ParseAssetIDHex(assetIDHex)
		if err == nil {
			tx, err = buildKeyTransfer(s.housePriv, housePub, netID, aid, toPub, amountOut, utxos, rate)
		}
	}
	if err != nil {
		return "", "house L1 payout deferred: " + err.Error()
	}
	txHex := hex.EncodeToString(tx.MarshalCanonical())
	txid, err := s.client.SubmitTransaction(cctx, txHex)
	if err != nil {
		return "", "house L1 submit failed: " + err.Error()
	}
	return txid, "live L1 counter-transfer broadcasted"
}

func buildKeyTransfer(
	priv *secp256k1.PrivateKey,
	senderPub [crypto.PubKeySize]byte,
	netID uint32,
	assetID types.Hash,
	toPub [crypto.PubKeySize]byte,
	amount uint64,
	utxos []rosaria.UTXO,
	feeRate uint64,
) (types.Tx, error) {
	var dummySig [crypto.SignatureSize]byte
	var assetInputs []types.TxInput
	var assetCollected uint64
	var nativeList []rosaria.UTXO

	for _, u := range utxos {
		if u.AssetID == "" {
			nativeList = append(nativeList, u)
			continue
		}
		if assetID != (types.Hash{}) && strings.EqualFold(u.AssetID, hex.EncodeToString(assetID[:])) && assetCollected < amount {
			rawID, err := hex.DecodeString(u.TxID)
			if err != nil || len(rawID) != 32 {
				continue
			}
			var h types.Hash
			copy(h[:], rawID)
			assetInputs = append(assetInputs, types.TxInput{
				PrevOut:   types.OutPoint{TxID: h, Vout: u.Vout},
				PubKey:    senderPub[:],
				Signature: dummySig[:],
			})
			assetCollected += u.Value
		}
	}
	if assetID != (types.Hash{}) && assetCollected < amount {
		return types.Tx{}, fmt.Errorf("house key lacks RNA liquidity (have %d, need %d)", assetCollected, amount)
	}

	var estFee uint64
	var finalTx types.Tx
	converged := false
	maxIter := len(nativeList) + 4
	if maxIter < 8 {
		maxIter = 8
	}
	for iter := 0; iter < maxIter; iter++ {
		needRSRIA := estFee
		if assetID == (types.Hash{}) {
			sum, carry := bits.Add64(amount, estFee, 0)
			if carry != 0 {
				return types.Tx{}, errors.New("overflow")
			}
			needRSRIA = sum
		}
		var nativeInputs []types.TxInput
		var nativeCollected uint64
		for _, u := range nativeList {
			rawID, err := hex.DecodeString(u.TxID)
			if err != nil || len(rawID) != 32 {
				continue
			}
			var h types.Hash
			copy(h[:], rawID)
			nativeInputs = append(nativeInputs, types.TxInput{
				PrevOut:   types.OutPoint{TxID: h, Vout: u.Vout},
				PubKey:    senderPub[:],
				Signature: dummySig[:],
			})
			sum, ov := bits.Add64(nativeCollected, u.Value, 0)
			if ov != 0 {
				return types.Tx{}, errors.New("house RSRIA balance overflow")
			}
			nativeCollected = sum
			if nativeCollected >= needRSRIA {
				break
			}
		}
		if nativeCollected < needRSRIA {
			return types.Tx{}, fmt.Errorf("house key lacks RSRIA (have %d, need %d)", nativeCollected, needRSRIA)
		}
		inputs := append(nativeInputs, assetInputs...)
		var outputs []types.TxOutput
		if assetID == (types.Hash{}) {
			outputs = append(outputs, types.TxOutput{Value: amount, RecipientPubKey: toPub[:]})
			if change := nativeCollected - needRSRIA; change > 0 {
				outputs = append(outputs, types.TxOutput{Value: change, RecipientPubKey: senderPub[:]})
			}
		} else {
			if change := nativeCollected - estFee; change > 0 {
				outputs = append(outputs, types.TxOutput{Value: change, RecipientPubKey: senderPub[:]})
			}
			outputs = append(outputs, types.TxOutput{Value: amount, RecipientPubKey: toPub[:], AssetID: assetID})
			if aChange := assetCollected - amount; aChange > 0 {
				outputs = append(outputs, types.TxOutput{Value: aChange, RecipientPubKey: senderPub[:], AssetID: assetID})
			}
		}
		cand := types.Tx{
			Version:   types.CurrentSchemaVersion,
			NetworkID: netID,
			Type:      types.TxTypeTransfer,
			Inputs:    inputs,
			Outputs:   outputs,
		}
		hi, reqFee := bits.Mul64(weight.TxWeight(&cand), feeRate)
		if hi > 0 {
			return types.Tx{}, errors.New("house payout fee overflow")
		}
		if estFee >= reqFee {
			finalTx = cand
			converged = true
			break
		}
		estFee = reqFee
	}
	if !converged {
		return types.Tx{}, errors.New("house payout fee estimation failed to converge")
	}
	for i := range finalTx.Inputs {
		finalTx.Inputs[i].Signature = nil
		sh, err := finalTx.SigHash(i)
		if err != nil {
			return types.Tx{}, err
		}
		sig, err := crypto.Sign(priv, sh)
		if err != nil {
			return types.Tx{}, err
		}
		finalTx.Inputs[i].Signature = sig[:]
	}
	return finalTx, nil
}
