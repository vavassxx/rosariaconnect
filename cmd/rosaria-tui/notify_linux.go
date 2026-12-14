//go:build linux

package main

import "os/exec"

func sendOSNotification(title, body string) {
	path, err := exec.LookPath("notify-send")
	if err != nil {
		return
	}
	go func() {
		_ = exec.Command(path, title, body).Run()
	}()
}
