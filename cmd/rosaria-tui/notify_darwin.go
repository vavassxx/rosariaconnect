//go:build darwin

package main

import (
	"fmt"
	"os/exec"
	"strings"
)

func escapeAppleScript(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func sendOSNotification(title, body string) {
	path, err := exec.LookPath("osascript")
	if err != nil {
		return
	}
	script := fmt.Sprintf(`display notification "%s" with title "%s"`, escapeAppleScript(body), escapeAppleScript(title))
	go func() {
		_ = exec.Command(path, "-e", script).Run()
	}()
}
