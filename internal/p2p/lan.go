package p2p

import (
	"context"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/libp2p/go-libp2p/core/network"
	"github.com/libp2p/go-libp2p/core/peer"
	"github.com/multiformats/go-multiaddr"
)

const (
	lanDiscoveryPort     = 19779
	lanMaxConcurrentDial = 8
	lanDialCooldown      = 10 * time.Second
)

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
		sem := make(chan struct{}, lanMaxConcurrentDial)
		recentDial := make(map[peer.ID]time.Time)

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
			maddrStr := strings.TrimPrefix(msg, prefix)
			ma, err := multiaddr.NewMultiaddr(maddrStr)
			if err != nil {
				continue
			}
			info, err := peer.AddrInfoFromP2pAddr(ma)
			if err != nil || info.ID == n.host.ID() {
				continue
			}
			if n.host.Network().Connectedness(info.ID) == network.Connected {
				continue
			}
			now := time.Now()
			if len(recentDial) >= 256 {
				clear(recentDial)
			}
			if last, ok := recentDial[info.ID]; ok && now.Sub(last) < lanDialCooldown {
				continue
			}
			recentDial[info.ID] = now

			select {
			case sem <- struct{}{}:
				go func(addr string) {
					defer func() { <-sem }()
					ctx, cancel := context.WithTimeout(n.ctx, 4*time.Second)
					defer cancel()
					_ = n.ConnectAddr(ctx, addr)
				}(maddrStr)
			default:
				// Concurrency cap reached; skip this beacon and try on next interval.
			}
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
				if isPrivateIPv4Multiaddr(a) {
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

func isPrivateIPv4Multiaddr(maddr string) bool {
	if !strings.HasPrefix(maddr, "/ip4/") {
		return false
	}
	rest := strings.TrimPrefix(maddr, "/ip4/")
	ipStr, _, ok := strings.Cut(rest, "/")
	if !ok {
		return false
	}
	ip := net.ParseIP(ipStr)
	return ip != nil && ip.IsPrivate()
}
