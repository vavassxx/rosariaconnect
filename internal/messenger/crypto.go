// Package messenger implements the RosariaConnect off-chain E2EE messenger,
// separate from the L1 chain P2P protocol, with user-selected store-and-forward relays.
package messenger

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"golang.org/x/crypto/hkdf"
)

const (
	MsgKindText       uint8 = 1
	MsgKindGroup      uint8 = 2
	MsgKindAttachment uint8 = 3

	MaxAttachmentBytes = 1 << 20 // 1 MiB per off-chain attachment
)

var (
	ErrDecryptFailed = errors.New("messenger: E2EE decryption or authentication failed")
	ErrTooLarge      = errors.New("messenger: payload exceeds limit")
)

// Envelope is the relay-visible wire container. Sender identity and content remain encrypted.
type Envelope struct {
	MsgID        [32]byte                `json:"msg_id"`
	RecipientPub [crypto.PubKeySize]byte `json:"recipient_pub"`
	EphemeralPub [crypto.PubKeySize]byte `json:"ephemeral_pub"`
	Nonce        [12]byte                `json:"nonce"`
	ExpiresAt    int64                   `json:"expires_at"`
	Ciphertext   []byte                  `json:"ciphertext"`
}

// Attachment represents an encrypted off-chain file attachment.
type Attachment struct {
	Filename string `json:"filename"`
	MimeType string `json:"mime_type"`
	SHA256   string `json:"sha256"`
	Data     []byte `json:"data"`
}

type innerPayload struct {
	SenderPub [crypto.PubKeySize]byte    `json:"sender_pub"`
	Kind      uint8                      `json:"kind"`
	GroupID   [32]byte                   `json:"group_id,omitempty"`
	Body      []byte                     `json:"body"`
	Sig       [crypto.SignatureSize]byte `json:"sig"`
}

func deriveSharedKey(priv *secp256k1.PrivateKey, pub *secp256k1.PublicKey, msgID [32]byte) ([32]byte, error) {
	shared := secp256k1.GenerateSharedSecret(priv, pub)
	r := hkdf.New(sha256.New, shared, msgID[:], []byte("RosariaConnect-E2EE-v1"))
	var key [32]byte
	if _, err := io.ReadFull(r, key[:]); err != nil {
		return key, err
	}
	return key, nil
}

func innerSigHash(msgID [32]byte, recipient [crypto.PubKeySize]byte, kind uint8, groupID [32]byte, body []byte) [32]byte {
	return crypto.TaggedHash("RosariaConnect/Messenger/v1/msg", msgID[:], recipient[:], []byte{kind}, groupID[:], body)
}

func envelopeAAD(msgID [32]byte, recipient [crypto.PubKeySize]byte, expiresAt int64) [40 + crypto.PubKeySize]byte {
	var aad [40 + crypto.PubKeySize]byte
	copy(aad[:32], msgID[:])
	binary.LittleEndian.PutUint64(aad[32:40], uint64(expiresAt))
	copy(aad[40:], recipient[:])
	return aad
}

// EncryptEnvelope seals body for recipientPub using ephemeral secp256k1 ECDH + HKDF-SHA256 + AES-256-GCM,
// embedding a Schnorr signature from senderPriv inside the encrypted payload.
func EncryptEnvelope(
	senderPriv *secp256k1.PrivateKey,
	recipientPub [crypto.PubKeySize]byte,
	kind uint8,
	groupID [32]byte,
	body []byte,
	ttl time.Duration,
) (Envelope, error) {
	maxBodyBytes := base64.StdEncoding.EncodedLen(MaxAttachmentBytes) + 4096
	if len(body) > maxBodyBytes {
		return Envelope{}, ErrTooLarge
	}
	recKey, err := secp256k1.ParsePubKey(recipientPub[:])
	if err != nil {
		return Envelope{}, err
	}
	ephPriv, ephPub, err := crypto.GenerateKey()
	if err != nil {
		return Envelope{}, err
	}

	var msgID [32]byte
	if _, err := rand.Read(msgID[:]); err != nil {
		return Envelope{}, err
	}
	senderPub := crypto.PubKeyCompressed(senderPriv)
	sigHash := innerSigHash(msgID, recipientPub, kind, groupID, body)
	sig, err := crypto.Sign(senderPriv, sigHash)
	if err != nil {
		return Envelope{}, err
	}

	innerBytes, err := json.Marshal(innerPayload{
		SenderPub: senderPub,
		Kind:      kind,
		GroupID:   groupID,
		Body:      body,
		Sig:       sig,
	})
	if err != nil {
		return Envelope{}, err
	}

	aesKey, err := deriveSharedKey(ephPriv, recKey, msgID)
	if err != nil {
		return Envelope{}, err
	}
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return Envelope{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return Envelope{}, err
	}
	var nonce [12]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return Envelope{}, err
	}
	expiresAt := time.Now().Add(ttl).Unix()
	aad := envelopeAAD(msgID, recipientPub, expiresAt)
	ct := gcm.Seal(nil, nonce[:], innerBytes, aad[:])

	return Envelope{
		MsgID:        msgID,
		RecipientPub: recipientPub,
		EphemeralPub: ephPub,
		Nonce:        nonce,
		ExpiresAt:    expiresAt,
		Ciphertext:   ct,
	}, nil
}

// DecryptEnvelope decrypts env using recipientPriv and verifies the sender's Schnorr signature.
func DecryptEnvelope(recipientPriv *secp256k1.PrivateKey, env Envelope) (senderPub [crypto.PubKeySize]byte, kind uint8, groupID [32]byte, body []byte, err error) {
	myPub := crypto.PubKeyCompressed(recipientPriv)
	if env.RecipientPub != myPub {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	ephKey, err := secp256k1.ParsePubKey(env.EphemeralPub[:])
	if err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	aesKey, err := deriveSharedKey(recipientPriv, ephKey, env.MsgID)
	if err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	block, err := aes.NewCipher(aesKey[:])
	if err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	aad := envelopeAAD(env.MsgID, myPub, env.ExpiresAt)

	plain, err := gcm.Open(nil, env.Nonce[:], env.Ciphertext, aad[:])
	if err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	var inner innerPayload
	if err := json.Unmarshal(plain, &inner); err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	sigHash := innerSigHash(env.MsgID, myPub, inner.Kind, inner.GroupID, inner.Body)
	if err := crypto.Verify(inner.SenderPub, sigHash, inner.Sig); err != nil {
		return senderPub, 0, groupID, nil, ErrDecryptFailed
	}
	return inner.SenderPub, inner.Kind, inner.GroupID, inner.Body, nil
}
