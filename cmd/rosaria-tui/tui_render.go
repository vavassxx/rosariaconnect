package main

import (
	"errors"
	"fmt"
	"math/big"
	"strings"
)

const (
	ansiAltScreenOn  = "\x1b[?1049h\x1b[?25l"
	ansiAltScreenOff = "\x1b[?25h\x1b[?1049l\x1b[0m"
	ansiClearHome    = "\x1b[2J\x1b[H"
	ansiReset        = "\x1b[0m"
	ansiBold         = "\x1b[1m"
	ansiDim          = "\x1b[2m"

	fgPrimary   = "\x1b[38;2;56;189;248m"  // #38BDF8
	fgText      = "\x1b[38;2;248;250;252m" // #F8FAFC
	fgSecondary = "\x1b[38;2;148;163;184m" // #94A3B8
	fgMuted     = "\x1b[38;2;100;116;139m" // #64748B
	fgBorder    = "\x1b[38;2;51;65;85m"    // #334155
	fgSuccess   = "\x1b[38;2;52;211;153m"  // #34D399
	fgWarning   = "\x1b[38;2;251;191;36m"  // #FBBF24
	fgDanger    = "\x1b[38;2;248;113;113m" // #F87171
	bgSurface   = "\x1b[48;2;17;24;39m"    // #111827
	bgFocus     = "\x1b[48;2;30;41;59m"    // #1E293B
)

var baseUnitRat = big.NewInt(1_000_000_000_000)

func formatRsria(base uint64) string {
	whole := base / 1_000_000_000_000
	frac := base % 1_000_000_000_000
	if frac == 0 {
		return fmt.Sprintf("%d RSRIA", whole)
	}
	s := fmt.Sprintf("%012d", frac)
	s = strings.TrimRight(s, "0")
	return fmt.Sprintf("%d.%s RSRIA", whole, s)
}

func parseRsria(input string) (uint64, error) {
	s := strings.TrimSpace(strings.ReplaceAll(input, ",", "."))
	if s == "" {
		return 0, errors.New("amount is empty")
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return 0, errors.New("invalid RSRIA amount")
	}
	r.Mul(r, new(big.Rat).SetInt(baseUnitRat))
	if !r.IsInt() {
		return 0, errors.New("precision exceeds 12 decimal places")
	}
	num := r.Num()
	if num.Sign() <= 0 || !num.IsUint64() {
		return 0, errors.New("amount out of range")
	}
	return num.Uint64(), nil
}

func padRight(s string, width int) string {
	r := []rune(s)
	if len(r) >= width {
		return string(r[:width])
	}
	return s + strings.Repeat(" ", width-len(r))
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max || max < 4 {
		return s
	}
	return string(r[:max-3]) + "..."
}

func drawBox(b *strings.Builder, width int, title string, lines []string) {
	if width < 20 {
		width = 20
	}
	inner := width - 2
	topTitle := ""
	if title != "" {
		topTitle = " " + title + " "
	}
	tLen := len([]rune(topTitle))
	rem := inner - tLen - 1
	if rem < 0 {
		rem = 0
	}
	b.WriteString(fgBorder + "╭─" + fgPrimary + ansiBold + topTitle + ansiReset + fgBorder + strings.Repeat("─", rem) + "╮" + ansiReset + "\r\n")
	for _, line := range lines {
		b.WriteString(fgBorder + "│" + bgSurface + " " + fgText + padRight(line, inner-2) + " " + ansiReset + fgBorder + "│" + ansiReset + "\r\n")
	}
	b.WriteString(fgBorder + "╰" + strings.Repeat("─", inner) + "╯" + ansiReset + "\r\n")
}

func renderField(label, val string, focused, masked bool, width int) string {
	disp := val
	if masked && len(val) > 0 {
		disp = strings.Repeat("•", len([]rune(val)))
	}
	if focused {
		disp += "█"
	}
	prefix := "  "
	if focused {
		prefix = "> "
	}
	maxVal := width - len([]rune(label)) - 8
	if maxVal < 12 {
		maxVal = 12
	}
	disp = truncate(disp, maxVal)
	line := fmt.Sprintf("%s%-16s %s", prefix, label+":", disp)
	if focused {
		return bgFocus + fgPrimary + padRight(line, width-4) + ansiReset + bgSurface
	}
	return fgSecondary + padRight(line, width-4)
}

func renderButton(label string, focused bool) string {
	if focused {
		return fgPrimary + ansiBold + "[ " + label + " ]" + ansiReset + bgSurface
	}
	return fgMuted + "[ " + label + " ]" + ansiReset + bgSurface
}
