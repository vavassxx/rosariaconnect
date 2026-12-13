// Package crypto provides domain-separated tagged SHA-256 hashing
// and EC-Schnorr-DCRv0 signatures over secp256k1.
package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/decred/dcrd/dcrec/secp256k1/v4/schnorr"
)

// PubKeySize is the compressed secp256k1 public key size in bytes.
const PubKeySize = schnorr.PubKeyBytesLen

// SignatureSize is the Schnorr signature size in bytes.
const SignatureSize = schnorr.SignatureSize

// ErrInvalidSignature is returned when a Schnorr signature fails verification.
var ErrInvalidSignature = errors.New("crypto: invalid schnorr signature")

// DomainTag builds a domain-separation tag bound to schema version, network ID, and purpose.
func DomainTag(networkID, schemaVersion uint32, purpose string) string {
	return fmt.Sprintf("RosariaConnect/v%d/net%d/%s", schemaVersion, networkID, purpose)
}

// TaggedHash computes SHA256(SHA256(tag) || SHA256(tag) || parts...).
func TaggedHash(tag string, parts ...[]byte) [32]byte {
	tagHash := sha256.Sum256([]byte(tag))
	h := sha256.New()
	h.Write(tagHash[:])
	h.Write(tagHash[:])
	for _, p := range parts {
		h.Write(p)
	}
	var out [32]byte
	copy(out[:], h.Sum(nil))
	return out
}

// GenerateKey generates a new secp256k1 private key and its 33-byte compressed public key.
func GenerateKey() (*secp256k1.PrivateKey, [PubKeySize]byte, error) {
	priv, err := secp256k1.GeneratePrivateKey()
	if err != nil {
		return nil, [PubKeySize]byte{}, err
	}
	return priv, PubKeyCompressed(priv), nil
}

// PubKeyCompressed returns the 33-byte compressed secp256k1 public key for priv.
func PubKeyCompressed(priv *secp256k1.PrivateKey) [PubKeySize]byte {
	var out [PubKeySize]byte
	copy(out[:], priv.PubKey().SerializeCompressed())
	return out
}

// Sign signs a 32-byte message hash with EC-Schnorr-DCRv0.
func Sign(priv *secp256k1.PrivateKey, msgHash [32]byte) ([SignatureSize]byte, error) {
	var out [SignatureSize]byte
	sig, err := schnorr.Sign(priv, msgHash[:])
	if err != nil {
		return out, err
	}
	copy(out[:], sig.Serialize())
	return out, nil
}

// ValidatePubKey checks that pubBytes is a valid 33-byte compressed secp256k1 public key.
func ValidatePubKey(pubBytes []byte) error {
	if len(pubBytes) != PubKeySize {
		return fmt.Errorf("crypto: expected %d-byte pubkey, got %d", PubKeySize, len(pubBytes))
	}
	if _, err := schnorr.ParsePubKey(pubBytes); err != nil {
		return fmt.Errorf("crypto: invalid pubkey: %w", err)
	}
	return nil
}

// ParsePubKeyHex decodes and validates a 33-byte compressed secp256k1 public key from hex.
func ParsePubKeyHex(s string) ([PubKeySize]byte, error) {
	var pub [PubKeySize]byte
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return pub, fmt.Errorf("crypto: invalid pubkey hex: %w", err)
	}
	if err := ValidatePubKey(raw); err != nil {
		return pub, err
	}
	copy(pub[:], raw)
	return pub, nil
}

// Verify checks a 64-byte Schnorr signature against a 33-byte compressed public key and 32-byte hash.
func Verify(pubKey [PubKeySize]byte, msgHash [32]byte, sigBytes [SignatureSize]byte) error {
	pub, err := schnorr.ParsePubKey(pubKey[:])
	if err != nil {
		return fmt.Errorf("crypto: invalid pubkey: %w", err)
	}
	sig, err := schnorr.ParseSignature(sigBytes[:])
	if err != nil {
		return fmt.Errorf("crypto: invalid signature encoding: %w", err)
	}
	if !sig.Verify(msgHash[:], pub) {
		return ErrInvalidSignature
	}
	return nil
}
