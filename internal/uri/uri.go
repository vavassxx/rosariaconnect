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
	ActionConnect = "connect"
	ActionPay     = "pay"
	ActionChat    = "chat"
	ActionSign    = "sign"
)

var (
	ErrInvalidScheme = errors.New("uri: scheme must be rosaria://")
	ErrUnknownAction = errors.New("uri: unsupported rosaria:// action")
	ErrInvalidParams = errors.New("uri: invalid or missing parameters")
)

// Request represents a parsed and validated rosaria:// deep-link request.
type Request struct {
	Action    string `json:"action"`
	Name      string `json:"name,omitempty"`
	RPC       string `json:"rpc,omitempty"`
	Token     string `json:"token,omitempty"`
	Relay     string `json:"relay,omitempty"`
	Callback  string `json:"callback,omitempty"`
	Scope     string `json:"scope,omitempty"`
	To        string `json:"to,omitempty"`
	Amount    string `json:"amount,omitempty"`
	AssetID   string `json:"asset_id,omitempty"`
	Fee       uint64 `json:"fee,omitempty"`
	Memo      string `json:"memo,omitempty"`
	Text      string `json:"text,omitempty"`
	Challenge string `json:"challenge,omitempty"`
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
		set("relay", r.Relay)
		set("callback", r.Callback)
		set("scope", r.Scope)
	case ActionPay:
		set("to", r.To)
		set("amount", r.Amount)
		set("asset", r.AssetID)
		if r.Fee > 0 {
			q.Set("fee", strconv.FormatUint(r.Fee, 10))
		}
		set("memo", r.Memo)
	case ActionChat:
		set("to", r.To)
		set("relay", r.Relay)
		set("text", r.Text)
	case ActionSign:
		set("challenge", r.Challenge)
		set("callback", r.Callback)
	}
	u := url.URL{Scheme: Scheme, Host: r.Action, RawQuery: q.Encode()}
	return u.String()
}
