package messenger

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

const (
	ChatKindDirect = "direct"
	ChatKindGroup  = "group"

	MsgDirIn  = "in"
	MsgDirOut = "out"

	MsgStatusSending   = "sending"
	MsgStatusSent      = "sent"
	MsgStatusDelivered = "delivered"
	MsgStatusFailed    = "failed"
)

// Contact represents a user address book entry for E2EE messaging and optional RSRIA payments.
type Contact struct {
	PubKey     string `json:"pubkey"`
	Alias      string `json:"alias"`
	WalletAddr string `json:"wallet_addr,omitempty"`
	Note       string `json:"note,omitempty"`
	RelayAddr  string `json:"relay_addr,omitempty"`
	AddedAt    int64  `json:"added_at"`
	Blocked    bool   `json:"blocked,omitempty"`
}

// Chat represents either a 1-to-1 direct conversation or an E2EE group chat.
type Chat struct {
	ChatID         string   `json:"chat_id"`
	Kind           string   `json:"kind"` // "direct" or "group"
	Title          string   `json:"title"`
	PeerPub        string   `json:"peer_pub,omitempty"`
	GroupID        string   `json:"group_id,omitempty"`
	Members        []string `json:"members,omitempty"`
	LastMsgPreview string   `json:"last_msg_preview"`
	LastMsgAt      int64    `json:"last_msg_at"`
	UnreadCount    int      `json:"unread_count"`
	Pinned         bool     `json:"pinned,omitempty"`
	Muted          bool     `json:"muted,omitempty"`
}

// StoredMessage represents a persisted E2EE message in a chat timeline.
type StoredMessage struct {
	MsgID          string `json:"msg_id"`
	ChatID         string `json:"chat_id"`
	SenderPub      string `json:"sender_pub"`
	Direction      string `json:"direction"` // "in" or "out"
	Kind           uint8  `json:"kind"`
	Body           string `json:"body"`
	AttachmentName string `json:"attachment_name,omitempty"`
	AttachmentMime string `json:"attachment_mime,omitempty"`
	AttachmentB64  string `json:"attachment_b64,omitempty"`
	Status         string `json:"status"`
	CreatedAt      int64  `json:"created_at"`
}

// RelayEntry stores a user-selected store-and-forward relay multiaddr.
type RelayEntry struct {
	Maddr     string `json:"maddr"`
	Label     string `json:"label"`
	IsDefault bool   `json:"is_default"`
	LastOKAt  int64  `json:"last_ok_at,omitempty"`
}

// Store persists contacts, direct/group chats, message histories, and relays in SQLite.
type Store struct {
	mu     sync.Mutex
	db     *sql.DB
	closed bool
}

// OpenStore opens or creates the messenger SQLite database at dbPath with WAL durability.
func OpenStore(dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		return nil, errors.New("messenger store: dbPath is required")
	}
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	pragmas := []string{
		`PRAGMA journal_mode = WAL`,
		`PRAGMA synchronous = FULL`,
		`PRAGMA foreign_keys = ON`,
		`PRAGMA busy_timeout = 5000`,
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("messenger store pragma: %w", err)
		}
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.db == nil {
		return nil
	}
	s.closed = true
	return s.db.Close()
}

func (s *Store) migrate() error {
	schema := `
CREATE TABLE IF NOT EXISTS contacts (
	pubkey      TEXT PRIMARY KEY,
	alias       TEXT NOT NULL DEFAULT '',
	wallet_addr TEXT NOT NULL DEFAULT '',
	note        TEXT NOT NULL DEFAULT '',
	relay_addr  TEXT NOT NULL DEFAULT '',
	added_at    INTEGER NOT NULL,
	blocked     INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS chats (
	chat_id          TEXT PRIMARY KEY,
	kind             TEXT NOT NULL,
	title            TEXT NOT NULL DEFAULT '',
	peer_pub         TEXT NOT NULL DEFAULT '',
	group_id         TEXT NOT NULL DEFAULT '',
	members_json     TEXT NOT NULL DEFAULT '[]',
	last_msg_preview TEXT NOT NULL DEFAULT '',
	last_msg_at      INTEGER NOT NULL DEFAULT 0,
	unread_count     INTEGER NOT NULL DEFAULT 0,
	pinned           INTEGER NOT NULL DEFAULT 0,
	muted            INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS messages (
	msg_id          TEXT PRIMARY KEY,
	chat_id         TEXT NOT NULL,
	sender_pub      TEXT NOT NULL,
	direction       TEXT NOT NULL,
	kind            INTEGER NOT NULL,
	body            TEXT NOT NULL DEFAULT '',
	attachment_name TEXT NOT NULL DEFAULT '',
	attachment_mime TEXT NOT NULL DEFAULT '',
	attachment_b64  TEXT NOT NULL DEFAULT '',
	status          TEXT NOT NULL DEFAULT 'sent',
	created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_chat_time ON messages(chat_id, created_at DESC);
CREATE TABLE IF NOT EXISTS relays (
	maddr      TEXT PRIMARY KEY,
	label      TEXT NOT NULL DEFAULT '',
	is_default INTEGER NOT NULL DEFAULT 0,
	last_ok_at INTEGER NOT NULL DEFAULT 0
);`
	_, err := s.db.Exec(schema)
	return err
}

func (s *Store) UpsertContact(c Contact) error {
	c.PubKey = strings.ToLower(strings.TrimSpace(c.PubKey))
	if c.PubKey == "" {
		return errors.New("messenger store: contact pubkey is required")
	}
	if c.AddedAt == 0 {
		c.AddedAt = time.Now().Unix()
	}
	blocked := 0
	if c.Blocked {
		blocked = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO contacts (pubkey, alias, wallet_addr, note, relay_addr, added_at, blocked)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(pubkey) DO UPDATE SET
		   alias=excluded.alias,
		   wallet_addr=excluded.wallet_addr,
		   note=excluded.note,
		   relay_addr=excluded.relay_addr,
		   blocked=excluded.blocked`,
		c.PubKey, strings.TrimSpace(c.Alias), strings.TrimSpace(c.WalletAddr),
		strings.TrimSpace(c.Note), strings.TrimSpace(c.RelayAddr), c.AddedAt, blocked,
	)
	if err == nil && strings.TrimSpace(c.Alias) != "" {
		// Keep direct chat title synced with contact alias.
		_, _ = s.db.Exec(`UPDATE chats SET title = ? WHERE chat_id = ?`, strings.TrimSpace(c.Alias), "direct:"+c.PubKey)
	}
	return err
}

func (s *Store) GetContact(pubHex string) (Contact, bool, error) {
	pubHex = strings.ToLower(strings.TrimSpace(pubHex))
	s.mu.Lock()
	defer s.mu.Unlock()
	var c Contact
	var blocked int
	err := s.db.QueryRow(
		`SELECT pubkey, alias, wallet_addr, note, relay_addr, added_at, blocked FROM contacts WHERE pubkey = ?`, pubHex,
	).Scan(&c.PubKey, &c.Alias, &c.WalletAddr, &c.Note, &c.RelayAddr, &c.AddedAt, &blocked)
	if errors.Is(err, sql.ErrNoRows) {
		return Contact{}, false, nil
	}
	if err != nil {
		return Contact{}, false, err
	}
	c.Blocked = blocked != 0
	return c, true, nil
}

func (s *Store) ListContacts() ([]Contact, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT pubkey, alias, wallet_addr, note, relay_addr, added_at, blocked FROM contacts ORDER BY LOWER(alias), pubkey`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Contact
	for rows.Next() {
		var c Contact
		var blocked int
		if err := rows.Scan(&c.PubKey, &c.Alias, &c.WalletAddr, &c.Note, &c.RelayAddr, &c.AddedAt, &blocked); err != nil {
			return nil, err
		}
		c.Blocked = blocked != 0
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) DeleteContact(pubHex string) error {
	pubHex = strings.ToLower(strings.TrimSpace(pubHex))
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM contacts WHERE pubkey = ?`, pubHex)
	return err
}

func (s *Store) UpsertChat(ch Chat) error {
	membersJSON, _ := json.Marshal(ch.Members)
	pinned, muted := 0, 0
	if ch.Pinned {
		pinned = 1
	}
	if ch.Muted {
		muted = 1
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO chats (chat_id, kind, title, peer_pub, group_id, members_json, last_msg_preview, last_msg_at, unread_count, pinned, muted)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(chat_id) DO UPDATE SET
		   title = CASE WHEN excluded.title != '' THEN excluded.title ELSE chats.title END,
		   members_json = CASE WHEN excluded.members_json != '[]' THEN excluded.members_json ELSE chats.members_json END`,
		ch.ChatID, ch.Kind, ch.Title, strings.ToLower(ch.PeerPub), strings.ToLower(ch.GroupID),
		string(membersJSON), ch.LastMsgPreview, ch.LastMsgAt, ch.UnreadCount, pinned, muted,
	)
	return err
}

func (s *Store) GetChat(chatID string) (Chat, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ch Chat
	var membersRaw string
	var pinned, muted int
	err := s.db.QueryRow(
		`SELECT chat_id, kind, title, peer_pub, group_id, members_json, last_msg_preview, last_msg_at, unread_count, pinned, muted
		 FROM chats WHERE chat_id = ?`, chatID,
	).Scan(&ch.ChatID, &ch.Kind, &ch.Title, &ch.PeerPub, &ch.GroupID, &membersRaw, &ch.LastMsgPreview, &ch.LastMsgAt, &ch.UnreadCount, &pinned, &muted)
	if errors.Is(err, sql.ErrNoRows) {
		return Chat{}, false, nil
	}
	if err != nil {
		return Chat{}, false, err
	}
	_ = json.Unmarshal([]byte(membersRaw), &ch.Members)
	ch.Pinned = pinned != 0
	ch.Muted = muted != 0
	return ch, true, nil
}

func (s *Store) ListChats() ([]Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(
		`SELECT chat_id, kind, title, peer_pub, group_id, members_json, last_msg_preview, last_msg_at, unread_count, pinned, muted
		 FROM chats ORDER BY pinned DESC, last_msg_at DESC, chat_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Chat
	for rows.Next() {
		var ch Chat
		var membersRaw string
		var pinned, muted int
		if err := rows.Scan(&ch.ChatID, &ch.Kind, &ch.Title, &ch.PeerPub, &ch.GroupID, &membersRaw, &ch.LastMsgPreview, &ch.LastMsgAt, &ch.UnreadCount, &pinned, &muted); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(membersRaw), &ch.Members)
		ch.Pinned = pinned != 0
		ch.Muted = muted != 0
		out = append(out, ch)
	}
	return out, rows.Err()
}

func (s *Store) MarkChatRead(chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE chats SET unread_count = 0 WHERE chat_id = ?`, chatID)
	return err
}

func (s *Store) DeleteChat(chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM messages WHERE chat_id = ?`, chatID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chats WHERE chat_id = ?`, chatID); err != nil {
		return err
	}
	return tx.Commit()
}

// SaveMessage inserts msg (ignoring duplicates by msg_id) and updates chat preview/unread counters.
func (s *Store) SaveMessage(msg StoredMessage) (inserted bool, err error) {
	if msg.CreatedAt == 0 {
		msg.CreatedAt = time.Now().Unix()
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.Exec(
		`INSERT OR IGNORE INTO messages (msg_id, chat_id, sender_pub, direction, kind, body, attachment_name, attachment_mime, attachment_b64, status, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.MsgID, msg.ChatID, strings.ToLower(msg.SenderPub), msg.Direction, msg.Kind,
		msg.Body, msg.AttachmentName, msg.AttachmentMime, msg.AttachmentB64, msg.Status, msg.CreatedAt,
	)
	if err != nil {
		return false, err
	}
	affected, _ := res.RowsAffected()
	if affected == 0 {
		return false, tx.Commit()
	}

	preview := msg.Body
	if msg.AttachmentName != "" {
		preview = "[file] " + msg.AttachmentName
	}
	if len([]rune(preview)) > 80 {
		preview = string([]rune(preview)[:77]) + "..."
	}
	unreadDelta := 0
	if msg.Direction == MsgDirIn {
		unreadDelta = 1
	}
	if _, err := tx.Exec(
		`UPDATE chats SET last_msg_preview = ?, last_msg_at = CASE WHEN ? >= last_msg_at THEN ? ELSE last_msg_at END, unread_count = unread_count + ? WHERE chat_id = ?`,
		preview, msg.CreatedAt, msg.CreatedAt, unreadDelta, msg.ChatID,
	); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func (s *Store) UpdateMessageStatus(msgID, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE messages SET status = ? WHERE msg_id = ?`, status, msgID)
	return err
}

// ListMessages returns messages in chatID ordered chronologically (oldest first, up to limit most recent).
func (s *Store) ListMessages(chatID string, limit int) ([]StoredMessage, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(
		`SELECT msg_id, chat_id, sender_pub, direction, kind, body, attachment_name, attachment_mime, attachment_b64, status, created_at
		 FROM messages WHERE chat_id = ? ORDER BY created_at DESC, rowid DESC LIMIT ?`,
		chatID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var rev []StoredMessage
	for rows.Next() {
		var m StoredMessage
		if err := rows.Scan(&m.MsgID, &m.ChatID, &m.SenderPub, &m.Direction, &m.Kind, &m.Body, &m.AttachmentName, &m.AttachmentMime, &m.AttachmentB64, &m.Status, &m.CreatedAt); err != nil {
			return nil, err
		}
		rev = append(rev, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev, nil
}

func (s *Store) AddRelay(maddr, label string, isDefault bool) error {
	maddr = strings.TrimSpace(maddr)
	if maddr == "" {
		return errors.New("messenger store: relay multiaddr is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if isDefault {
		_, _ = tx.Exec(`UPDATE relays SET is_default = 0`)
	}
	def := 0
	if isDefault {
		def = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO relays (maddr, label, is_default, last_ok_at) VALUES (?, ?, ?, 0)
		 ON CONFLICT(maddr) DO UPDATE SET label=excluded.label, is_default=excluded.is_default`,
		maddr, strings.TrimSpace(label), def,
	); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) MarkRelayOK(maddr string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.db.Exec(`UPDATE relays SET last_ok_at = ? WHERE maddr = ?`, time.Now().Unix(), strings.TrimSpace(maddr))
}

func (s *Store) RemoveRelay(maddr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM relays WHERE maddr = ?`, strings.TrimSpace(maddr))
	return err
}

func (s *Store) ListRelays() ([]RelayEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT maddr, label, is_default, last_ok_at FROM relays ORDER BY is_default DESC, last_ok_at DESC, maddr ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RelayEntry
	for rows.Next() {
		var r RelayEntry
		var def int
		if err := rows.Scan(&r.Maddr, &r.Label, &def, &r.LastOKAt); err != nil {
			return nil, err
		}
		r.IsDefault = def != 0
		out = append(out, r)
	}
	return out, rows.Err()
}
