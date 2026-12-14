package types

import (
	"bytes"
	"testing"
)

func FuzzTxUnmarshalCanonical(f *testing.F) {
	tx, _ := sampleTxAndHeader()
	f.Add(tx.MarshalCanonical())
	f.Add([]byte{0x08, 0x80, 0x00}) // non-canonical varint
	f.Add([]byte{0x98, 0x06, 0x01}) // unknown field

	f.Fuzz(func(t *testing.T, data []byte) {
		var decoded Tx
		if err := decoded.UnmarshalCanonical(data); err == nil {
			if !bytes.Equal(data, decoded.MarshalCanonical()) {
				t.Fatalf("canonical round-trip mismatch")
			}
			_ = decoded.TxID()
		}
	})
}

func FuzzBlockUnmarshalCanonical(f *testing.F) {
	tx, hdr := sampleTxAndHeader()
	blk := Block{Header: hdr, Transactions: []Tx{tx}}
	f.Add(blk.MarshalCanonical())
	f.Add([]byte{0x0a, 0x00})

	f.Fuzz(func(t *testing.T, data []byte) {
		var decoded Block
		if err := decoded.UnmarshalCanonical(data); err == nil {
			if !bytes.Equal(data, decoded.MarshalCanonical()) {
				t.Fatalf("block canonical round-trip mismatch")
			}
			_ = decoded.Header.Hash()
		}
	})
}

func FuzzServicePayloads(f *testing.F) {
	a := ServiceAnnouncement{
		ServiceID: Hash{1, 2, 3},
		Name:      "svc",
		Version:   "1.0",
	}
	f.Add(a.MarshalCanonical())
	u := ServiceUpdate{
		ServiceID: Hash{1, 2, 3},
		Version:   "1.1",
		Status:    ServiceStatusDeprecated,
	}
	f.Add(u.MarshalCanonical())

	f.Fuzz(func(t *testing.T, data []byte) {
		var sa ServiceAnnouncement
		if err := sa.UnmarshalCanonical(data); err == nil {
			if !bytes.Equal(data, sa.MarshalCanonical()) {
				t.Fatalf("ServiceAnnouncement round-trip mismatch")
			}
		}
		var su ServiceUpdate
		if err := su.UnmarshalCanonical(data); err == nil {
			if !bytes.Equal(data, su.MarshalCanonical()) {
				t.Fatalf("ServiceUpdate round-trip mismatch")
			}
		}
	})
}
