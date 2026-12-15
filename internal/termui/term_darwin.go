//go:build darwin

package termui

import (
	"os"

	"golang.org/x/sys/unix"
)

// State stores saved terminal attributes for restoration on exit.
type State struct {
	termios unix.Termios
}

// EnableRawMode switches fd to raw mode and returns the prior state.
func EnableRawMode(fd int) (*State, error) {
	old, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	if err != nil {
		return nil, err
	}
	raw := *old
	raw.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
	raw.Oflag &^= unix.OPOST
	raw.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
	raw.Cflag &^= unix.CSIZE | unix.PARENB
	raw.Cflag |= unix.CS8
	raw.Cc[unix.VMIN] = 1
	raw.Cc[unix.VTIME] = 0
	if err := unix.IoctlSetTermios(fd, unix.TIOCSETA, &raw); err != nil {
		return nil, err
	}
	return &State{termios: *old}, nil
}

// Restore restores terminal attributes saved by EnableRawMode.
func Restore(fd int, st *State) {
	if st != nil {
		_ = unix.IoctlSetTermios(fd, unix.TIOCSETA, &st.termios)
	}
}

// Size returns the current terminal width and height.
func Size() (int, int) {
	ws, err := unix.IoctlGetWinsize(int(os.Stdout.Fd()), unix.TIOCGWINSZ)
	if err != nil || ws.Col == 0 || ws.Row == 0 {
		return 100, 32
	}
	return int(ws.Col), int(ws.Row)
}
