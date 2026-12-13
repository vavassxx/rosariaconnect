package types

import (
	"fmt"
	"unicode/utf8"

	"github.com/vavassxx/rosariaconnect/internal/codec"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	ServiceStatusActive     uint32 = 0
	ServiceStatusDeprecated uint32 = 1
)

// ServiceAnnouncement is the canonical payload for TX_TYPE_SERVICE_ANNOUNCEMENT.
type ServiceAnnouncement struct {
	ServiceID      Hash
	OwnerPubKey    []byte
	Name           string
	Version        string
	RepoURL        string
	ReleaseHash    []byte
	Summary        string
	OwnerSignature []byte
}

// ServiceUpdate is the canonical payload for TX_TYPE_SERVICE_UPDATE.
type ServiceUpdate struct {
	ServiceID      Hash
	Version        string
	RepoURL        string
	ReleaseHash    []byte
	Summary        string
	Status         uint32
	OwnerSignature []byte
}

func (a *ServiceAnnouncement) marshal(withSig bool) []byte {
	var b []byte
	b = appendHash(b, 1, a.ServiceID)
	b = codec.AppendBytes(b, 2, a.OwnerPubKey)
	b = codec.AppendBytes(b, 3, []byte(a.Name))
	b = codec.AppendBytes(b, 4, []byte(a.Version))
	b = codec.AppendBytes(b, 5, []byte(a.RepoURL))
	b = codec.AppendBytes(b, 6, a.ReleaseHash)
	b = codec.AppendBytes(b, 7, []byte(a.Summary))
	if withSig {
		b = codec.AppendBytes(b, 8, a.OwnerSignature)
	}
	return b
}

// MarshalCanonical encodes ServiceAnnouncement in the Canonical Protobuf Wire Profile.
func (a *ServiceAnnouncement) MarshalCanonical() []byte {
	return a.marshal(true)
}

// SigningHash returns the domain-separated hash signed by the Service Owner Key.
func (a *ServiceAnnouncement) SigningHash(networkID, schemaVersion uint32) Hash {
	return crypto.TaggedHash(
		crypto.DomainTag(networkID, schemaVersion, "service-announcement"),
		a.marshal(false),
	)
}

// UnmarshalCanonical decodes ServiceAnnouncement and verifies byte-for-byte canonicality.
func (a *ServiceAnnouncement) UnmarshalCanonical(raw []byte) error {
	*a = ServiceAnnouncement{}
	err := codec.IterFields(raw, 0, func(num protowire.Number, typ protowire.Type, _ uint64, data []byte) error {
		if typ != protowire.BytesType {
			return codec.ErrInvalidWire
		}
		switch num {
		case 1:
			h, err := consumeHash(data)
			if err != nil {
				return err
			}
			a.ServiceID = h
		case 2:
			a.OwnerPubKey = append([]byte(nil), data...)
		case 3:
			if !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			a.Name = string(data)
		case 4:
			if !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			a.Version = string(data)
		case 5:
			if !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			a.RepoURL = string(data)
		case 6:
			a.ReleaseHash = append([]byte(nil), data...)
		case 7:
			if !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			a.Summary = string(data)
		case 8:
			a.OwnerSignature = append([]byte(nil), data...)
		default:
			return fmt.Errorf("%w: unknown ServiceAnnouncement field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return a.MarshalCanonical(), nil })
}

func (u *ServiceUpdate) marshal(withSig bool) []byte {
	var b []byte
	b = appendHash(b, 1, u.ServiceID)
	b = codec.AppendBytes(b, 2, []byte(u.Version))
	b = codec.AppendBytes(b, 3, []byte(u.RepoURL))
	b = codec.AppendBytes(b, 4, u.ReleaseHash)
	b = codec.AppendBytes(b, 5, []byte(u.Summary))
	b = codec.AppendUint32(b, 6, u.Status)
	if withSig {
		b = codec.AppendBytes(b, 7, u.OwnerSignature)
	}
	return b
}

// MarshalCanonical encodes ServiceUpdate in the Canonical Protobuf Wire Profile.
func (u *ServiceUpdate) MarshalCanonical() []byte {
	return u.marshal(true)
}

// SigningHash returns the domain-separated hash signed by the original Service Owner Key.
func (u *ServiceUpdate) SigningHash(networkID, schemaVersion uint32) Hash {
	return crypto.TaggedHash(
		crypto.DomainTag(networkID, schemaVersion, "service-update"),
		u.marshal(false),
	)
}

// UnmarshalCanonical decodes ServiceUpdate and verifies byte-for-byte canonicality.
func (u *ServiceUpdate) UnmarshalCanonical(raw []byte) error {
	*u = ServiceUpdate{}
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
			u.ServiceID = h
		case 2:
			if typ != protowire.BytesType || !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			u.Version = string(data)
		case 3:
			if typ != protowire.BytesType || !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			u.RepoURL = string(data)
		case 4:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			u.ReleaseHash = append([]byte(nil), data...)
		case 5:
			if typ != protowire.BytesType || !utf8.Valid(data) {
				return codec.ErrInvalidWire
			}
			u.Summary = string(data)
		case 6:
			if typ != protowire.VarintType || val > uint64(^uint32(0)) {
				return codec.ErrInvalidWire
			}
			u.Status = uint32(val)
		case 7:
			if typ != protowire.BytesType {
				return codec.ErrInvalidWire
			}
			u.OwnerSignature = append([]byte(nil), data...)
		default:
			return fmt.Errorf("%w: unknown ServiceUpdate field %d", codec.ErrInvalidWire, num)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return codec.VerifyCanonical(raw, func() ([]byte, error) { return u.MarshalCanonical(), nil })
}
