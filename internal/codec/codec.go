// Package codec implements the RosariaConnect Canonical Protobuf Wire Profile
// directly over google.golang.org/protobuf/encoding/protowire.
package codec

import (
	"bytes"
	"errors"
	"fmt"

	"google.golang.org/protobuf/encoding/protowire"
)

var (
	// ErrNonCanonical is returned when input bytes do not match their canonical re-encoding.
	ErrNonCanonical = errors.New("codec: non-canonical wire encoding")
	// ErrInvalidWire is returned for malformed protobuf wire data, unexpected wire types,
	// out-of-order fields, duplicate singular fields, or unknown fields.
	ErrInvalidWire = errors.New("codec: invalid wire format")
)

// AppendUint32 encodes a non-zero uint32 field in canonical proto3 form.
func AppendUint32(b []byte, num protowire.Number, v uint32) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, uint64(v))
}

// AppendUint64 encodes a non-zero uint64 field in canonical proto3 form.
func AppendUint64(b []byte, num protowire.Number, v uint64) []byte {
	if v == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.VarintType)
	return protowire.AppendVarint(b, v)
}

// AppendBytes encodes a non-empty byte slice field in canonical proto3 form.
func AppendBytes(b []byte, num protowire.Number, v []byte) []byte {
	if len(v) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, v)
}

// AppendMessage encodes an embedded message field.
// For singular fields, empty messages are omitted (allowEmpty = false).
// For repeated fields, every element is encoded (allowEmpty = true).
func AppendMessage(b []byte, num protowire.Number, msg []byte, allowEmpty bool) []byte {
	if !allowEmpty && len(msg) == 0 {
		return b
	}
	b = protowire.AppendTag(b, num, protowire.BytesType)
	return protowire.AppendBytes(b, msg)
}

// FieldHandler processes a single decoded wire field.
// For VarintType, val is populated; for BytesType, data is populated.
type FieldHandler func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error

// IterFields iterates over b, enforcing ascending field numbers, no duplicate singular fields,
// and allowing only VarintType and BytesType. repeatedMask is a bitmask of (1 << fieldNumber)
// for repeated fields (field numbers 1..63).
func IterFields(b []byte, repeatedMask uint64, fn FieldHandler) error {
	var lastNum protowire.Number
	for len(b) > 0 {
		num, typ, tagLen := protowire.ConsumeTag(b)
		if tagLen < 0 {
			return fmt.Errorf("%w: %v", ErrInvalidWire, protowire.ParseError(tagLen))
		}
		if num <= 0 {
			return fmt.Errorf("%w: invalid field number %d", ErrInvalidWire, num)
		}
		if num < lastNum {
			return fmt.Errorf("%w: field %d out of order after %d", ErrInvalidWire, num, lastNum)
		}
		if num == lastNum {
			if num >= 64 || (repeatedMask&(1<<uint(num))) == 0 {
				return fmt.Errorf("%w: duplicate singular field %d", ErrInvalidWire, num)
			}
		}
		lastNum = num
		b = b[tagLen:]

		switch typ {
		case protowire.VarintType:
			v, n := protowire.ConsumeVarint(b)
			if n < 0 {
				return fmt.Errorf("%w: %v", ErrInvalidWire, protowire.ParseError(n))
			}
			if err := fn(num, typ, v, nil); err != nil {
				return err
			}
			b = b[n:]
		case protowire.BytesType:
			data, n := protowire.ConsumeBytes(b)
			if n < 0 {
				return fmt.Errorf("%w: %v", ErrInvalidWire, protowire.ParseError(n))
			}
			if err := fn(num, typ, 0, data); err != nil {
				return err
			}
			b = b[n:]
		default:
			return fmt.Errorf("%w: unsupported wire type %d for field %d", ErrInvalidWire, typ, num)
		}
	}
	return nil
}

// VerifyCanonical checks that raw matches the canonical re-encoding byte-for-byte.
func VerifyCanonical(raw []byte, reencode func() ([]byte, error)) error {
	canonical, err := reencode()
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, canonical) {
		return ErrNonCanonical
	}
	return nil
}
