package codec

import (
	"errors"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func TestCanonicalRoundTripAndRejections(t *testing.T) {
	var enc []byte
	enc = AppendUint32(enc, 1, 0) // omitted default
	enc = AppendUint32(enc, 2, 7)
	enc = AppendUint64(enc, 3, 42)
	enc = AppendBytes(enc, 4, []byte("hi"))
	enc = AppendMessage(enc, 5, nil, true) // repeated empty

	var got2 uint32
	var got3 uint64
	var got4 []byte
	var got5Count int
	repeatedMask := uint64(1 << 5)

	err := IterFields(enc, repeatedMask, func(num protowire.Number, typ protowire.Type, val uint64, data []byte) error {
		switch num {
		case 2:
			if typ != protowire.VarintType {
				return ErrInvalidWire
			}
			got2 = uint32(val)
		case 3:
			got3 = val
		case 4:
			got4 = data
		case 5:
			got5Count++
		default:
			return ErrInvalidWire
		}
		return nil
	})
	if err != nil {
		t.Fatalf("IterFields failed: %v", err)
	}
	if got2 != 7 || got3 != 42 || string(got4) != "hi" || got5Count != 1 {
		t.Fatalf("unexpected decoded values: %d %d %q %d", got2, got3, got4, got5Count)
	}
	if err := VerifyCanonical(enc, func() ([]byte, error) { return enc, nil }); err != nil {
		t.Fatalf("VerifyCanonical failed: %v", err)
	}

	// Non-canonical varint (overlong 0x80 0x00 for value 0 on field 1).
	nonCanonVarint := []byte{0x08, 0x80, 0x00}
	if err := VerifyCanonical(nonCanonVarint, func() ([]byte, error) { return nil, nil }); !errors.Is(err, ErrNonCanonical) {
		t.Fatalf("expected ErrNonCanonical, got %v", err)
	}

	// Out-of-order fields: field 3 then field 2.
	var outOfOrder []byte
	outOfOrder = AppendUint64(outOfOrder, 3, 1)
	outOfOrder = AppendUint32(outOfOrder, 2, 1)
	if err := IterFields(outOfOrder, 0, func(protowire.Number, protowire.Type, uint64, []byte) error { return nil }); !errors.Is(err, ErrInvalidWire) {
		t.Fatalf("expected ErrInvalidWire for out-of-order, got %v", err)
	}

	// Duplicate singular field: field 2 twice.
	var dup []byte
	dup = AppendUint32(dup, 2, 1)
	dup = AppendUint32(dup, 2, 2)
	if err := IterFields(dup, 0, func(protowire.Number, protowire.Type, uint64, []byte) error { return nil }); !errors.Is(err, ErrInvalidWire) {
		t.Fatalf("expected ErrInvalidWire for duplicate singular, got %v", err)
	}

	// Unsupported wire type (Fixed32).
	var fixed32 []byte
	fixed32 = protowire.AppendTag(fixed32, 1, protowire.Fixed32Type)
	fixed32 = protowire.AppendFixed32(fixed32, 123)
	if err := IterFields(fixed32, 0, func(protowire.Number, protowire.Type, uint64, []byte) error { return nil }); !errors.Is(err, ErrInvalidWire) {
		t.Fatalf("expected ErrInvalidWire for fixed32, got %v", err)
	}
}
