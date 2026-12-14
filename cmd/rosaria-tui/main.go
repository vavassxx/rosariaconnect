// Command rosaria-tui is the RosariaConnect background-capable TUI client for Linux and macOS.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

func ensureDaemon(dataDir, sockPath string) error {
	var st StatusView
	if CallDaemon(sockPath, "status", nil, &st) == nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(dataDir, "tui-daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--daemon", "--data-dir", dataDir, "--sock", sockPath)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return err
	}
	_ = logFile.Close()
	_ = cmd.Process.Release()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if CallDaemon(sockPath, "status", nil, &st) == nil {
			return nil
		}
		time.Sleep(40 * time.Millisecond)
	}
	return fmt.Errorf("background daemon did not become ready at %s", sockPath)
}

func runDaemon(dataDir, sockPath string) error {
	d, err := NewDaemon(dataDir, sockPath)
	if err != nil {
		return err
	}
	if err := d.Start(); err != nil {
		return err
	}
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sig:
		d.Close()
	case <-d.ctx.Done():
	}
	return nil
}

func main() {
	defDir := defaultDataDir()
	dataDir := flag.String("data-dir", defDir, "state directory for wallet, chain DB, and socket")
	sockPath := flag.String("sock", filepath.Join(defDir, "tui-daemon.sock"), "Unix socket path for background daemon")
	daemonMode := flag.Bool("daemon", false, "run detached background daemon")
	stopMode := flag.Bool("stop", false, "stop running background daemon")
	flag.Parse()

	if *sockPath == filepath.Join(defDir, "tui-daemon.sock") && *dataDir != defDir {
		*sockPath = filepath.Join(*dataDir, "tui-daemon.sock")
	}

	if *stopMode {
		if err := CallDaemon(*sockPath, "shutdown", nil, nil); err != nil {
			fmt.Fprintln(os.Stderr, "stop daemon:", err)
			os.Exit(1)
		}
		fmt.Println("RosariaConnect background daemon stopped.")
		return
	}

	if *daemonMode {
		if err := runDaemon(*dataDir, *sockPath); err != nil {
			fmt.Fprintln(os.Stderr, "daemon error:", err)
			os.Exit(1)
		}
		return
	}

	if err := ensureDaemon(*dataDir, *sockPath); err != nil {
		fmt.Fprintln(os.Stderr, "start background daemon:", err)
		os.Exit(1)
	}
	if err := runTUI(*sockPath); err != nil {
		fmt.Fprintln(os.Stderr, "tui error:", err)
		os.Exit(1)
	}
}
