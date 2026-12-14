package messenger

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"math/bits"
	"sort"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

// DefaultRelayMessageReward is the small default per-message reward (0.00001 RSRIA = 10,000,000 base units)
// paid to a relay operator upon verified E2EE message delivery.
const DefaultRelayMessageReward uint64 = 10_000_000

var (
	ErrInvalidVoucher   = errors.New("messenger: invalid delivery voucher")
	ErrInvalidReceipt   = errors.New("messenger: invalid delivery receipt")
	ErrDuplicateVoucher = errors.New("messenger: voucher already submitted or settled")
	ErrNoPendingPayouts = errors.New("messenger: no pending delivery receipts for payer")
)

// DeliveryVoucher is a payer-signed off-chain promise to reward relayPubKey upon verified delivery of msgID.
type DeliveryVoucher struct {
	VoucherID    [32]byte
	MsgID        [32]byte
	PayerPubKey  [crypto.PubKeySize]byte
	RecipientPub [crypto.PubKeySize]byte
	RelayPubKey  [crypto.PubKeySize]byte
	Reward       uint64
	ExpiresAt    int64
	PayerSig     [crypto.SignatureSize]byte
}

// DeliveryReceipt pairs a DeliveryVoucher with the recipient's confirmation signature.
type DeliveryReceipt struct {
	Voucher      DeliveryVoucher
	RecipientSig [crypto.SignatureSize]byte
}

func (v *DeliveryVoucher) signingHash() [32]byte {
	var buf [16]byte
	binary.LittleEndian.PutUint64(buf[0:8], v.Reward)
	binary.LittleEndian.PutUint64(buf[8:16], uint64(v.ExpiresAt))
	return crypto.TaggedHash(
		"RosariaConnect/Messenger/v1/voucher",
		v.VoucherID[:], v.MsgID[:], v.PayerPubKey[:], v.RecipientPub[:], v.RelayPubKey[:], buf[:],
	)
}

func (r *DeliveryReceipt) receiptHash() [32]byte {
	return crypto.TaggedHash(
		"RosariaConnect/Messenger/v1/receipt",
		r.Voucher.VoucherID[:], r.Voucher.MsgID[:], r.Voucher.RelayPubKey[:], r.Voucher.RecipientPub[:],
	)
}

// CreateVoucher builds and signs a DeliveryVoucher from payerPriv.
func CreateVoucher(
	payerPriv *secp256k1.PrivateKey,
	msgID [32]byte,
	recipientPub, relayPub [crypto.PubKeySize]byte,
	reward uint64,
	ttl time.Duration,
) (DeliveryVoucher, error) {
	if reward == 0 || ttl <= 0 {
		return DeliveryVoucher{}, ErrInvalidVoucher
	}
	if err := crypto.ValidatePubKey(recipientPub[:]); err != nil {
		return DeliveryVoucher{}, err
	}
	if err := crypto.ValidatePubKey(relayPub[:]); err != nil {
		return DeliveryVoucher{}, err
	}
	var vid [32]byte
	if _, err := rand.Read(vid[:]); err != nil {
		return DeliveryVoucher{}, err
	}
	v := DeliveryVoucher{
		VoucherID:    vid,
		MsgID:        msgID,
		PayerPubKey:  crypto.PubKeyCompressed(payerPriv),
		RecipientPub: recipientPub,
		RelayPubKey:  relayPub,
		Reward:       reward,
		ExpiresAt:    time.Now().Add(ttl).Unix(),
	}
	sig, err := crypto.Sign(payerPriv, v.signingHash())
	if err != nil {
		return DeliveryVoucher{}, err
	}
	v.PayerSig = sig
	return v, nil
}

// AcknowledgeDelivery signs a DeliveryReceipt as the message recipient.
func AcknowledgeDelivery(recipientPriv *secp256k1.PrivateKey, v DeliveryVoucher) (DeliveryReceipt, error) {
	if crypto.PubKeyCompressed(recipientPriv) != v.RecipientPub {
		return DeliveryReceipt{}, ErrInvalidReceipt
	}
	r := DeliveryReceipt{Voucher: v}
	sig, err := crypto.Sign(recipientPriv, r.receiptHash())
	if err != nil {
		return DeliveryReceipt{}, err
	}
	r.RecipientSig = sig
	return r, nil
}

// VerifyReceipt verifies voucher fields, expiration, payer signature, and recipient signature.
func VerifyReceipt(r *DeliveryReceipt, now int64) error {
	v := &r.Voucher
	if v.Reward == 0 || v.ExpiresAt <= now {
		return ErrInvalidVoucher
	}
	if err := crypto.Verify(v.PayerPubKey, v.signingHash(), v.PayerSig); err != nil {
		return ErrInvalidVoucher
	}
	if err := crypto.Verify(v.RecipientPub, r.receiptHash(), r.RecipientSig); err != nil {
		return ErrInvalidReceipt
	}
	return nil
}

// ReceiptAggregator validates off-chain delivery receipts, prevents replay/double-claiming,
// and aggregates payouts per relay into a single L1 TRANSFER output list.
type ReceiptAggregator struct {
	mu      sync.Mutex
	used    map[[32]byte]struct{}
	pending map[[32]byte]DeliveryReceipt
}

// NewReceiptAggregator creates an empty ReceiptAggregator.
func NewReceiptAggregator() *ReceiptAggregator {
	return &ReceiptAggregator{
		used:    make(map[[32]byte]struct{}),
		pending: make(map[[32]byte]DeliveryReceipt),
	}
}

// AddReceipt verifies r and queues it for aggregated settlement.
func (a *ReceiptAggregator) AddReceipt(r DeliveryReceipt) error {
	if err := VerifyReceipt(&r, time.Now().Unix()); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, dup := a.used[r.Voucher.VoucherID]; dup {
		return ErrDuplicateVoucher
	}
	a.used[r.Voucher.VoucherID] = struct{}{}
	a.pending[r.Voucher.VoucherID] = r
	return nil
}

// BuildSettlementOutputs aggregates all pending receipts for payerPub by relayPubKey,
// marks them settled, and returns deterministic TxOutputs for a single L1 TRANSFER transaction.
func (a *ReceiptAggregator) BuildSettlementOutputs(payerPub [crypto.PubKeySize]byte) ([]types.TxOutput, [][32]byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	totals := make(map[[crypto.PubKeySize]byte]uint64)
	var settledIDs [][32]byte
	for id, r := range a.pending {
		if r.Voucher.PayerPubKey != payerPub {
			continue
		}
		sum, carry := bits.Add64(totals[r.Voucher.RelayPubKey], r.Voucher.Reward, 0)
		if carry != 0 {
			return nil, nil, errors.New("messenger: settlement total overflow")
		}
		totals[r.Voucher.RelayPubKey] = sum
		settledIDs = append(settledIDs, id)
	}
	if len(settledIDs) == 0 {
		return nil, nil, ErrNoPendingPayouts
	}

	relays := make([][crypto.PubKeySize]byte, 0, len(totals))
	for rk := range totals {
		relays = append(relays, rk)
	}
	sort.Slice(relays, func(i, j int) bool {
		return bytes.Compare(relays[i][:], relays[j][:]) < 0
	})

	outputs := make([]types.TxOutput, len(relays))
	for i, rk := range relays {
		outputs[i] = types.TxOutput{
			Value:           totals[rk],
			RecipientPubKey: append([]byte(nil), rk[:]...),
		}
	}
	for _, id := range settledIDs {
		delete(a.pending, id)
	}
	return outputs, settledIDs, nil
}
