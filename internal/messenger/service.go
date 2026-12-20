package messenger

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/decred/dcrd/dcrec/secp256k1/v4"
	"github.com/vavassxx/rosariaconnect/internal/crypto"
)

// ServiceConfig configures a full-featured stateful E2EE messenger service.
type ServiceConfig struct {
	DBPath      string
	Identity    *secp256k1.PrivateKey
	ListenAddrs []string
	EnableRelay bool
	EnableNAT   bool
	OnIncoming  func(StoredMessage)
}

// Service coordinates SQLite chat/contact persistence, persistent libp2p E2EE transport,
// group fan-out, off-chain attachments, and background relay polling.
type Service struct {
	store      *Store
	node       *Node
	myPub      [crypto.PubKeySize]byte
	myPubHex   string
	onIncoming func(StoredMessage)

	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
}

type groupWirePayload struct {
	Title   string   `json:"title,omitempty"`
	Members []string `json:"members,omitempty"`
	Text    string   `json:"text"`
}

// NewService opens the SQLite store and starts a persistent E2EE messenger libp2p node.
func NewService(parentCtx context.Context, cfg ServiceConfig) (*Service, error) {
	st, err := OpenStore(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	ident := cfg.Identity
	if ident == nil {
		ident, _, err = crypto.GenerateKey()
		if err != nil {
			_ = st.Close()
			return nil, err
		}
	}
	myPub := crypto.PubKeyCompressed(ident)
	ctx, cancel := context.WithCancel(parentCtx)
	svc := &Service{
		store:      st,
		myPub:      myPub,
		myPubHex:   hex.EncodeToString(myPub[:]),
		onIncoming: cfg.OnIncoming,
		ctx:        ctx,
		cancel:     cancel,
	}
	node, err := NewNode(ctx, Config{
		ListenAddrs: cfg.ListenAddrs,
		Identity:    ident,
		EnableRelay: cfg.EnableRelay,
		EnableNAT:   cfg.EnableNAT,
		OnMessage:   svc.handleIncoming,
	})
	if err != nil {
		cancel()
		_ = st.Close()
		return nil, err
	}
	svc.node = node
	return svc, nil
}

// Close shuts down the libp2p host and SQLite store.
func (s *Service) Close() error {
	s.cancel()
	var firstErr error
	if s.node != nil {
		if err := s.node.Close(); err != nil {
			firstErr = err
		}
	}
	if s.store != nil {
		if err := s.store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (s *Service) Store() *Store   { return s.store }
func (s *Service) Node() *Node     { return s.node }
func (s *Service) PubKey() string  { return s.myPubHex }
func (s *Service) Addrs() []string { return s.node.Addrs() }

// OpenDirectChat ensures a 1-to-1 chat exists for peerPubHex and optionally saves alias.
func (s *Service) OpenDirectChat(peerPubHex, alias string) (Chat, error) {
	pub, err := crypto.ParsePubKeyHex(peerPubHex)
	if err != nil {
		return Chat{}, err
	}
	clean := hex.EncodeToString(pub[:])
	title := strings.TrimSpace(alias)
	if existing, ok, err := s.store.GetContact(clean); err == nil && ok {
		if title == "" {
			title = existing.Alias
		} else if title != existing.Alias {
			existing.Alias = title
			_ = s.store.UpsertContact(existing)
		}
	} else if title != "" {
		_ = s.store.UpsertContact(Contact{PubKey: clean, Alias: title})
	}
	if title == "" {
		title = clean[:12] + "..."
	}
	chatID := "direct:" + clean
	if err := s.store.UpsertChat(Chat{
		ChatID:  chatID,
		Kind:    ChatKindDirect,
		Title:   title,
		PeerPub: clean,
		Members: []string{s.myPubHex, clean},
	}); err != nil {
		return Chat{}, err
	}
	ch, _, err := s.store.GetChat(chatID)
	return ch, err
}

// CreateGroupChat creates an E2EE group chat with a random 32-byte GroupID.
func (s *Service) CreateGroupChat(title string, memberPubs []string) (Chat, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return Chat{}, errors.New("messenger: group title is required")
	}
	seen := map[string]struct{}{s.myPubHex: {}}
	members := []string{s.myPubHex}
	for _, raw := range memberPubs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		pub, err := crypto.ParsePubKeyHex(raw)
		if err != nil {
			return Chat{}, fmt.Errorf("invalid member pubkey %q: %w", raw, err)
		}
		h := hex.EncodeToString(pub[:])
		if _, dup := seen[h]; !dup {
			seen[h] = struct{}{}
			members = append(members, h)
		}
	}
	if len(members) < 2 {
		return Chat{}, errors.New("messenger: group requires at least 1 other member")
	}
	var gid [32]byte
	if _, err := rand.Read(gid[:]); err != nil {
		return Chat{}, err
	}
	gidHex := hex.EncodeToString(gid[:])
	chatID := "group:" + gidHex
	if err := s.store.UpsertChat(Chat{
		ChatID:  chatID,
		Kind:    ChatKindGroup,
		Title:   title,
		GroupID: gidHex,
		Members: members,
	}); err != nil {
		return Chat{}, err
	}
	ch, _, err := s.store.GetChat(chatID)
	return ch, err
}

func (s *Service) pickRelayForPeer(peerPubHex string) (string, error) {
	if peerPubHex != "" {
		if c, ok, err := s.store.GetContact(peerPubHex); err == nil && ok && c.RelayAddr != "" {
			return c.RelayAddr, nil
		}
	}
	relays, err := s.store.ListRelays()
	if err != nil {
		return "", err
	}
	if len(relays) == 0 {
		return "", errors.New("messenger: no relay configured — add a relay multiaddr first")
	}
	return relays[0].Maddr, nil
}

// SendText encrypts and sends a text message to a direct or group chat and persists it in SQLite.
func (s *Service) SendText(ctx context.Context, chatID, text string) (StoredMessage, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return StoredMessage{}, errors.New("messenger: message text must not be empty")
	}
	ch, ok, err := s.store.GetChat(chatID)
	if err != nil {
		return StoredMessage{}, err
	}
	if !ok {
		return StoredMessage{}, errors.New("messenger: chat not found")
	}

	var firstMsgID [32]byte
	if ch.Kind == ChatKindGroup {
		rawGID, err := hex.DecodeString(ch.GroupID)
		if err != nil || len(rawGID) != 32 {
			return StoredMessage{}, errors.New("messenger: invalid group_id")
		}
		var gid [32]byte
		copy(gid[:], rawGID)
		wire, _ := json.Marshal(groupWirePayload{Title: ch.Title, Members: ch.Members, Text: text})

		delivered := 0
		var lastErr error
		for _, mHex := range ch.Members {
			if strings.EqualFold(mHex, s.myPubHex) {
				continue
			}
			recPub, err := crypto.ParsePubKeyHex(mHex)
			if err != nil {
				continue
			}
			target, err := s.pickRelayForPeer(mHex)
			if err != nil {
				lastErr = err
				continue
			}
			mid, err := s.node.SendDirect(ctx, target, recPub, MsgKindGroup, gid, wire)
			if err != nil {
				lastErr = err
				continue
			}
			s.store.MarkRelayOK(target)
			if firstMsgID == ([32]byte{}) {
				firstMsgID = mid
			}
			delivered++
		}
		if delivered == 0 {
			if lastErr != nil {
				return StoredMessage{}, lastErr
			}
			return StoredMessage{}, errors.New("messenger: failed to deliver to any group member")
		}
	} else {
		recPub, err := crypto.ParsePubKeyHex(ch.PeerPub)
		if err != nil {
			return StoredMessage{}, err
		}
		target, err := s.pickRelayForPeer(ch.PeerPub)
		if err != nil {
			return StoredMessage{}, err
		}
		mid, err := s.node.SendDirect(ctx, target, recPub, MsgKindText, [32]byte{}, []byte(text))
		if err != nil {
			return StoredMessage{}, err
		}
		s.store.MarkRelayOK(target)
		firstMsgID = mid
	}

	kind := MsgKindText
	if ch.Kind == ChatKindGroup {
		kind = MsgKindGroup
	}
	msg := StoredMessage{
		MsgID:     hex.EncodeToString(firstMsgID[:]),
		ChatID:    chatID,
		SenderPub: s.myPubHex,
		Direction: MsgDirOut,
		Kind:      kind,
		Body:      text,
		Status:    MsgStatusSent,
		CreatedAt: time.Now().Unix(),
	}
	_, err = s.store.SaveMessage(msg)
	return msg, err
}

// SendAttachment encrypts and sends an off-chain binary attachment (<= 1 MiB) to a chat.
func (s *Service) SendAttachment(ctx context.Context, chatID, filename, mimeType string, data []byte) (StoredMessage, error) {
	if len(data) == 0 || len(data) > MaxAttachmentBytes {
		return StoredMessage{}, ErrTooLarge
	}
	ch, ok, err := s.store.GetChat(chatID)
	if err != nil || !ok {
		return StoredMessage{}, errors.New("messenger: chat not found")
	}
	sum := sha256.Sum256(data)
	att := Attachment{
		Filename: filename,
		MimeType: mimeType,
		SHA256:   hex.EncodeToString(sum[:]),
		Data:     data,
	}
	payload, err := json.Marshal(att)
	if err != nil {
		return StoredMessage{}, err
	}

	var firstMsgID [32]byte
	if ch.Kind == ChatKindGroup {
		rawGID, _ := hex.DecodeString(ch.GroupID)
		var gid [32]byte
		copy(gid[:], rawGID)
		delivered := 0
		var lastErr error
		for _, mHex := range ch.Members {
			if strings.EqualFold(mHex, s.myPubHex) {
				continue
			}
			recPub, err := crypto.ParsePubKeyHex(mHex)
			if err != nil {
				continue
			}
			target, err := s.pickRelayForPeer(mHex)
			if err != nil {
				lastErr = err
				continue
			}
			mid, err := s.node.SendDirect(ctx, target, recPub, MsgKindAttachment, gid, payload)
			if err != nil {
				lastErr = err
				continue
			}
			if firstMsgID == ([32]byte{}) {
				firstMsgID = mid
			}
			delivered++
		}
		if delivered == 0 {
			if lastErr != nil {
				return StoredMessage{}, lastErr
			}
			return StoredMessage{}, errors.New("messenger: attachment delivery failed")
		}
	} else {
		recPub, err := crypto.ParsePubKeyHex(ch.PeerPub)
		if err != nil {
			return StoredMessage{}, err
		}
		target, err := s.pickRelayForPeer(ch.PeerPub)
		if err != nil {
			return StoredMessage{}, err
		}
		mid, err := s.node.SendDirect(ctx, target, recPub, MsgKindAttachment, [32]byte{}, payload)
		if err != nil {
			return StoredMessage{}, err
		}
		firstMsgID = mid
	}

	msg := StoredMessage{
		MsgID:          hex.EncodeToString(firstMsgID[:]),
		ChatID:         chatID,
		SenderPub:      s.myPubHex,
		Direction:      MsgDirOut,
		Kind:           MsgKindAttachment,
		Body:           filename,
		AttachmentName: filename,
		AttachmentMime: mimeType,
		AttachmentB64:  base64.StdEncoding.EncodeToString(data),
		Status:         MsgStatusSent,
		CreatedAt:      time.Now().Unix(),
	}
	_, err = s.store.SaveMessage(msg)
	return msg, err
}

// SyncRelays fetches pending E2EE envelopes from all configured relays and stores them.
func (s *Service) SyncRelays(ctx context.Context) (int, error) {
	relays, err := s.store.ListRelays()
	if err != nil {
		return 0, err
	}
	total := 0
	var lastErr error
	for _, r := range relays {
		rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		n, err := s.node.FetchFromRelay(rctx, r.Maddr)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		s.store.MarkRelayOK(r.Maddr)
		total += n
	}
	if total == 0 && len(relays) > 0 && lastErr != nil {
		return 0, lastErr
	}
	return total, nil
}

func (s *Service) handleIncoming(m DecryptedMessage) {
	senderHex := hex.EncodeToString(m.SenderPub[:])
	// Respect blocked contacts silently.
	if c, ok, err := s.store.GetContact(senderHex); err == nil && ok && c.Blocked {
		return
	}

	var chatID string
	var body string
	var attName, attMime, attB64 string

	if m.GroupID != ([32]byte{}) {
		gidHex := hex.EncodeToString(m.GroupID[:])
		chatID = "group:" + gidHex
		title := "Group " + gidHex[:8]
		var proposedMembers []string
		if m.Kind == MsgKindGroup {
			var gp groupWirePayload
			if json.Unmarshal(m.Body, &gp) == nil {
				if gp.Title != "" {
					title = gp.Title
				}
				proposedMembers = gp.Members
				body = gp.Text
			} else {
				body = string(m.Body)
			}
		} else if m.Kind == MsgKindAttachment {
			var att Attachment
			if json.Unmarshal(m.Body, &att) == nil {
				attName = att.Filename
				attMime = att.MimeType
				attB64 = base64.StdEncoding.EncodeToString(att.Data)
				body = att.Filename
			}
		} else {
			body = string(m.Body)
		}

		// Never let untrusted incoming messages silently hijack an existing group's roster or title,
		// and drop messages from senders who are not members of an already-known group.
		existing, exists, _ := s.store.GetChat(chatID)
		if exists {
			isMember := false
			for _, mem := range existing.Members {
				if strings.EqualFold(mem, senderHex) {
					isMember = true
					break
				}
			}
			if !isMember {
				return
			}
		} else {
			seen := map[string]bool{s.myPubHex: true, senderHex: true}
			members := []string{s.myPubHex, senderHex}
			for _, raw := range proposedMembers {
				p, err := crypto.ParsePubKeyHex(raw)
				if err != nil {
					continue
				}
				h := hex.EncodeToString(p[:])
				if !seen[h] {
					seen[h] = true
					members = append(members, h)
				}
			}
			_ = s.store.UpsertChat(Chat{
				ChatID:  chatID,
				Kind:    ChatKindGroup,
				Title:   title,
				GroupID: gidHex,
				Members: members,
			})
		}
	} else {
		chatID = "direct:" + senderHex
		title := senderHex[:12] + "..."
		if c, ok, err := s.store.GetContact(senderHex); err == nil && ok && c.Alias != "" {
			title = c.Alias
		}
		_ = s.store.UpsertChat(Chat{
			ChatID:  chatID,
			Kind:    ChatKindDirect,
			Title:   title,
			PeerPub: senderHex,
			Members: []string{s.myPubHex, senderHex},
		})
		if m.Kind == MsgKindAttachment {
			var att Attachment
			if json.Unmarshal(m.Body, &att) == nil {
				attName = att.Filename
				attMime = att.MimeType
				attB64 = base64.StdEncoding.EncodeToString(att.Data)
				body = att.Filename
			}
		} else {
			body = string(m.Body)
		}
	}

	stored := StoredMessage{
		MsgID:          hex.EncodeToString(m.MsgID[:]),
		ChatID:         chatID,
		SenderPub:      senderHex,
		Direction:      MsgDirIn,
		Kind:           m.Kind,
		Body:           body,
		AttachmentName: attName,
		AttachmentMime: attMime,
		AttachmentB64:  attB64,
		Status:         MsgStatusDelivered,
		CreatedAt:      m.ReceivedAt.Unix(),
	}
	inserted, err := s.store.SaveMessage(stored)
	if err == nil && inserted && s.onIncoming != nil {
		s.onIncoming(stored)
	}
}
