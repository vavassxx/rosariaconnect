// Command rosaria-messenger is the standalone RosariaConnect E2EE Messenger
// (background daemon + Unix-socket RPC + interactive two-pane TUI) for Linux and macOS.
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

func ensureMessengerDaemon(dataDir, sockPath, walletSock string) error {
	var st MessengerStatus
	if CallDaemon(sockPath, "status", nil, &st) == nil {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	logFile, err := os.OpenFile(filepath.Join(dataDir, "messenger-daemon.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "--daemon", "--data-dir", dataDir, "--sock", sockPath, "--wallet-sock", walletSock)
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

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if CallDaemon(sockPath, "status", nil, &st) == nil {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return fmt.Errorf("messenger daemon did not become ready at %s", sockPath)
}

func runMessengerDaemon(dataDir, sockPath, walletSock string) error {
	d, err := NewMessengerDaemon(dataDir, sockPath, walletSock)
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
	dataDir := flag.String("data-dir", defDir, "state directory for messenger SQLite DB and key")
	sockPath := flag.String("sock", filepath.Join(defDir, "messenger.sock"), "Unix socket path for messenger daemon")
	walletSock := flag.String("wallet-sock", filepath.Join(defDir, "tui-daemon.sock"), "Rosaria wallet daemon Unix socket for wallet/node linking")
	daemonMode := flag.Bool("daemon", false, "run background messenger daemon")
	stopMode := flag.Bool("stop", false, "stop running messenger daemon")
	flag.Parse()

	if *sockPath == filepath.Join(defDir, "messenger.sock") && *dataDir != defDir {
		*sockPath = filepath.Join(*dataDir, "messenger.sock")
	}

	if *stopMode {
		if err := CallDaemon(*sockPath, "shutdown", nil, nil); err != nil {
			fmt.Fprintln(os.Stderr, "stop messenger daemon:", err)
			os.Exit(1)
		}
		fmt.Println("Rosaria Messenger daemon stopped.")
		return
	}

	if *daemonMode {
		if err := runMessengerDaemon(*dataDir, *sockPath, *walletSock); err != nil {
			fmt.Fprintln(os.Stderr, "messenger daemon error:", err)
			os.Exit(1)
		}
		return
	}

	if err := ensureMessengerDaemon(*dataDir, *sockPath, *walletSock); err != nil {
		fmt.Fprintln(os.Stderr, "start messenger daemon:", err)
		os.Exit(1)
	}
	if err := runMessengerTUI(*sockPath); err != nil {
		fmt.Fprintln(os.Stderr, "messenger tui error:", err)
		os.Exit(1)
	}
}
