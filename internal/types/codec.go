package types

import (
	"fmt"

	"github.com/vavassxx/rosariaconnect/internal/codec"
	"google.golang.org/protobuf/encoding/protowire"
)

func consumeHash(data []byte) (Hash, error) {
	if len(data) != 32 {
		return Hash{}, fmt.Errorf("%w: expected 32-byte hash, got %d", codec.ErrInvalidWire, len(data))
	}
	var h Hash
	copy(h[:], data)
	return h, nil
}

func appendHash(b []byte, num protowire.Number, h Hash) []byte {
	if h == (Hash{}) {
		return b
	}
	return codec.AppendBytes(b, num, h[:])
}

// MarshalCanonical encodes OutPoint according to the Canonical Protobuf Wire Profile.
func (o OutPoint) MarshalCanonical() []byte {
	var b []byte
	b = appendHash(b, 1, o.TxID)
	b = codec.AppendUint32(b, 2, o.Vout)
	return b
}

// UnmarshalCanonical decodes OutPoint and verifies byte-for-byte canonicality.
func (o *OutPoint) UnmarshalCanonical(raw []byte) error {
	*o = OutPoint{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			h, err := consumeHash(data)
			if err != nil {
				return err
			}
			o.TxID = h
		case 2:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			o.Vout = uint32(val)
		default:
			return fmt.Errorf("%w: unknown OutPoint field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return o.MarshalCanonical(), nil })
}

func (in TxInput) marshal(withSignature bool) []byte {
	var b []byte
	if !in.PrevOut.IsZero() {
		b = codec.AppendMessage(b, 1, in.PrevOut.MarshalCanonical(), false)
	}
	b = codec.AppendBytes(b, 2, in.PubKey)
	if withSignature {
		b = codec.AppendBytes(b, 3, in.Signature)
	}
	return b
}

// MarshalCanonical encodes TxInput according to the Canonical Protobuf Wire Profile.
func (in TxInput) MarshalCanonical() []byte {
	return in.marshal(true)
}

// UnmarshalCanonical decodes TxInput and verifies byte-for-byte canonicality.
func (in *TxInput) UnmarshalCanonical(raw []byte) error {
	*in = TxInput{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, _ uint64, data []byte) error {
		if typ != protowire.BytesType {
			return codec.ErrInvalidWire
		}
		switch num {
		case 1:
			return in.PrevOut.UnmarshalCanonical(data)
		case 2:
			in.PubKey = append([]byte(nil), data...)
		case 3:
			in.Signature = append([]byte(nil), data...)
		default:
			return fmt.Errorf("%w: unknown TxInput field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return in.MarshalCanonical(), nil })
}

// MarshalCanonical encodes TxOutput according to the Canonical Protobuf Wire Profile.
func (out TxOutput) MarshalCanonical() []byte {
	var b []byte
	b = codec.AppendUint64(b, 1, out.Value)
	b = codec.AppendBytes(b, 2, out.RecipientPubKey)
	if out.AssetID != (Hash{}) {
		b = codec.AppendBytes(b, 3, out.AssetID[:])
	}
	return b
}

// UnmarshalCanonical decodes TxOutput and verifies byte-for-byte canonicality.
func (out *TxOutput) UnmarshalCanonical(raw []byte) error {
	*out = TxOutput{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			out.Value = val
		case 2:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			out.RecipientPubKey = append([]byte(nil), data...)
		case 3:
			if typ != protowire.BytesType || len(data) != 32 {
				return codec.ErrInvalidWire
			}
			copy(out.AssetID[:], data)
			if out.AssetID == (Hash{}) {
				return codec.ErrInvalidWire
			}
		default:
			return fmt.Errorf("%w: unknown TxOutput field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return out.MarshalCanonical(), nil })
}

func (tx *Tx) marshal(withSignatures bool) []byte {
	var b []byte
	b = codec.AppendUint32(b, 1, tx.Version)
	b = codec.AppendUint32(b, 2, tx.NetworkID)
	b = codec.AppendUint32(b, 3, uint32(tx.Type))
	for _, in := range tx.Inputs {
		b = codec.AppendMessage(b, 4, in.marshal(withSignatures), true)
	}
	for _, out := range tx.Outputs {
		b = codec.AppendMessage(b, 5, out.MarshalCanonical(), true)
	}
	b = codec.AppendBytes(b, 6, tx.Payload)
	b = codec.AppendUint64(b, 7, tx.LockTime)
	return b
}

// MarshalCanonical encodes Tx according to the Canonical Protobuf Wire Profile.
func (tx *Tx) MarshalCanonical() []byte {
	return tx.marshal(true)
}

// MarshalSigning encodes Tx with empty input signatures for SigHash calculation.
func (tx *Tx) MarshalSigning() []byte {
	return tx.marshal(false)
}

// UnmarshalCanonical decodes Tx and verifies byte-for-byte canonicality.
func (tx *Tx) UnmarshalCanonical(raw []byte) error {
	*tx = Tx{}
	const repeatedMask = (1 << 4) | (1 << 5)
	err := codec.IterFields(raw, repeatedMask, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			tx.Version = uint32(val)
		case 2:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			tx.NetworkID = uint32(val)
		case 3:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			tx.Type = TxType(val)
		case 4:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			var in TxInput
			if err := in.UnmarshalCanonical(data); err != nil {
				return err
			}
			tx.Inputs = append(tx.Inputs, in)
		case 5:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			var out TxOutput
			if err := out.UnmarshalCanonical(data); err != nil {
				return err
			}
			tx.Outputs = append(tx.Outputs, out)
		case 6:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			tx.Payload = append([]byte(nil), data...)
		case 7:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			tx.LockTime = val
		default:
			return fmt.Errorf("%w: unknown Tx field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return tx.MarshalCanonical(), nil })
}

// MarshalCanonical encodes BlockHeader according to the Canonical Protobuf Wire Profile.
func (h *BlockHeader) MarshalCanonical() []byte {
	var b []byte
	b = codec.AppendUint32(b, 1, h.Version)
	b = codec.AppendUint32(b, 2, h.NetworkID)
	b = codec.AppendUint64(b, 3, h.Height)
	b = appendHash(b, 4, h.PreviousHash)
	b = appendHash(b, 5, h.MerkleRoot)
	b = codec.AppendUint64(b, 6, h.Timestamp)
	b = codec.AppendUint32(b, 7, h.Bits)
	b = codec.AppendUint64(b, 8, h.Nonce)
	b = codec.AppendBytes(b, 9, h.PowAux)
	return b
}

// UnmarshalCanonical decodes BlockHeader and verifies byte-for-byte canonicality.
func (h *BlockHeader) UnmarshalCanonical(raw []byte) error {
	*h = BlockHeader{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 1:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			h.Version = uint32(val)
		case 2:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			h.NetworkID = uint32(val)
		case 3:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			h.Height = val
		case 4:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			prev, err := consumeHash(data)
			if err != nil {
				return err
			}
			h.PreviousHash = prev
		case 5:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			root, err := consumeHash(data)
			if err != nil {
				return err
			}
			h.MerkleRoot = root
		case 6:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			h.Timestamp = val
		case 7:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			h.Bits = uint32(val)
		case 8:
			if typ != protowire.VarintType {
				return codec.ErrInvalidWire
			}
			h.Nonce = val
		case 9:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			h.PowAux = append([]byte(nil), data...)
		default:
			return fmt.Errorf("%w: unknown BlockHeader field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return h.MarshalCanonical(), nil })
}

// MarshalCanonical encodes Block according to the Canonical Protobuf Wire Profile.
func (blk *Block) MarshalCanonical() []byte {
	var b []byte
	b = codec.AppendMessage(b, 1, blk.Header.MarshalCanonical(), false)
	for i := range blk.Transactions {
		b = codec.AppendMessage(b, 2, blk.Transactions[i].MarshalCanonical(), true)
	}
	return b
}

// UnmarshalCanonical decodes Block and verifies byte-for-byte canonicality.
func (blk *Block) UnmarshalCanonical(raw []byte) error {
	*blk = Block{}
	const repeatedMask = 1 << 2
	err := codec.IterFields(raw, repeatedMask, func(num protowire.Number, typ protowire.Type, _ uint64, data []byte) error {
		if typ != protowire.BytesType {
			return codec.ErrInvalidWire
		}
		switch num {
		case 1:
			return blk.Header.UnmarshalCanonical(data)
		case 2:
			var tx Tx
			if err := tx.UnmarshalCanonical(data); err != nil {
				return err
			}
			blk.Transactions = append(blk.Transactions, tx)
		default:
			return fmt.Errorf("%w: unknown Block field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return blk.MarshalCanonical(), nil })
}
