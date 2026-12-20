// Package rosaria provides the official Go SDK for the RosariaConnect Core API (v1).
// It supports TCP HTTP and Unix domain sockets without touching wallet private keys.
package rosaria

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// Client communicates with a RosariaConnect Core API endpoint.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// NetworkInfo represents the response from GetNetworkInfo.
type NetworkInfo struct {
	APIVersion    string   `json:"api_version"`
	SchemaVersion uint32   `json:"schema_version"`
	NetworkID     uint32   `json:"network_id"`
	TipHeight     uint64   `json:"tip_height"`
	TipHash       string   `json:"tip_hash"`
	StateHash     string   `json:"state_hash"`
	UTXOCount     int      `json:"utxo_count"`
	PeersCount    int      `json:"peers_count"`
	P2PAddrs      []string `json:"p2p_addrs,omitempty"`
}

// UTXO represents an unspent output returned by GetUTXO.
type UTXO struct {
	TxID       string `json:"txid"`
	Vout       uint32 `json:"vout"`
	Value      uint64 `json:"value"`
	Height     uint64 `json:"height"`
	IsCoinbase bool   `json:"is_coinbase"`
	AssetID    string `json:"asset_id,omitempty"`
}

// AssetInfo represents an on-chain Rosaria Native Asset (RNA) record.
type AssetInfo struct {
	AssetID       string `json:"asset_id"`
	CreatorPubKey string `json:"creator_pub"`
	IssuerPubKey  string `json:"issuer_pub"`
	Name          string `json:"name"`
	Symbol        string `json:"symbol"`
	Decimals      uint32 `json:"decimals"`
	Supply        uint64 `json:"supply"`
	MaxSupply     uint64 `json:"max_supply"`
	AuthActive    bool   `json:"auth_active"`
	MetadataHash  string `json:"metadata_hash,omitempty"`
	CreatedHeight uint64 `json:"created_height"`
}

// NewClient creates a Client for either an http(s):// URL or a unix:///path/to.sock address.
func NewClient(endpoint, authToken string) *Client {
	hc := &http.Client{Timeout: 15 * time.Second}
	baseURL := strings.TrimRight(endpoint, "/")
	if strings.HasPrefix(endpoint, "unix://") {
		sockPath := strings.TrimPrefix(endpoint, "unix://")
		hc.Transport = &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sockPath)
			},
		}
		baseURL = "http://unix"
	}
	return &Client{
		baseURL: baseURL,
		token:   authToken,
		http:    hc,
	}
}

func (c *Client) call(ctx context.Context, method string, params any, out any) error {
	payload := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  method,
	}
	if params != nil {
		payload["params"] = params
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/v1/rpc", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("rosaria sdk: http status %d", resp.StatusCode)
	}
	var rpcResp struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return err
	}
	if rpcResp.Error != nil {
		return fmt.Errorf("rosaria rpc (%d): %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	if out != nil && len(rpcResp.Result) > 0 {
		return json.Unmarshal(rpcResp.Result, out)
	}
	return nil
}

func (c *Client) GetNetworkInfo(ctx context.Context) (NetworkInfo, error) {
	var out NetworkInfo
	err := c.call(ctx, "GetNetworkInfo", nil, &out)
	return out, err
}

// FeeEstimate represents the response from EstimateFee including per-weight rates.
type FeeEstimate struct {
	Fee             uint64 `json:"fee"`
	MinFeePerWeight uint64 `json:"min_fee_per_weight"`
	FeePerWeight    uint64 `json:"fee_per_weight"`
}

func (c *Client) EstimateFeeInfo(ctx context.Context, targetWeight uint64) (FeeEstimate, error) {
	var out FeeEstimate
	err := c.call(ctx, "EstimateFee", map[string]any{"target_weight": targetWeight}, &out)
	return out, err
}

func (c *Client) EstimateFee(ctx context.Context, targetWeight uint64) (uint64, error) {
	info, err := c.EstimateFeeInfo(ctx, targetWeight)
	return info.Fee, err
}

func (c *Client) GetUTXO(ctx context.Context, pubkeyHex string) ([]UTXO, error) {
	var out struct {
		UTXOs []UTXO `json:"utxos"`
	}
	err := c.call(ctx, "GetUTXO", map[string]any{"pubkey": pubkeyHex}, &out)
	return out.UTXOs, err
}

func (c *Client) GetAsset(ctx context.Context, assetIDHex string) (AssetInfo, error) {
	var out AssetInfo
	err := c.call(ctx, "GetAsset", map[string]any{"asset_id": assetIDHex}, &out)
	return out, err
}

func (c *Client) ListAssets(ctx context.Context) ([]AssetInfo, error) {
	var out struct {
		Assets []AssetInfo `json:"assets"`
	}
	err := c.call(ctx, "ListAssets", nil, &out)
	return out.Assets, err
}

func (c *Client) SubmitTransaction(ctx context.Context, txHex string) (string, error) {
	var out struct {
		TxID string `json:"txid"`
	}
	err := c.call(ctx, "SubmitTransaction", map[string]any{"tx_hex": txHex}, &out)
	return out.TxID, err
}

// TxProofResponse represents a Merkle inclusion proof returned by GetTxProof.
type TxProofResponse struct {
	BlockHeight   uint64   `json:"block_height"`
	BlockHash     string   `json:"block_hash"`
	HeaderHex     string   `json:"header_hex"`
	TxID          string   `json:"txid"`
	Siblings      []string `json:"siblings"`
	SiblingOnLeft []bool   `json:"sibling_on_left"`
}

func (c *Client) GetHeaders(ctx context.Context, fromHeight uint64, limit uint32) ([]string, error) {
	var out struct {
		Headers []string `json:"headers"`
	}
	err := c.call(ctx, "GetHeaders", map[string]any{"from_height": fromHeight, "limit": limit}, &out)
	return out.Headers, err
}

func (c *Client) GetTxProof(ctx context.Context, txidHex string) (TxProofResponse, error) {
	var out TxProofResponse
	err := c.call(ctx, "GetTxProof", map[string]any{"txid": txidHex}, &out)
	return out, err
}
