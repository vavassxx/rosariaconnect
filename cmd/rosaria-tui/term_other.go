//go:build !linux && !darwin

package main

import "errors"

type termState struct{}

func enableRawMode(int) (*termState, error) {
	return nil, errors.New("TUI raw mode is supported on linux and darwin")
}

func restoreTerm(int, *termState) {}

func termSize() (int, int) { return 100, 32 }
