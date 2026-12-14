package types

import (
	"encoding/binary"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/vavassxx/rosariaconnect/internal/codec"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	MaxAssetNameLen   = 64
	MaxAssetSymbolLen = 16
	MaxAssetDecimals  = 12
)

var (
	ErrInvalidAssetPayload = errors.New("types: invalid RNA asset payload")
	ErrZeroAssetID         = errors.New("types: asset_id must be non-zero")
)

// ComputeAssetID derives the deterministic domain-separated AssetID from networkID, schema version,
// creator compressed pubkey, and creation nonce.
func ComputeAssetID(networkID, version uint32, creatorPub []byte, nonce uint64) Hash {
	var nbuf [8]byte
	binary.LittleEndian.PutUint64(nbuf[:], nonce)
	return crypto.TaggedHash(
		crypto.DomainTag(networkID, version, "rna-asset-id"),
		creatorPub,
		nbuf[:],
	)
}

// AssetCreatePayload defines the canonical payload for TxTypeAssetCreate.
type AssetCreatePayload struct {
	Nonce         uint64
	Name          string
	Symbol        string
	Decimals      uint32
	InitialSupply uint64
	MaxSupply     uint64 // 0 means unlimited supply while Issuer authority is active
	CreatorPubKey []byte
	MetadataHash  []byte // optional 32-byte digest of off-chain metadata
}

// Validate checks structural and size bounds for AssetCreatePayload.
func (p *AssetCreatePayload) Validate() error {
	if p.Name == "" || len(p.Name) > MaxAssetNameLen || !utf8.ValidString(p.Name) {
		return fmt.Errorf("%w: invalid name", ErrInvalidAssetPayload)
	}
	if p.Symbol == "" || len(p.Symbol) > MaxAssetSymbolLen || !utf8.ValidString(p.Symbol) {
		return fmt.Errorf("%w: invalid symbol", ErrInvalidAssetPayload)
	}
	if p.Decimals > MaxAssetDecimals {
		return fmt.Errorf("%w: decimals > %d", ErrInvalidAssetPayload, MaxAssetDecimals)
	}
	if p.MaxSupply > 0 && p.InitialSupply > p.MaxSupply {
		return fmt.Errorf("%w: initial_supply exceeds max_supply", ErrInvalidAssetPayload)
	}
	if err := crypto.ValidatePubKey(p.CreatorPubKey); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidAssetPayload, err)
	}
	if len(p.MetadataHash) != 0 && len(p.MetadataHash) != 32 {
		return fmt.Errorf("%w: metadata_hash must be 0 or 32 bytes", ErrInvalidAssetPayload)
	}
	return nil
}

// MarshalCanonical encodes AssetCreatePayload according to the Canonical Protobuf Wire Profile.
func (p AssetCreatePayload) MarshalCanonical() []byte {
	var b []byte
	b = codec.AppendUint64(b, 1, p.Nonce)
	b = codec.AppendBytes(b, 2, []byte(p.Name))
	b = codec.AppendBytes(b, 3, []byte(p.Symbol))
	b = codec.AppendUint32(b, 4, p.Decimals)
	b = codec.AppendUint64(b, 5, p.InitialSupply)
	b = codec.AppendUint64(b, 6, p.MaxSupply)
	b = codec.AppendBytes(b, 7, p.CreatorPubKey)
	b = codec.AppendBytes(b, 8, p.MetadataHash)
	return b
}

// UnmarshalCanonical decodes AssetCreatePayload and verifies canonicality and bounds.
func (p *AssetCreatePayload) UnmarshalCanonical(raw []byte) error {
	*p = AssetCreatePayload{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			p.Nonce = val
		case 2:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			p.Name = string(data)
		case 3:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			p.Symbol = string(data)
		case 4:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			p.Decimals = uint32(val)
		case 5:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			p.InitialSupply = val
		case 6:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			p.MaxSupply = val
		case 7:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			p.CreatorPubKey = append([]byte(nil), data...)
		case 8:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			p.MetadataHash = append([]byte(nil), data...)
		default:
			return fmt.Errorf("%w: unknown AssetCreatePayload field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := codec.VerifyCanonical(raw, func() ([]byte, error) { return p.MarshalCanonical(), nil }); err != nil {
		return err
	}
	return p.Validate()
}

// AssetMintPayload defines the canonical payload for TxTypeAssetMint.
type AssetMintPayload struct {
	AssetID Hash
	Amount  uint64
}

// Validate checks AssetMintPayload fields.
func (p *AssetMintPayload) Validate() error {
	if p.AssetID == (Hash{}) {
		return ErrZeroAssetID
	}
	if p.Amount == 0 {
		return fmt.Errorf("%w: mint amount must be positive", ErrInvalidAssetPayload)
	}
	return nil
}

// MarshalCanonical encodes AssetMintPayload.
func (p AssetMintPayload) MarshalCanonical() []byte {
	var b []byte
	if p.AssetID != (Hash{}) {
		b = codec.AppendBytes(b, 1, p.AssetID[:])
	}
	b = codec.AppendUint64(b, 2, p.Amount)
	return b
}

// UnmarshalCanonical decodes AssetMintPayload and verifies canonicality.
func (p *AssetMintPayload) UnmarshalCanonical(raw []byte) error {
	*p = AssetMintPayload{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.BytesType || len(data) != 32 {
				return codec.ErrInvalidWire
			}
			copy(p.AssetID[:], data)
		case 2:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			p.Amount = val
		default:
			return fmt.Errorf("%w: unknown AssetMintPayload field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := codec.VerifyCanonical(raw, func() ([]byte, error) { return p.MarshalCanonical(), nil }); err != nil {
		return err
	}
	return p.Validate()
}

// AssetAuthTransferPayload defines the canonical payload for TxTypeAssetAuthTransfer.
type AssetAuthTransferPayload struct {
	AssetID         Hash
	NewIssuerPubKey []byte
}

// Validate checks AssetAuthTransferPayload fields.
func (p *AssetAuthTransferPayload) Validate() error {
	if p.AssetID == (Hash{}) {
		return ErrZeroAssetID
	}
	if err := crypto.ValidatePubKey(p.NewIssuerPubKey); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidAssetPayload, err)
	}
	return nil
}

// MarshalCanonical encodes AssetAuthTransferPayload.
func (p AssetAuthTransferPayload) MarshalCanonical() []byte {
	var b []byte
	if p.AssetID != (Hash{}) {
		b = codec.AppendBytes(b, 1, p.AssetID[:])
	}
	b = codec.AppendBytes(b, 2, p.NewIssuerPubKey)
	return b
}

// UnmarshalCanonical decodes AssetAuthTransferPayload and verifies canonicality.
func (p *AssetAuthTransferPayload) UnmarshalCanonical(raw []byte) error {
	*p = AssetAuthTransferPayload{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, _ uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.BytesType || len(data) != 32 {
				return codec.ErrInvalidWire
			}
			copy(p.AssetID[:], data)
		case 2:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			p.NewIssuerPubKey = append([]byte(nil), data...)
		default:
			return fmt.Errorf("%w: unknown AssetAuthTransferPayload field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := codec.VerifyCanonical(raw, func() ([]byte, error) { return p.MarshalCanonical(), nil }); err != nil {
		return err
	}
	return p.Validate()
}

// AssetAuthRevokePayload defines the canonical payload for TxTypeAssetAuthRevoke.
type AssetAuthRevokePayload struct {
	AssetID Hash
}

// Validate checks AssetAuthRevokePayload fields.
func (p *AssetAuthRevokePayload) Validate() error {
	if p.AssetID == (Hash{}) {
		return ErrZeroAssetID
	}
	return nil
}

// MarshalCanonical encodes AssetAuthRevokePayload.
func (p AssetAuthRevokePayload) MarshalCanonical() []byte {
	var b []byte
	if p.AssetID != (Hash{}) {
		b = codec.AppendBytes(b, 1, p.AssetID[:])
	}
	return b
}

// UnmarshalCanonical decodes AssetAuthRevokePayload and verifies canonicality.
func (p *AssetAuthRevokePayload) UnmarshalCanonical(raw []byte) error {
	*p = AssetAuthRevokePayload{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, _ uint64, data []byte) error {
		if num != 1 || typ != protowire.BytesType || len(data) != 32 {
			return codec.ErrInvalidWire
		}
		copy(p.AssetID[:], data)
		return nil
	})
	if err != nil {
		return err
	}
	if err := codec.VerifyCanonical(raw, func() ([]byte, error) { return p.MarshalCanonical(), nil }); err != nil {
		return err
	}
	return p.Validate()
}
