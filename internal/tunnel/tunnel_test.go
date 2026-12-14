package tunnel

import (
	"bufio"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func TestBoreTunnelRoundTrip(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Local echo service simulating P2P/relay listener.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	defer echoLn.Close()
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Mock bore server on localhost.
	ctrlLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ctrl listen: %v", err)
	}
	defer ctrlLn.Close()

	pubLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("pub listen: %v", err)
	}
	defer pubLn.Close()
	pubPort := pubLn.Addr().(*net.TCPAddr).Port

	go func() {
		ctrlConn, err := ctrlLn.Accept()
		if err != nil {
			return
		}
		defer ctrlConn.Close()
		rd := bufio.NewReader(ctrlConn)
		_, _ = readNullJSON(rd) // Hello
		_ = writeNullJSON(ctrlConn, map[string]any{"Hello": pubPort})

		extConn, err := pubLn.Accept()
		if err != nil {
			return
		}
		_ = writeNullJSON(ctrlConn, map[string]any{"Connection": "test-uuid-1"})

		dataConn, err := ctrlLn.Accept()
		if err != nil {
			return
		}
		drd := bufio.NewReader(dataConn)
		_, _ = readNullJSON(drd) // Accept
		bridgeConns(ctx, extConn, dataConn)
	}()

	tun, err := Start(ctx, ModeBore, ctrlLn.Addr().String(), echoLn.Addr().String())
	if err != nil {
		t.Fatalf("Start bore tunnel: %v", err)
	}
	defer tun.Close()

	host, port := tun.PublicAddr()
	if host != "127.0.0.1" || port != pubPort {
		t.Fatalf("unexpected public addr: %s:%d", host, port)
	}

	extClient, err := net.Dial("tcp", pubLn.Addr().String())
	if err != nil {
		t.Fatalf("dial public port: %v", err)
	}
	defer extClient.Close()

	want := "rosaria-cgnat-ok"
	if _, err := extClient.Write([]byte(want)); err != nil {
		t.Fatalf("write: %v", err)
	}
	buf := make([]byte, len(want))
	if _, err := io.ReadFull(extClient, buf); err != nil {
		t.Fatalf("readFull: %v", err)
	}
	if string(buf) != want {
		t.Fatalf("echo=%q want=%q", string(buf), want)
	}
}
