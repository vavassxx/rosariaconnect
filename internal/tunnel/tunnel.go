// Package tunnel provides zero-card reverse TCP tunneling (Bore protocol and SSH-over-443)
// so RosariaConnect nodes and messenger relays behind mobile/carrier CGNAT are externally reachable.
package tunnel

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	ModeNone   = "none"
	ModeBore   = "bore"
	ModePinggy = "pinggy"

	DefaultBoreServer   = "bore.pub:7835"
	DefaultPinggyServer = "free.pinggy.io:443"
)

// Tunnel maintains a reverse TCP tunnel from a public endpoint to localAddr.
type Tunnel struct {
	mode      string
	server    string
	localAddr string

	mu         sync.RWMutex
	publicHost string
	publicPort int
	lastErr    string

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Start launches a supervised reverse TCP tunnel that automatically reconnects on drop.
func Start(parentCtx context.Context, mode, server, localAddr string) (*Tunnel, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" || mode == ModeNone {
		return nil, nil
	}
	if mode != ModeBore && mode != ModePinggy {
		return nil, fmt.Errorf("tunnel: unsupported mode %q", mode)
	}
	if server == "" {
		if mode == ModeBore {
			server = DefaultBoreServer
		} else {
			server = DefaultPinggyServer
		}
	}
	ctx, cancel := context.WithCancel(parentCtx)
	t := &Tunnel{
		mode:      mode,
		server:    server,
		localAddr: localAddr,
		ctx:       ctx,
		cancel:    cancel,
	}

	ready := make(chan error, 1)
	t.wg.Add(1)
	go t.supervise(ready)

	select {
	case err := <-ready:
		if err != nil {
			t.Close()
			return nil, err
		}
		return t, nil
	case <-time.After(12 * time.Second):
		t.Close()
		return nil, errors.New("tunnel: initial handshake timed out")
	case <-ctx.Done():
		t.Close()
		return nil, ctx.Err()
	}
}

// PublicAddr returns the externally reachable host and port (empty if reconnecting).
func (t *Tunnel) PublicAddr() (string, int) {
	if t == nil {
		return "", 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.publicHost, t.publicPort
}

// Close shuts down the tunnel and waits for background goroutines to exit.
func (t *Tunnel) Close() {
	if t == nil {
		return
	}
	t.cancel()
	t.wg.Wait()
}

func (t *Tunnel) setEndpoint(host string, port int, errStr string) {
	t.mu.Lock()
	t.publicHost = host
	t.publicPort = port
	t.lastErr = errStr
	t.mu.Unlock()
}

func (t *Tunnel) supervise(firstReady chan<- error) {
	defer t.wg.Done()
	sentInitial := false
	for t.ctx.Err() == nil {
		var err error
		if t.mode == ModeBore {
			err = t.runBoreOnce(func(host string, port int) {
				t.setEndpoint(host, port, "")
				if !sentInitial {
					sentInitial = true
					firstReady <- nil
				}
			})
		} else {
			err = t.runPinggyOnce(func(host string, port int) {
				t.setEndpoint(host, port, "")
				if !sentInitial {
					sentInitial = true
					firstReady <- nil
				}
			})
		}
		if err != nil && !sentInitial {
			sentInitial = true
			firstReady <- err
			return
		}
		if err != nil {
			t.setEndpoint("", 0, err.Error())
		}
		select {
		case <-t.ctx.Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (t *Tunnel) runBoreOnce(onReady func(host string, port int)) error {
	d := net.Dialer{Timeout: 8 * time.Second}
	ctrl, err := d.DialContext(t.ctx, "tcp", t.server)
	if err != nil {
		return err
	}
	defer ctrl.Close()

	go func() {
		<-t.ctx.Done()
		_ = ctrl.Close()
	}()

	if err := writeNullJSON(ctrl, map[string]any{"Hello": 0}); err != nil {
		return err
	}
	rd := bufio.NewReader(ctrl)
	msg, err := readNullJSON(rd)
	if err != nil {
		return err
	}
	if chalHex, ok := msg["Challenge"].(string); ok {
		mac := hmac.New(sha256.New, nil)
		mac.Write([]byte(chalHex))
		_ = writeNullJSON(ctrl, map[string]any{"Authenticate": hex.EncodeToString(mac.Sum(nil))})
		msg, err = readNullJSON(rd)
		if err != nil {
			return err
		}
	}
	if errMsg, ok := msg["Error"].(string); ok {
		return fmt.Errorf("bore: %s", errMsg)
	}
	portFloat, ok := msg["Hello"].(float64)
	if !ok || int(portFloat) <= 0 {
		return fmt.Errorf("bore: unexpected handshake response %v", msg)
	}
	host, _, err := net.SplitHostPort(t.server)
	if err != nil {
		host = t.server
	}
	onReady(host, int(portFloat))

	for {
		ev, err := readNullJSON(rd)
		if err != nil {
			return err
		}
		if uuid, ok := ev["Connection"].(string); ok && uuid != "" {
			go t.proxyBoreStream(uuid)
		}
	}
}

func (t *Tunnel) proxyBoreStream(uuid string) {
	d := net.Dialer{Timeout: 8 * time.Second}
	remote, err := d.DialContext(t.ctx, "tcp", t.server)
	if err != nil {
		return
	}
	if err := writeNullJSON(remote, map[string]any{"Accept": uuid}); err != nil {
		_ = remote.Close()
		return
	}
	local, err := d.DialContext(t.ctx, "tcp", t.localAddr)
	if err != nil {
		_ = remote.Close()
		return
	}
	bridgeConns(t.ctx, remote, local)
}

func (t *Tunnel) runPinggyOnce(onReady func(host string, port int)) error {
	cfg := &ssh.ClientConfig{
		User:            "tcp",
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // public anonymous tunnel relay
		Timeout:         10 * time.Second,
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	rawConn, err := d.DialContext(t.ctx, "tcp", t.server)
	if err != nil {
		return err
	}
	c, chans, reqs, err := ssh.NewClientConn(rawConn, t.server, cfg)
	if err != nil {
		_ = rawConn.Close()
		return err
	}
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()

	ln, err := client.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		return err
	}
	defer ln.Close()

	go func() {
		<-t.ctx.Done()
		_ = ln.Close()
		_ = client.Close()
	}()

	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil || host == "" || host == "0.0.0.0" {
		host = strings.Split(t.server, ":")[0]
	}
	port, _ := strconv.Atoi(portStr)
	onReady(host, port)

	for {
		remote, err := ln.Accept()
		if err != nil {
			return err
		}
		go func(rc net.Conn) {
			ld := net.Dialer{Timeout: 5 * time.Second}
			lc, err := ld.DialContext(t.ctx, "tcp", t.localAddr)
			if err != nil {
				_ = rc.Close()
				return
			}
			bridgeConns(t.ctx, rc, lc)
		}(remote)
	}
}

func bridgeConns(ctx context.Context, a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(a, b)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(b, a)
		done <- struct{}{}
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func writeNullJSON(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, 0)
	_, err = w.Write(b)
	return err
}

func readNullJSON(r *bufio.Reader) (map[string]any, error) {
	raw, err := r.ReadBytes(0)
	if err != nil {
		return nil, err
	}
	raw = raw[:len(raw)-1]
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out, nil
}
