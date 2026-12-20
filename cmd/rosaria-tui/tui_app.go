package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/vavassxx/rosariaconnect/internal/termui"
	"github.com/vavassxx/rosariaconnect/internal/types"
)

type tuiTab int

const (
	tabWallet tuiTab = iota
	tabChat
	tabNetwork
	tabAlerts
	tabSettings
)

type keyEvent int

const (
	keyNone keyEvent = iota
	keyUp
	keyDown
	keyTab
	keyEnter
	keyBackspace
	keyEsc
	keyCtrlC
	keyRune
)

type inputState struct {
	pass         string
	seed         string
	devnet       bool
	toAddr       string
	amount       string
	fee          string
	burnAmt      string
	burnMemo     string
	broadcast    bool
	relay        string
	chatTo       string
	chatMsg      string
	rpcURL       string
	rpcToken     string
	feeQuoteHint string
	lastTxResult string
	lastMineRes  string
	lastNodeRes  string
	lastDiscRes  string
}

type tuiApp struct {
	sockPath string
	status   StatusView
	alerts   []Notification
	inbox    []ChatItem
	tab      tuiTab
	focus    int
	editing  bool
	in       inputState
	flash    string
	flashErr bool
	quit     bool
}

func runTUI(sockPath string) error {
	fd := int(os.Stdin.Fd())
	old, err := termui.EnableRawMode(fd)
	if err != nil {
		return err
	}
	defer termui.Restore(fd, old)

	fmt.Print(ansiAltScreenOn)
	defer fmt.Print(ansiAltScreenOff)

	app := &tuiApp{
		sockPath: sockPath,
		in: inputState{
			devnet:    true,
			fee:       "auto",
			broadcast: true,
		},
	}
	app.refresh()

	keys := make(chan struct {
		k keyEvent
		r rune
	}, 32)
	go readKeys(keys)

	sigWinch := make(chan os.Signal, 2)
	signal.Notify(sigWinch, syscall.SIGWINCH)
	defer signal.Stop(sigWinch)

	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	app.render()
	for !app.quit {
		select {
		case ev := <-keys:
			app.handleKey(ev.k, ev.r)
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

func readKeys(out chan<- struct {
	k keyEvent
	r rune
}) {
	buf := make([]byte, 32)
	for {
		n, err := os.Stdin.Read(buf)
		if err != nil || n == 0 {
			return
		}
		b := buf[:n]
		if n == 1 {
			switch b[0] {
			case 3:
				out <- struct {
					k keyEvent
					r rune
				}{keyCtrlC, 0}
			case 9:
				out <- struct {
					k keyEvent
					r rune
				}{keyTab, 0}
			case 13, 10:
				out <- struct {
					k keyEvent
					r rune
				}{keyEnter, 0}
			case 27:
				out <- struct {
					k keyEvent
					r rune
				}{keyEsc, 0}
			case 127, 8:
				out <- struct {
					k keyEvent
					r rune
				}{keyBackspace, 0}
			default:
				r, _ := utf8.DecodeRune(b)
				if r >= 32 {
					out <- struct {
						k keyEvent
						r rune
					}{keyRune, r}
				}
			}
			continue
		}
		if b[0] == 27 && n >= 3 && b[1] == '[' {
			switch b[2] {
			case 'A':
				out <- struct {
					k keyEvent
					r rune
				}{keyUp, 0}
				continue
			case 'B':
				out <- struct {
					k keyEvent
					r rune
				}{keyDown, 0}
				continue
			}
		}
		for len(b) > 0 {
			r, sz := utf8.DecodeRune(b)
			if r >= 32 {
				out <- struct {
					k keyEvent
					r rune
				}{keyRune, r}
			}
			b = b[sz:]
		}
	}
}

func (a *tuiApp) refresh() {
	var st StatusView
	if err := CallDaemon(a.sockPath, "status", nil, &st); err != nil {
		a.setFlash("Daemon unreachable: "+err.Error(), true)
		return
	}
	a.status = st
	if a.in.rpcURL == "" {
		a.in.rpcURL = st.RPCURL
	}
	if a.in.rpcToken == "" {
		a.in.rpcToken = st.RPCToken
	}
	if a.in.relay == "" {
		a.in.relay = st.Relay
	}
	_ = CallDaemon(a.sockPath, "notifications", nil, &a.alerts)
	_ = CallDaemon(a.sockPath, "chat_inbox", nil, &a.inbox)
}

func (a *tuiApp) setFlash(msg string, isErr bool) {
	a.flash = msg
	a.flashErr = isErr
}

func (a *tuiApp) maxFocus() int {
	if !a.status.Unlocked {
		if a.status.HasWallet {
			return 6 // 0:unlockPass, 1:unlockBtn, 2:seed, 3:newPass, 4:devnetToggle, 5:genSeed, 6:initWallet
		}
		return 4 // 0:seed, 1:newPass, 2:devnetToggle, 3:genSeed, 4:initWallet
	}
	switch a.tab {
	case tabWallet:
		return 9 // 0:sync, 1:toAddr, 2:amt, 3:fee, 4:estFeeBtn, 5:broadcast, 6:sendBtn, 7:burnAmt, 8:burnMemo, 9:burnBtn
	case tabChat:
		return 4 // 0:relay, 1:chatTo, 2:chatMsg, 3:sendChat, 4:fetchChat
	case tabNetwork:
		return 3 // 0:mineOnce, 1:autoMineToggle, 2:checkNode, 3:discoverLAN
	case tabAlerts:
		return 0 // 0:markAllRead
	case tabSettings:
		return 6 // 0:proToggle, 1:rpcURL, 2:rpcToken, 3:saveRPC, 4:exportBackup, 5:lock, 6:stopDaemon
	}
	return 0
}

func (a *tuiApp) currentFieldPtr() *string {
	if !a.status.Unlocked {
		if a.status.HasWallet {
			switch a.focus {
			case 0:
				return &a.in.pass
			case 2:
				return &a.in.seed
			case 3:
				return &a.in.pass
			}
		} else {
			switch a.focus {
			case 0:
				return &a.in.seed
			case 1:
				return &a.in.pass
			}
		}
		return nil
	}
	switch a.tab {
	case tabWallet:
		switch a.focus {
		case 1:
			return &a.in.toAddr
		case 2:
			return &a.in.amount
		case 3:
			return &a.in.fee
		case 7:
			return &a.in.burnAmt
		case 8:
			return &a.in.burnMemo
		}
	case tabChat:
		switch a.focus {
		case 0:
			return &a.in.relay
		case 1:
			return &a.in.chatTo
		case 2:
			return &a.in.chatMsg
		}
	case tabSettings:
		switch a.focus {
		case 1:
			return &a.in.rpcURL
		case 2:
			return &a.in.rpcToken
		}
	}
	return nil
}

func (a *tuiApp) handleKey(k keyEvent, r rune) {
	if k == keyCtrlC {
		a.quit = true // detach cleanly; daemon stays alive
		return
	}
	if a.editing {
		ptr := a.currentFieldPtr()
		if ptr == nil {
			a.editing = false
			return
		}
		switch k {
		case keyEsc, keyEnter:
			a.editing = false
		case keyBackspace:
			runes := []rune(*ptr)
			if len(runes) > 0 {
				*ptr = string(runes[:len(runes)-1])
			}
		case keyRune:
			*ptr += string(r)
		}
		return
	}

	switch k {
	case keyEsc:
		a.flash = ""
	case keyUp:
		if a.focus > 0 {
			a.focus--
		}
	case keyDown, keyTab:
		if a.focus < a.maxFocus() {
			a.focus++
		} else {
			a.focus = 0
		}
	case keyEnter:
		if ptr := a.currentFieldPtr(); ptr != nil {
			a.editing = true
		} else {
			a.activate()
		}
	case keyRune:
		switch r {
		case 'q', 'Q':
			a.quit = true
		case '1':
			a.switchTab(tabWallet)
		case '2':
			a.switchTab(tabChat)
		case '3':
			a.switchTab(tabNetwork)
		case '4':
			a.switchTab(tabAlerts)
		case '5':
			a.switchTab(tabSettings)
		}
	}
}

func (a *tuiApp) switchTab(t tuiTab) {
	if !a.status.Unlocked {
		return
	}
	a.tab = t
	a.focus = 0
	a.editing = false
}

func (a *tuiApp) activate() {
	if !a.status.Unlocked {
		a.activateOnboarding()
		return
	}
	switch a.tab {
	case tabWallet:
		a.activateWallet()
	case tabChat:
		a.activateChat()
	case tabNetwork:
		a.activateNetwork()
	case tabAlerts:
		if err := CallDaemon(a.sockPath, "notifications_read", nil, &a.status); err != nil {
			a.setFlash(err.Error(), true)
		} else {
			a.refresh()
			a.setFlash("All alerts marked read", false)
		}
	case tabSettings:
		a.activateSettings()
	}
}

func (a *tuiApp) activateOnboarding() {
	genIdx, initIdx, toggleIdx := 3, 4, 2
	if a.status.HasWallet {
		if a.focus == 1 {
			if err := CallDaemon(a.sockPath, "unlock", map[string]string{"pass": a.in.pass}, &a.status); err != nil {
				a.setFlash(err.Error(), true)
				return
			}
			a.in.pass = ""
			a.focus = 0
			a.refresh()
			a.setFlash("Wallet unlocked", false)
			return
		}
		toggleIdx, genIdx, initIdx = 4, 5, 6
	}
	switch a.focus {
	case toggleIdx:
		a.in.devnet = !a.in.devnet
	case genIdx:
		var seed string
		if err := CallDaemon(a.sockPath, "gen_seed", nil, &seed); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.in.seed = seed
		a.setFlash("Generated 256-bit seed — back it up safely!", false)
	case initIdx:
		if err := CallDaemon(a.sockPath, "create_wallet", map[string]any{
			"seed":   a.in.seed,
			"pass":   a.in.pass,
			"devnet": a.in.devnet,
		}, &a.status); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.in.pass = ""
		a.in.seed = ""
		a.focus = 0
		a.refresh()
		a.setFlash("Wallet initialized", false)
	}
}

func parseFeeInput(raw string) (uint64, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || s == "auto" || s == "0" {
		return 0, nil
	}
	return strconv.ParseUint(s, 10, 64)
}

func (a *tuiApp) activateWallet() {
	switch a.focus {
	case 0:
		if err := CallDaemon(a.sockPath, "sync", nil, &a.status); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.setFlash("Synced wallet balance", false)
	case 4:
		amt, err := parseRsria(a.in.amount)
		if err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		var q struct {
			Inputs int    `json:"inputs"`
			Weight uint64 `json:"weight"`
			MinFee uint64 `json:"min_fee"`
			Fee    uint64 `json:"fee"`
		}
		if err := CallDaemon(a.sockPath, "estimate_fee", map[string]any{
			"kind":   "transfer",
			"to":     a.in.toAddr,
			"amount": amt,
		}, &q); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.in.feeQuoteHint = fmt.Sprintf("Min: %d base (%s) | Rec: %d | %d in, weight %d", q.MinFee, formatRsria(q.MinFee), q.Fee, q.Inputs, q.Weight)
		a.setFlash("Fee estimated: "+a.in.feeQuoteHint, false)
	case 5:
		a.in.broadcast = !a.in.broadcast
	case 6:
		amt, err := parseRsria(a.in.amount)
		if err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		fee, err := parseFeeInput(a.in.fee)
		if err != nil {
			a.setFlash("Invalid fee (enter 'auto' or base units)", true)
			return
		}
		var res map[string]string
		if err := CallDaemon(a.sockPath, "send_transfer", map[string]any{
			"to":        a.in.toAddr,
			"amount":    amt,
			"fee":       fee,
			"broadcast": a.in.broadcast,
		}, &res); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		if txid := res["txid"]; txid != "" {
			a.in.lastTxResult = fmt.Sprintf("Broadcast TXID: %s (fee=%s)", txid, res["fee"])
		} else {
			a.in.lastTxResult = fmt.Sprintf("Signed TX: %s (fee=%s)", truncate(res["tx_hex"], 36), res["fee"])
		}
		a.refresh()
		a.setFlash("Transfer completed", false)
	case 9:
		amt, err := parseRsria(a.in.burnAmt)
		if err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		fee, err := parseFeeInput(a.in.fee)
		if err != nil {
			a.setFlash("Invalid fee (enter 'auto' or base units)", true)
			return
		}
		var res map[string]string
		if err := CallDaemon(a.sockPath, "burn", map[string]any{
			"amount":    amt,
			"fee":       fee,
			"memo":      a.in.burnMemo,
			"broadcast": a.in.broadcast,
		}, &res); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.in.lastTxResult = fmt.Sprintf("Burn TX: %s (fee=%s)", truncate(res["txid"]+res["tx_hex"], 36), res["fee"])
		a.refresh()
		a.setFlash("Burn completed", false)
	}
}

func (a *tuiApp) activateChat() {
	_ = CallDaemon(a.sockPath, "set_config", map[string]any{"relay": a.in.relay}, &a.status)
	switch a.focus {
	case 3:
		var msgID string
		if err := CallDaemon(a.sockPath, "chat_send", map[string]string{
			"to":   a.in.chatTo,
			"text": a.in.chatMsg,
		}, &msgID); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.in.chatMsg = ""
		a.setFlash("Encrypted message sent: "+truncate(msgID, 16), false)
	case 4:
		var items []ChatItem
		if err := CallDaemon(a.sockPath, "chat_fetch", nil, &items); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.inbox = items
		a.setFlash(fmt.Sprintf("Fetched %d message(s)", len(items)), false)
	}
}

func (a *tuiApp) activateNetwork() {
	switch a.focus {
	case 0:
		a.setFlash("Mining block...", false)
		a.render()
		var res map[string]any
		if err := CallDaemon(a.sockPath, "mine_once", nil, &res); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.in.lastMineRes = fmt.Sprintf("Block #%.0f solved in %.0f ms", res["height"], res["elapsed_ms"])
		a.refresh()
		a.setFlash(a.in.lastMineRes, false)
	case 1:
		if err := CallDaemon(a.sockPath, "set_auto_mine", map[string]bool{"enabled": !a.status.AutoMine}, &a.status); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.setFlash("Background auto-mine updated", false)
	case 2:
		var info map[string]any
		if err := CallDaemon(a.sockPath, "node_info", nil, &info); err != nil {
			a.in.lastNodeRes = "Unreachable: " + err.Error()
			a.setFlash(err.Error(), true)
			return
		}
		a.in.lastNodeRes = fmt.Sprintf("API %s | Net %.0f | Tip #%.0f", info["api_version"], info["network_id"], info["tip_height"])
		a.setFlash("Connected to Core API node", false)
	case 3:
		a.setFlash("Scanning LAN for nodes...", false)
		a.render()
		var nodes []struct {
			RPCURL string `json:"rpc_url"`
			Host   string `json:"host"`
		}
		if err := CallDaemon(a.sockPath, "discover_nodes", map[string]int{"timeout_ms": 2500}, &nodes); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		if len(nodes) == 0 {
			a.in.lastDiscRes = "No LAN nodes found"
			a.setFlash("No LAN nodes found", false)
			return
		}
		a.in.lastDiscRes = fmt.Sprintf("Found %d node(s): %s", len(nodes), nodes[0].RPCURL)
		if nodes[0].RPCURL != "" {
			changed := nodes[0].RPCURL != a.in.rpcURL
			a.in.rpcURL = nodes[0].RPCURL
			cfg := map[string]any{"rpc_url": nodes[0].RPCURL}
			if changed {
				a.in.rpcToken = ""
				cfg["rpc_token"] = ""
			}
			_ = CallDaemon(a.sockPath, "set_config", cfg, &a.status)
		}
		a.setFlash(a.in.lastDiscRes, false)
	}
}

func (a *tuiApp) activateSettings() {
	switch a.focus {
	case 0:
		if err := CallDaemon(a.sockPath, "set_config", map[string]any{"pro_mode": !a.status.ProMode}, &a.status); err != nil {
			a.setFlash(err.Error(), true)
		}
	case 3:
		if err := CallDaemon(a.sockPath, "set_config", map[string]any{
			"rpc_url":   a.in.rpcURL,
			"rpc_token": a.in.rpcToken,
		}, &a.status); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.setFlash("Saved RPC configuration", false)
	case 4:
		var backup string
		if err := CallDaemon(a.sockPath, "export_backup", nil, &backup); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		dir := a.status.DataDir
		if dir == "" {
			dir = defaultDataDir()
		}
		outPath := filepath.Join(dir, "wallet-export.json")
		if err := os.WriteFile(outPath, []byte(backup), 0600); err != nil {
			a.setFlash(err.Error(), true)
			return
		}
		a.setFlash("Exported backup to "+outPath, false)
	case 5:
		_ = CallDaemon(a.sockPath, "lock", nil, &a.status)
		a.focus = 0
		a.setFlash("Wallet locked", false)
	case 6:
		_ = CallDaemon(a.sockPath, "shutdown", nil, nil)
		a.quit = true
	}
}

func (a *tuiApp) render() {
	w, _ := termui.Size()
	if w > 96 {
		w = 96
	}
	var b strings.Builder
	b.WriteString(ansiClearHome)

	netTag := "REGTEST"
	switch a.status.NetworkID {
	case types.NetworkTestnet:
		netTag = "DEVNET"
	case types.NetworkMainnet:
		netTag = "MAINNET"
	}
	bell := ""
	if a.status.UnreadAlerts > 0 {
		bell = fmt.Sprintf("  %s[!] %d%s", fgWarning, a.status.UnreadAlerts, ansiReset)
	}
	bgBadge := fmt.Sprintf("%s● BG pid=%d%s", fgSuccess, a.status.DaemonPID, ansiReset)
	b.WriteString(fmt.Sprintf("%s%sRosariaConnect%s  %s%s%s  %s%s\r\n",
		fgText, ansiBold, ansiReset, fgPrimary, netTag, ansiReset, bgBadge, bell))

	if a.status.Unlocked {
		tabs := []string{"1:Wallet", "2:Chat", "3:Network", "4:Alerts", "5:Settings"}
		var tb strings.Builder
		for i, t := range tabs {
			if tuiTab(i) == a.tab {
				tb.WriteString(fgPrimary + ansiBold + "[" + t + "]" + ansiReset + " ")
			} else {
				tb.WriteString(fgMuted + " " + t + "  " + ansiReset)
			}
		}
		b.WriteString(tb.String() + "\r\n\r\n")
		switch a.tab {
		case tabWallet:
			a.renderWallet(&b, w)
		case tabChat:
			a.renderChat(&b, w)
		case tabNetwork:
			a.renderNetwork(&b, w)
		case tabAlerts:
			a.renderAlerts(&b, w)
		case tabSettings:
			a.renderSettings(&b, w)
		}
	} else {
		b.WriteString("\r\n")
		a.renderOnboarding(&b, w)
	}

	if a.flash != "" {
		col := fgSuccess
		if a.flashErr {
			col = fgDanger
		}
		b.WriteString("\r\n" + col + "  " + truncate(a.flash, w-4) + ansiReset + "\r\n")
	}

	modeHelp := "Tab/↑↓:Move  Enter:Edit/Action  1-5:Tabs  q:Detach (keeps BG daemon)"
	if a.editing {
		modeHelp = "EDITING — Type text  Enter/Esc:Done  Backspace:Delete"
	}
	b.WriteString("\r\n" + fgMuted + "  " + truncate(modeHelp, w-4) + ansiReset)
	fmt.Print(b.String())
}

func (a *tuiApp) renderOnboarding(b *strings.Builder, w int) {
	if a.status.HasWallet {
		drawBox(b, w, "Unlock Wallet", []string{
			renderField("Passphrase", a.in.pass, a.focus == 0, true, w),
			"  " + renderButton("Unlock", a.focus == 1),
		})
		drawBox(b, w, "Create / Restore", []string{
			renderField("Seed Hex", a.in.seed, a.focus == 2, false, w),
			renderField("New Passphrase", a.in.pass, a.focus == 3, true, w),
			renderField("Network", boolStr(a.in.devnet, "Devnet (Argon2id)", "Regtest (SHA256d)"), a.focus == 4, false, w),
			"  " + renderButton("Generate Seed", a.focus == 5) + "  " + renderButton("Initialize", a.focus == 6),
		})
		return
	}
	drawBox(b, w, "Create or Restore Wallet", []string{
		renderField("Seed Hex", a.in.seed, a.focus == 0, false, w),
		renderField("New Passphrase", a.in.pass, a.focus == 1, true, w),
		renderField("Network", boolStr(a.in.devnet, "Devnet (Argon2id)", "Regtest (SHA256d)"), a.focus == 2, false, w),
		"  " + renderButton("Generate Seed", a.focus == 3) + "  " + renderButton("Initialize", a.focus == 4),
	})
}

func (a *tuiApp) renderWallet(b *strings.Builder, w int) {
	drawBox(b, w, "Balance & Address", []string{
		fmt.Sprintf("  Balance: %s  (%d UTXOs, Tip #%d)", formatRsria(a.status.Balance), a.status.UTXOCount, a.status.TipHeight),
		fmt.Sprintf("  Address: %s", truncate(a.status.Address, w-14)),
		"  " + renderButton("Sync Wallet", a.focus == 0),
	})
	sendLines := []string{
		renderField("Recipient Pub", a.in.toAddr, a.focus == 1, false, w),
		renderField("Amount RSRIA", a.in.amount, a.focus == 2, false, w),
		renderField("Fee (auto|base)", a.in.fee, a.focus == 3, false, w),
		"  " + renderButton("Estimate Min Fee", a.focus == 4),
	}
	if a.in.feeQuoteHint != "" {
		sendLines = append(sendLines, "  "+truncate(a.in.feeQuoteHint, w-6))
	}
	sendLines = append(sendLines,
		renderField("Broadcast", boolStr(a.in.broadcast, "Yes (Core API)", "No (Offline hex)"), a.focus == 5, false, w),
		"  "+renderButton("Send Transfer", a.focus == 6),
	)
	drawBox(b, w, "Send RSRIA", sendLines)

	burnLines := []string{
		renderField("Burn RSRIA", a.in.burnAmt, a.focus == 7, false, w),
		renderField("Memo", a.in.burnMemo, a.focus == 8, false, w),
		"  " + renderButton("Sign & Burn", a.focus == 9),
	}
	if a.in.lastTxResult != "" {
		burnLines = append(burnLines, "  Last: "+truncate(a.in.lastTxResult, w-10))
	}
	drawBox(b, w, "Burn RSRIA", burnLines)
}

func (a *tuiApp) renderChat(b *strings.Builder, w int) {
	drawBox(b, w, "E2EE Messenger", []string{
		fmt.Sprintf("  My Key: %s", truncate(a.status.MessengerPub, w-12)),
		renderField("Relay Addr", a.in.relay, a.focus == 0, false, w),
		renderField("To PubKey", a.in.chatTo, a.focus == 1, false, w),
		renderField("Message", a.in.chatMsg, a.focus == 2, false, w),
		"  " + renderButton("Send E2EE", a.focus == 3) + "  " + renderButton("Fetch Inbox", a.focus == 4),
	})
	lines := []string{}
	if len(a.inbox) == 0 {
		lines = append(lines, "  No messages in inbox.")
	} else {
		for i, m := range a.inbox {
			if i >= 5 {
				break
			}
			lines = append(lines, fmt.Sprintf("  [%s] %s", truncate(m.SenderPub, 12), truncate(m.Text, w-20)))
		}
	}
	drawBox(b, w, "Inbox", lines)
}

func (a *tuiApp) renderNetwork(b *strings.Builder, w int) {
	mineLines := []string{
		fmt.Sprintf("  Tip Height: #%d  |  Background Auto-Mine: %s", a.status.TipHeight, boolStr(a.status.AutoMine, "ON", "OFF")),
		"  " + renderButton("Mine Next Block", a.focus == 0) + "  " + renderButton("Toggle Auto-Mine", a.focus == 1),
	}
	if a.in.lastMineRes != "" {
		mineLines = append(mineLines, "  "+a.in.lastMineRes)
	}
	drawBox(b, w, "CPU Mining", mineLines)

	nodeLines := []string{
		fmt.Sprintf("  Core API: %s", a.status.RPCURL),
		"  " + renderButton("Check Node Info", a.focus == 2) + "  " + renderButton("Discover LAN Nodes", a.focus == 3),
	}
	if a.in.lastNodeRes != "" {
		nodeLines = append(nodeLines, "  "+a.in.lastNodeRes)
	}
	if a.in.lastDiscRes != "" {
		nodeLines = append(nodeLines, "  "+a.in.lastDiscRes)
	}
	drawBox(b, w, "Remote Node", nodeLines)
}

func (a *tuiApp) renderAlerts(b *strings.Builder, w int) {
	lines := []string{"  " + renderButton("Mark All Read", a.focus == 0)}
	if len(a.alerts) == 0 {
		lines = append(lines, "  No notifications yet.")
	} else {
		for i, n := range a.alerts {
			if i >= 8 {
				break
			}
			tag := "  "
			if n.Unread {
				tag = "* "
			}
			lines = append(lines, fmt.Sprintf("%s[%s] %s: %s", tag, n.Time, n.Title, truncate(n.Body, w-26)))
		}
	}
	drawBox(b, w, "Notification Center", lines)
}

func (a *tuiApp) renderSettings(b *strings.Builder, w int) {
	drawBox(b, w, "Preferences & Background Daemon", []string{
		renderField("Pro Mode", boolStr(a.status.ProMode, "Enabled", "Disabled"), a.focus == 0, false, w),
		renderField("RPC Endpoint", a.in.rpcURL, a.focus == 1, false, w),
		renderField("RPC Token", a.in.rpcToken, a.focus == 2, true, w),
		"  " + renderButton("Save RPC", a.focus == 3) + "  " + renderButton("Export Backup", a.focus == 4),
		"  " + renderButton("Lock Wallet", a.focus == 5) + "  " + renderButton("Stop BG Daemon", a.focus == 6),
		fmt.Sprintf("  Daemon PID: %d  |  Uptime: %ds", a.status.DaemonPID, a.status.UptimeSeconds),
	})
}

func boolStr(v bool, t, f string) string {
	if v {
		return t
	}
	return f
}
