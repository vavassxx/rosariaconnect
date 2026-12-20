// Package uri implements the rosaria:// deep-link and service-to-wallet connection protocol.
//
// Supported formats:
//   - rosaria://connect?name=<Service>&rpc=<URL>&relay=<Multiaddr>&callback=<URL>&scope=read|sign
//   - rosaria://pay?to=<PubKeyHex>&amount=<RSRIA>&asset=<AssetIDHex>&fee=<BaseUnits>&memo=<Text>
//   - rosaria://chat?to=<MessengerPubHex>&relay=<Multiaddr>&text=<Text>
//   - rosaria://sign?challenge=<HexOrText>&callback=<URL>
package uri

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

const Scheme = "rosaria"

const (
	ActionConnect       = "connect"
	ActionPay           = "pay"
	ActionChat          = "chat"
	ActionSign          = "sign"
	ActionAssetCreate   = "asset-create"
	ActionMessengerLink = "messenger-link"
)

var (
	ErrInvalidScheme = errors.New("uri: scheme must be rosaria://")
	ErrUnknownAction = errors.New("uri: unsupported rosaria:// action")
	ErrInvalidParams = errors.New("uri: invalid or missing parameters")
)

// Request represents a parsed and validated rosaria:// deep-link request.
type Request struct {
	Action        string `json:"action"`
	Name          string `json:"name,omitempty"`
	RPC           string `json:"rpc,omitempty"`
	Token         string `json:"token,omitempty"`
	Relay         string `json:"relay,omitempty"`
	Callback      string `json:"callback,omitempty"`
	Scope         string `json:"scope,omitempty"`
	To            string `json:"to,omitempty"`
	Amount        string `json:"amount,omitempty"`
	AssetID       string `json:"asset_id,omitempty"`
	AssetName     string `json:"asset_name,omitempty"`
	AssetSymbol   string `json:"asset_symbol,omitempty"`
	AssetDecimals uint32 `json:"asset_decimals,omitempty"`
	InitialSupply uint64 `json:"initial_supply,omitempty"`
	MaxSupply     uint64 `json:"max_supply,omitempty"`
	AssetNonce    uint64 `json:"asset_nonce,omitempty"`
	Fee           uint64 `json:"fee,omitempty"`
	Memo          string `json:"memo,omitempty"`
	Text          string `json:"text,omitempty"`
	Challenge     string `json:"challenge,omitempty"`
}

// Parse parses and validates a rosaria:// URI string.
func Parse(raw string) (Request, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return Request{}, fmt.Errorf("%w: %v", ErrInvalidParams, err)
	}
	if !strings.EqualFold(u.Scheme, Scheme) {
		return Request{}, ErrInvalidScheme
	}
	action := strings.ToLower(strings.TrimSpace(u.Host))
	if action == "" {
		action = strings.ToLower(strings.Trim(u.Path, "/"))
	}
	q := u.Query()
	req := Request{Action: action}

	switch action {
	case ActionConnect:
		req.Name = strings.TrimSpace(q.Get("name"))
		req.RPC = strings.TrimSpace(q.Get("rpc"))
		req.Token = strings.TrimSpace(q.Get("token"))
		req.Relay = strings.TrimSpace(q.Get("relay"))
		req.Callback = strings.TrimSpace(q.Get("callback"))
		req.Challenge = strings.TrimSpace(q.Get("challenge"))
		req.Scope = strings.ToLower(strings.TrimSpace(q.Get("scope")))
		if req.Scope == "" {
			req.Scope = "read"
		}
		if req.Scope != "read" && req.Scope != "sign" {
			return Request{}, fmt.Errorf("%w: scope must be read or sign", ErrInvalidParams)
		}
		if req.RPC == "" && req.Relay == "" && req.Callback == "" {
			return Request{}, fmt.Errorf("%w: connect requires rpc, relay, or callback", ErrInvalidParams)
		}

	case ActionPay:
		req.Name = strings.TrimSpace(q.Get("name"))
		req.To = strings.TrimSpace(q.Get("to"))
		if _, err := crypto.ParsePubKeyHex(req.To); err != nil {
			return Request{}, fmt.Errorf("%w: invalid recipient pubkey: %v", ErrInvalidParams, err)
		}
		req.Amount = strings.TrimSpace(q.Get("amount"))
		req.AssetID = strings.TrimSpace(q.Get("asset"))
		if req.AssetID == "" {
			req.AssetID = strings.TrimSpace(q.Get("asset_id"))
		}
		if req.AssetID != "" {
			b, err := hex.DecodeString(req.AssetID)
			if err != nil || len(b) != 32 {
				return Request{}, fmt.Errorf("%w: asset must be 32-byte hex", ErrInvalidParams)
			}
		}
		if feeStr := strings.TrimSpace(q.Get("fee")); feeStr != "" {
			f, err := strconv.ParseUint(feeStr, 10, 64)
			if err != nil {
				return Request{}, fmt.Errorf("%w: invalid fee", ErrInvalidParams)
			}
			req.Fee = f
		}
		req.Memo = q.Get("memo")
		req.Callback = strings.TrimSpace(q.Get("callback"))

	case ActionChat:
		req.To = strings.TrimSpace(q.Get("to"))
		if _, err := crypto.ParsePubKeyHex(req.To); err != nil {
			return Request{}, fmt.Errorf("%w: invalid messenger pubkey: %v", ErrInvalidParams, err)
		}
		req.Relay = strings.TrimSpace(q.Get("relay"))
		req.Text = q.Get("text")

	case ActionSign:
		req.Name = strings.TrimSpace(q.Get("name"))
		req.Challenge = strings.TrimSpace(q.Get("challenge"))
		req.Callback = strings.TrimSpace(q.Get("callback"))
		if req.Challenge == "" {
			return Request{}, fmt.Errorf("%w: challenge is required", ErrInvalidParams)
		}

	case ActionAssetCreate:
		req.Name = strings.TrimSpace(q.Get("name"))
		req.AssetName = strings.TrimSpace(q.Get("asset_name"))
		req.AssetSymbol = strings.TrimSpace(q.Get("symbol"))
		if req.AssetName == "" || req.AssetSymbol == "" {
			return Request{}, fmt.Errorf("%w: asset_name and symbol are required", ErrInvalidParams)
		}
		if dStr := strings.TrimSpace(q.Get("decimals")); dStr != "" {
			d, err := strconv.ParseUint(dStr, 10, 32)
			if err != nil || d > 12 {
				return Request{}, fmt.Errorf("%w: invalid decimals (0..12)", ErrInvalidParams)
			}
			req.AssetDecimals = uint32(d)
		}
		if sStr := strings.TrimSpace(q.Get("supply")); sStr != "" {
			s, err := strconv.ParseUint(sStr, 10, 64)
			if err != nil {
				return Request{}, fmt.Errorf("%w: invalid supply", ErrInvalidParams)
			}
			req.InitialSupply = s
		}
		if mStr := strings.TrimSpace(q.Get("max_supply")); mStr != "" {
			m, err := strconv.ParseUint(mStr, 10, 64)
			if err != nil {
				return Request{}, fmt.Errorf("%w: invalid max_supply", ErrInvalidParams)
			}
			req.MaxSupply = m
		}
		if nStr := strings.TrimSpace(q.Get("nonce")); nStr != "" {
			n, err := strconv.ParseUint(nStr, 10, 64)
			if err != nil {
				return Request{}, fmt.Errorf("%w: invalid nonce", ErrInvalidParams)
			}
			req.AssetNonce = n
		}
		if feeStr := strings.TrimSpace(q.Get("fee")); feeStr != "" {
			f, err := strconv.ParseUint(feeStr, 10, 64)
			if err != nil {
				return Request{}, fmt.Errorf("%w: invalid fee", ErrInvalidParams)
			}
			req.Fee = f
		}
		req.Callback = strings.TrimSpace(q.Get("callback"))

	case ActionMessengerLink:
		req.Name = strings.TrimSpace(q.Get("name"))
		req.Callback = strings.TrimSpace(q.Get("callback"))
		cbURL, err := url.Parse(req.Callback)
		if err != nil || !strings.EqualFold(cbURL.Scheme, "rosaria-chat") || !strings.EqualFold(cbURL.Host, "linked") {
			return Request{}, fmt.Errorf("%w: messenger-link callback must use rosaria-chat://linked", ErrInvalidParams)
		}

	default:
		return Request{}, fmt.Errorf("%w: %q", ErrUnknownAction, action)
	}
	return req, nil
}

// Build formats a Request back into a canonical rosaria:// URI.
func (r Request) Build() string {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	switch r.Action {
	case ActionConnect:
		set("name", r.Name)
		set("rpc", r.RPC)
		set("token", r.Token)
		set("relay", r.Relay)
		set("challenge", r.Challenge)
		set("callback", r.Callback)
		set("scope", r.Scope)
	case ActionPay:
		set("name", r.Name)
		set("to", r.To)
		set("amount", r.Amount)
		set("asset", r.AssetID)
		if r.Fee > 0 {
			q.Set("fee", strconv.FormatUint(r.Fee, 10))
		}
		set("memo", r.Memo)
		set("callback", r.Callback)
	case ActionChat:
		set("to", r.To)
		set("relay", r.Relay)
		set("text", r.Text)
	case ActionSign:
		set("name", r.Name)
		set("challenge", r.Challenge)
		set("callback", r.Callback)
	case ActionAssetCreate:
		set("name", r.Name)
		set("asset_name", r.AssetName)
		set("symbol", r.AssetSymbol)
		q.Set("decimals", strconv.FormatUint(uint64(r.AssetDecimals), 10))
		q.Set("supply", strconv.FormatUint(r.InitialSupply, 10))
		if r.MaxSupply > 0 {
			q.Set("max_supply", strconv.FormatUint(r.MaxSupply, 10))
		}
		q.Set("nonce", strconv.FormatUint(r.AssetNonce, 10))
		if r.Fee > 0 {
			q.Set("fee", strconv.FormatUint(r.Fee, 10))
		}
		set("callback", r.Callback)
	case ActionMessengerLink:
		set("name", r.Name)
		set("callback", r.Callback)
	}
	u := url.URL{Scheme: Scheme, Host: r.Action, RawQuery: q.Encode()}
	return u.String()
}
