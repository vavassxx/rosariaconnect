package p2p

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"
)

const lanDiscoveryPort = 19779

func (n *Node) startLANDiscovery() {
	pc, err := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", lanDiscoveryPort))
	if err != nil {
		// Port already in use on this host (e.g. multiple nodes on one machine): still broadcast outbound.
		n.startLANBroadcaster()
		return
	}

	go func() {
		<-n.ctx.Done()
		_ = pc.Close()
	}()

	prefix := fmt.Sprintf("ROSARIA_LAN:%d:", n.cfg.NetworkID)
	go func() {
		buf := make([]byte, 1024)
		for {
			sz, _, err := pc.ReadFrom(buf)
			if err != nil {
				if n.ctx.Err() != nil {
					return
				}
				continue
			}
			msg := strings.TrimSpace(string(buf[:sz]))
			if !strings.HasPrefix(msg, prefix) {
				continue
			}
			maddr := strings.TrimPrefix(msg, prefix)
			if strings.Contains(maddr, "/p2p/"+n.host.ID().String()) {
				continue
			}
			go func(addr string) {
				ctx, cancel := context.WithTimeout(n.ctx, 4*time.Second)
				defer cancel()
				_ = n.ConnectAddr(ctx, addr)
			}(maddr)
		}
	}()

	n.startLANBroadcaster()
}

func (n *Node) startLANBroadcaster() {
	bcastAddr, err := net.ResolveUDPAddr("udp4", fmt.Sprintf("255.255.255.255:%d", lanDiscoveryPort))
	if err != nil {
		return
	}
	conn, err := net.DialUDP("udp4", nil, bcastAddr)
	if err != nil {
		return
	}

	go func() {
		defer conn.Close()
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()

		sendBeacon := func() {
			for _, a := range n.Addrs() {
				if strings.Contains(a, "/ip4/192.168.") || strings.Contains(a, "/ip4/10.") || strings.Contains(a, "/ip4/172.") {
					payload := fmt.Sprintf("ROSARIA_LAN:%d:%s", n.cfg.NetworkID, a)
					_, _ = conn.Write([]byte(payload))
				}
			}
		}

		sendBeacon()
		for {
			select {
			case <-n.ctx.Done():
				return
			case <-ticker.C:
				sendBeacon()
			}
		}
	}()
}

// WaitUntilContext ensures unused context import check if needed.
var _ context.Context
