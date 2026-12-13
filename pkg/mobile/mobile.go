// Package mobile exposes a gomobile-compatible pure-Go facade over RosariaConnect wallet
// for Android (ARM64) and iOS/macOS clients without cgo or background mining.
package mobile

import (
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/wallet"
)

// NewSeed generates a 256-bit seed with a 4-byte SHA-256 checksum encoded as hex.
func NewSeed() (string, error) {
	return wallet.NewSeed()
}

// CreateEncryptedWallet creates an Argon2id + AES-256-GCM encrypted wallet backup from seedHex.
func CreateEncryptedWallet(seedHex, passphrase string, networkID int64) ([]byte, error) {
	if networkID <= 0 {
		return nil, errors.New("mobile: invalid networkID")
	}
	w, err := wallet.New(seedHex, uint32(networkID))
	if err != nil {
		return nil, err
	}
	return w.ExportBackup(passphrase)
}

// PrimaryAddress decrypts backupJSON and returns the primary 33-byte compressed pubkey hex.
func PrimaryAddress(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	pub := w.PrimaryAddress()
	return hex.EncodeToString(pub[:]), nil
}

// SummaryJSON decrypts backupJSON and returns wallet metadata/network identity as JSON.
func SummaryJSON(backupJSON []byte, passphrase string) (string, error) {
	w, err := wallet.RestoreBackup(backupJSON, passphrase)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(w.Summary())
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// ValidateAddress checks whether pubHex is a valid 33-byte compressed secp256k1 public key.
func ValidateAddress(pubHex string) error {
	raw, err := hex.DecodeString(pubHex)
	if err != nil {
		return err
	}
	return crypto.ValidatePubKey(raw)
}
