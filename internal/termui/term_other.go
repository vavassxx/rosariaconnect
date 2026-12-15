//go:build !linux && !darwin

package termui

import "errors"

// State is a no-op placeholder on unsupported platforms.
type State struct{}

// EnableRawMode is only supported on linux and darwin.
func EnableRawMode(int) (*State, error) {
	return nil, errors.New("termui: raw mode is supported on linux and darwin")
}

// Restore is a no-op on unsupported platforms.
func Restore(int, *State) {}

// Size returns default dimensions on unsupported platforms.
func Size() (int, int) { return 100, 32 }
