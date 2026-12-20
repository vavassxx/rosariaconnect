// Package light implements a RosariaConnect SPV Light Client that synchronizes
// only block headers, verifies PoW and periodic DAA rules, and verifies transaction
// inclusion via Merkle proofs without downloading full block bodies.
package light

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/vavassxx/rosariaconnect/internal/daa"
	"github.com/vavassxx/rosariaconnect/internal/pow"
	"github.com/vavassxx/rosariaconnect/internal/types"
	rosaria "github.com/vavassxx/rosariaconnect/sdk/go"
)

var (
	ErrInvalidHeader   = errors.New("light: invalid block header")
	ErrUnknownHeight   = errors.New("light: block header height not synced")
	ErrInvalidTxProof  = errors.New("light: invalid Merkle inclusion proof")
	ErrNetworkMismatch = errors.New("light: network_id mismatch")
)

// Client maintains a header-only verified chain and verifies Merkle inclusion proofs.
type Client struct {
	mu        sync.RWMutex
	networkID uint32
	powFn     pow.HashFunc
	daaParams *daa.Params
	headers   []types.BlockHeader
	cumWork   *big.Int
}

// New initializes a Light Client anchored at genesisHeader.
func New(genesisHeader types.BlockHeader, networkID uint32, powFn pow.HashFunc, daaParams *daa.Params) (*Client, error) {
	if genesisHeader.Height != 0 || genesisHeader.NetworkID != networkID {
		return nil, ErrInvalidHeader
	}
	if powFn == nil {
		powFn = pow.HashSHA256d
	}
	if err := pow.CheckWith(&genesisHeader, powFn); err != nil {
		return nil, err
	}
	w, err := pow.BlockWork(genesisHeader.Bits)
	if err != nil {
		return nil, err
	}
	return &Client{
		networkID: networkID,
		powFn:     powFn,
		daaParams: daaParams,
		headers:   []types.BlockHeader{genesisHeader},
		cumWork:   w,
	}, nil
}

// Tip returns the latest verified header height and hash.
func (c *Client) Tip() (uint64, types.Hash) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	last := c.headers[len(c.headers)-1]
	return last.Height, last.Hash()
}

// CumulativeWork returns a copy of the total verified PoW work.
func (c *Client) CumulativeWork() *big.Int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return new(big.Int).Set(c.cumWork)
}

// ApplyHeader validates and appends a single block header extending the tip.
func (c *Client) ApplyHeader(h types.BlockHeader) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if h.NetworkID != c.networkID {
		return fmt.Errorf("%w: got %d, want %d", ErrNetworkMismatch, h.NetworkID, c.networkID)
	}
	if h.Version != types.CurrentSchemaVersion {
		return fmt.Errorf("%w: version %d", ErrInvalidHeader, h.Version)
	}
	prev := c.headers[len(c.headers)-1]
	if h.Height != prev.Height+1 || h.PreviousHash != prev.Hash() {
		return fmt.Errorf("%w: does not extend height %d", ErrInvalidHeader, prev.Height)
	}
	if err := pow.CheckWith(&h, c.powFn); err != nil {
		return err
	}
	if c.daaParams != nil {
		p := *c.daaParams
		if h.Timestamp < prev.Timestamp {
			return fmt.Errorf("%w: timestamp %d < %d", ErrInvalidHeader, h.Timestamp, prev.Timestamp)
		}
		if h.Timestamp > uint64(time.Now().Unix())+2*3600 {
			return fmt.Errorf("%w: timestamp %d too far in the future", ErrInvalidHeader, h.Timestamp)
		}
		wantBits := prev.Bits
		if daa.IsAdjustmentHeight(h.Height, p.Window) {
			if uint64(len(c.headers)) < p.Window {
				return fmt.Errorf("%w: insufficient headers for DAA window", ErrInvalidHeader)
			}
			ts := make([]uint64, p.Window)
			start := len(c.headers) - int(p.Window)
			for i := 0; i < int(p.Window); i++ {
				ts[i] = c.headers[start+i].Timestamp
			}
			var err error
			wantBits, err = daa.AdjustTrimmedWindow(ts, prev.Bits, p)
			if err != nil {
				return err
			}
		}
		if h.Bits != wantBits {
			return fmt.Errorf("%w: bits 0x%08x != expected 0x%08x", ErrInvalidHeader, h.Bits, wantBits)
		}
	}

	w, err := pow.BlockWork(h.Bits)
	if err != nil {
		return err
	}
	c.headers = append(c.headers, h)
	c.cumWork = new(big.Int).Add(c.cumWork, w)
	return nil
}

// SyncFromRPC downloads and verifies headers from a Core API node without downloading block bodies,
// automatically recovering via common-ancestor verification if the upstream node reorganized.
func (c *Client) SyncFromRPC(ctx context.Context, rpc *rosaria.Client) error {
	info, err := rpc.GetNetworkInfo(ctx)
	if err != nil {
		return err
	}
	if info.NetworkID != c.networkID {
		return fmt.Errorf("%w: remote network %d != %d", ErrNetworkMismatch, info.NetworkID, c.networkID)
	}

	tipH, tipHash := c.Tip()
	if tipH == info.TipHeight && strings.EqualFold(hex.EncodeToString(tipHash[:]), info.TipHash) {
		return nil
	}
	if tipH >= info.TipHeight {
		return c.reorgFromRPC(ctx, rpc, info.TipHeight)
	}

	for {
		curH, _ := c.Tip()
		if curH >= info.TipHeight {
			break
		}
		hexHeaders, err := rpc.GetHeaders(ctx, curH+1, 64)
		if err != nil {
			return err
		}
		if len(hexHeaders) == 0 {
			break
		}
		for _, hh := range hexHeaders {
			raw, err := hex.DecodeString(hh)
			if err != nil {
				return err
			}
			var hdr types.BlockHeader
			if err := hdr.UnmarshalCanonical(raw); err != nil {
				return err
			}
			if err := c.ApplyHeader(hdr); err != nil {
				if errors.Is(err, ErrInvalidHeader) {
					return c.reorgFromRPC(ctx, rpc, info.TipHeight)
				}
				return err
			}
		}
	}
	return nil
}

func (c *Client) reorgFromRPC(ctx context.Context, rpc *rosaria.Client, remoteTip uint64) error {
	c.mu.RLock()
	localHeaders := make([]types.BlockHeader, len(c.headers))
	copy(localHeaders, c.headers)
	localWork := new(big.Int).Set(c.cumWork)
	c.mu.RUnlock()

	probe := uint64(len(localHeaders) - 1)
	if remoteTip < probe {
		probe = remoteTip
	}
	lca := uint64(0)
	for probe > 0 {
		hh, err := rpc.GetHeaders(ctx, probe, 1)
		if err != nil {
			return err
		}
		if len(hh) == 1 {
			raw, err := hex.DecodeString(hh[0])
			if err != nil {
				return err
			}
			var hdr types.BlockHeader
			if err := hdr.UnmarshalCanonical(raw); err != nil {
				return err
			}
			if hdr.Hash() == localHeaders[probe].Hash() {
				lca = probe
				break
			}
		}
		probe--
	}

	// Build staged client starting at the common ancestor and verify the replacement suffix.
	stagedWork := new(big.Int)
	for i := uint64(0); i <= lca; i++ {
		w, err := pow.BlockWork(localHeaders[i].Bits)
		if err != nil {
			return err
		}
		stagedWork.Add(stagedWork, w)
	}
	staged := &Client{
		networkID: c.networkID,
		powFn:     c.powFn,
		daaParams: c.daaParams,
		headers:   append([]types.BlockHeader(nil), localHeaders[:lca+1]...),
		cumWork:   stagedWork,
	}
	cur := lca
	for cur < remoteTip {
		hexHeaders, err := rpc.GetHeaders(ctx, cur+1, 64)
		if err != nil {
			return err
		}
		if len(hexHeaders) == 0 {
			break
		}
		for _, hh := range hexHeaders {
			raw, err := hex.DecodeString(hh)
			if err != nil {
				return err
			}
			var hdr types.BlockHeader
			if err := hdr.UnmarshalCanonical(raw); err != nil {
				return err
			}
			if err := staged.ApplyHeader(hdr); err != nil {
				return err
			}
			cur = hdr.Height
		}
	}

	if staged.cumWork.Cmp(localWork) > 0 {
		c.mu.Lock()
		c.headers = staged.headers
		c.cumWork = staged.cumWork
		c.mu.Unlock()
	}
	return nil
}

// VerifyTxProof verifies a Merkle inclusion proof against the locally verified header
// at resp.BlockHeight, returning the number of confirmations.
func (c *Client) VerifyTxProof(resp rosaria.TxProofResponse) (uint64, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if resp.BlockHeight >= uint64(len(c.headers)) {
		return 0, ErrUnknownHeight
	}
	hdr := c.headers[resp.BlockHeight]

	rawTxID, err := hex.DecodeString(resp.TxID)
	if err != nil || len(rawTxID) != 32 {
		return 0, ErrInvalidTxProof
	}
	var txid types.Hash
	copy(txid[:], rawTxID)

	sibs := make([]types.Hash, len(resp.Siblings))
	for i, s := range resp.Siblings {
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != 32 {
			return 0, ErrInvalidTxProof
		}
		copy(sibs[i][:], b)
	}

	proof := types.MerkleProof{
		TxID:       txid,
		Siblings:   sibs,
		SiblingOnL: resp.SiblingOnLeft,
	}
	if !types.VerifyMerkleProof(c.networkID, hdr.Version, hdr.MerkleRoot, proof) {
		return 0, ErrInvalidTxProof
	}
	tipH := c.headers[len(c.headers)-1].Height
	return tipH - resp.BlockHeight + 1, nil
}
