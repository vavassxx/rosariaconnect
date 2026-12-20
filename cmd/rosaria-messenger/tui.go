package main

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/vavassxx/rosariaconnect/internal/messenger"
	"github.com/vavassxx/rosariaconnect/internal/termui"
)

type msgTUI struct {
	sockPath string
	status   MessengerStatus
	chats    []messenger.Chat
	contacts []messenger.Contact
	relays   []messenger.RelayEntry
	messages []messenger.StoredMessage

	selChat int
	mode    string // "chat", "new_chat", "new_group", "add_relay"
	input   string
	aux     string
	step    int
	flash   string
	isErr   bool
	quit    bool
}

func runMessengerTUI(sockPath string) error {
	fd := int(os.Stdin.Fd())
	old, err := termui.EnableRawMode(fd)
	if err != nil {
		return err
	}
	defer termui.Restore(fd, old)

	fmt.Print("\x1b[?1049h\x1b[?25l")
	defer fmt.Print("\x1b[?25h\x1b[?1049l\x1b[0m")

	app := &msgTUI{sockPath: sockPath, mode: "chat"}
	app.refresh()

	keys := make(chan []byte, 32)
	go func() {
		buf := make([]byte, 32)
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil || n == 0 {
				return
			}
			cp := make([]byte, n)
			copy(cp, buf[:n])
			keys <- cp
		}
	}()

	sigWinch := make(chan os.Signal, 2)
	signal.Notify(sigWinch, syscall.SIGWINCH)
	defer signal.Stop(sigWinch)

	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()

	app.render()
	for !app.quit {
		select {
		case b := <-keys:
			app.handleKey(b)
			if !app.quit {
				app.render()
			}
		case <-sigWinch:
			app.render()
		case <-ticker.C:
			app.refresh()
			app.render()
		}
	}
	return nil
}

func (a *msgTUI) setFlash(msg string, isErr bool) {
	a.flash = msg
	a.isErr = isErr
}

func (a *msgTUI) refresh() {
	_ = CallDaemon(a.sockPath, "status", nil, &a.status)
	_ = CallDaemon(a.sockPath, "list_chats", nil, &a.chats)
	_ = CallDaemon(a.sockPath, "list_contacts", nil, &a.contacts)
	_ = CallDaemon(a.sockPath, "list_relays", nil, &a.relays)
	if a.selChat >= len(a.chats) {
		a.selChat = len(a.chats) - 1
	}
	if a.selChat < 0 {
		a.selChat = 0
	}
	if len(a.chats) > 0 {
		ch := a.chats[a.selChat]
		_ = CallDaemon(a.sockPath, "list_messages", map[string]any{"chat_id": ch.ChatID, "limit": 40}, &a.messages)
		if ch.UnreadCount > 0 {
			_ = CallDaemon(a.sockPath, "mark_read", map[string]string{"chat_id": ch.ChatID}, nil)
		}
	} else {
		a.messages = nil
	}
}

func (a *msgTUI) handleKey(b []byte) {
	if len(b) == 1 && b[0] == 3 { // Ctrl+C
		a.quit = true
		return
	}
	// Up / Down arrows switch chats when input buffer is empty in chat mode.
	if len(b) >= 3 && b[0] == 27 && b[1] == '[' {
		if b[2] == 'A' && a.mode == "chat" && a.selChat > 0 {
			a.selChat--
			a.refresh()
			return
		}
		if b[2] == 'B' && a.mode == "chat" && a.selChat+1 < len(a.chats) {
			a.selChat++
			a.refresh()
			return
		}
		return
	}
	if len(b) == 1 {
		switch b[0] {
		case 27: // Esc
			a.mode = "chat"
			a.input = ""
			a.aux = ""
			a.step = 0
			a.flash = ""
			return
		case 127, 8: // Backspace
			runes := []rune(a.input)
			if len(runes) > 0 {
				a.input = string(runes[:len(runes)-1])
			}
			return
		case 13, 10: // Enter
			a.submit()
			return
		case 14: // Ctrl+N: new direct chat
			a.mode, a.input, a.aux, a.step = "new_chat", "", "", 0
			a.setFlash("New chat: enter recipient Messenger PubKey (66 hex)", false)
			return
		case 7: // Ctrl+G: new group chat
			a.mode, a.input, a.aux, a.step = "new_group", "", "", 0
			a.setFlash("New group: enter group title", false)
			return
		case 18: // Ctrl+R: add relay
			a.mode, a.input, a.aux, a.step = "add_relay", "", "", 0
			a.setFlash("Add relay: enter relay multiaddr (/ip4/.../p2p/...)", false)
			return
		case 12: // Ctrl+L: link wallet daemon
			if err := CallDaemon(a.sockPath, "link_wallet", nil, &a.status); err != nil {
				a.setFlash(err.Error(), true)
			} else {
				a.setFlash("Linked to Rosaria Wallet daemon!", false)
				a.refresh()
			}
			return
		case 19: // Ctrl+S: sync relays
			var res map[string]int
			if err := CallDaemon(a.sockPath, "sync_relays", nil, &res); err != nil {
				a.setFlash(err.Error(), true)
			} else {
				a.setFlash(fmt.Sprintf("Synced relays (%d new message(s))", res["fetched"]), false)
				a.refresh()
			}
			return
		}
	}
	for len(b) > 0 {
		r, sz := utf8.DecodeRune(b)
		if r >= 32 {
			a.input += string(r)
		}
		b = b[sz:]
	}
}

func (a *msgTUI) submit() {
	val := strings.TrimSpace(a.input)
	a.input = ""
	switch a.mode {
	case "chat":
		if val == "/quit" {
			a.quit = true
			return
		}
		if len(a.chats) == 0 {
			a.setFlash("No active chat — press Ctrl+N to start one", true)
			return
		}
		if val == "" {
			return
		}
		ch := a.chats[a.selChat]
		if err := CallDaemon(a.sockPath, "send_text", map[string]string{
			"chat_id": ch.ChatID,
			"text":    val,
		}, nil); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.refresh()
		a.setFlash("Sent E2EE message", false)

	case "new_chat":
		if a.step == 0 {
			a.aux = val
			a.step = 1
			a.setFlash("Enter contact alias (optional, press Enter):", false)
			return
		}
		if err := CallDaemon(a.sockPath, "open_direct", map[string]string{
			"peer_pub": a.aux,
			"alias":    val,
		}, nil); err != nil {
			a.setFlash(err.Error(), true)
		} else {
			a.setFlash("Direct chat opened", false)
			a.refresh()
		}
		a.mode, a.aux, a.step = "chat", "", 0

	case "new_group":
		if a.step == 0 {
			a.aux = val
			a.step = 1
			a.setFlash("Enter comma-separated member pubkeys:", false)
			return
		}
		var members []string
		for _, p := range strings.Split(val, ",") {
			if t := strings.TrimSpace(p); t != "" {
				members = append(members, t)
			}
		}
		if err := CallDaemon(a.sockPath, "create_group", map[string]any{
			"title":   a.aux,
			"members": members,
		}, nil); err != nil {
			a.setFlash(err.Error(), true)
		} else {
			a.setFlash("Group created", false)
			a.refresh()
		}
		a.mode, a.aux, a.step = "chat", "", 0

	case "add_relay":
		if val != "" {
			if err := CallDaemon(a.sockPath, "add_relay", map[string]any{
				"maddr":      val,
				"label":      "user-relay",
				"is_default": true,
			}, nil); err != nil {
				a.setFlash(err.Error(), true)
			} else {
				a.setFlash("Relay saved", false)
				a.refresh()
			}
		}
		a.mode = "chat"
	}
}

func (a *msgTUI) render() {
	w, h := termui.Size()
	if w < 60 {
		w = 60
	}
	if h < 18 {
		h = 18
	}
	leftW := 28
	if w > 110 {
		leftW = 34
	}
	rightW := w - leftW - 3
	bodyRows := h - 7

	var b strings.Builder
	b.WriteString("\x1b[2J\x1b[H")

	linkTag := "Standalone"
	if a.status.LinkedWallet {
		linkTag = "Wallet Linked"
	}
	pubShort := a.status.PubKey
	if len(pubShort) > 16 {
		pubShort = pubShort[:16] + "..."
	}
	b.WriteString(fmt.Sprintf("\x1b[1;36mRosaria Messenger\x1b[0m  [%s]  Key: %s  Relays: %d\r\n", linkTag, pubShort, len(a.relays)))
	b.WriteString(strings.Repeat("─", w) + "\r\n")

	// Prepare left pane (chats) and right pane (messages).
	leftLines := make([]string, bodyRows)
	leftLines[0] = " CHATS (↑/↓)"
	for i := 1; i < bodyRows; i++ {
		idx := i - 1
		if idx < len(a.chats) {
			c := a.chats[idx]
			prefix := "  "
			if idx == a.selChat {
				prefix = "> "
			}
			tag := ""
			if c.Kind == messenger.ChatKindGroup {
				tag = "#"
			}
			unread := ""
			if c.UnreadCount > 0 {
				unread = fmt.Sprintf(" (%d)", c.UnreadCount)
			}
			leftLines[i] = fitWidth(prefix+tag+c.Title+unread, leftW)
		}
	}

	rightLines := make([]string, bodyRows)
	if len(a.chats) > 0 && a.selChat < len(a.chats) {
		ch := a.chats[a.selChat]
		rightLines[0] = fitWidth(fmt.Sprintf(" %s [%s]", ch.Title, ch.Kind), rightW)
		start := 0
		avail := bodyRows - 1
		if len(a.messages) > avail {
			start = len(a.messages) - avail
		}
		row := 1
		for i := start; i < len(a.messages) && row < bodyRows; i++ {
			m := a.messages[i]
			ts := time.Unix(m.CreatedAt, 0).Format("15:04")
			who := "them"
			if m.Direction == messenger.MsgDirOut {
				who = "you"
			} else if len(m.SenderPub) >= 8 {
				who = m.SenderPub[:8]
			}
			txt := m.Body
			if m.AttachmentName != "" {
				txt = "[file: " + m.AttachmentName + "]"
			}
			rightLines[row] = fitWidth(fmt.Sprintf("[%s %s] %s", ts, who, txt), rightW)
			row++
		}
	} else {
		rightLines[0] = " No chats yet. Press Ctrl+N to start a direct chat or Ctrl+G for a group."
	}

	for i := 0; i < bodyRows; i++ {
		b.WriteString(padRight(leftLines[i], leftW) + " │ " + rightLines[i] + "\r\n")
	}
	b.WriteString(strings.Repeat("─", w) + "\r\n")

	prompt := "Message"
	switch a.mode {
	case "new_chat":
		if a.step == 0 {
			prompt = "Peer PubKey"
		} else {
			prompt = "Alias"
		}
	case "new_group":
		if a.step == 0 {
			prompt = "Group Title"
		} else {
			prompt = "Members CSV"
		}
	case "add_relay":
		prompt = "Relay Maddr"
	}
	b.WriteString(fmt.Sprintf("%s > %s_\r\n", prompt, fitWidth(a.input, w-len(prompt)-6)))
	if a.flash != "" {
		col := "\x1b[32m"
		if a.isErr {
			col = "\x1b[31m"
		}
		b.WriteString(col + fitWidth(a.flash, w) + "\x1b[0m\r\n")
	} else {
		b.WriteString("\r\n")
	}
	b.WriteString("\x1b[90mCtrl+N:Chat  Ctrl+G:Group  Ctrl+R:Relay  Ctrl+S:Sync  Ctrl+L:Link Wallet  Ctrl+C:Detach\x1b[0m")
	fmt.Print(b.String())
}

func fitWidth(s string, max int) string {
	if max <= 3 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}

func padRight(s string, width int) string {
	r := []rune(s)
	if len(r) >= width {
		return string(r[:width])
	}
	return s + strings.Repeat(" ", width-len(r))
}
