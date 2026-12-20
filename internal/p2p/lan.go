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
	"github.com/vavassxx/rosariaconnect/internal/discovery"
)

const (
	lanDiscoveryPort     = discovery.LANDiscoveryPort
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

	go func() {
		buf := make([]byte, 2048)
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
			ep, ok := discovery.ParseLANBeacon(string(buf[:sz]))
			if !ok || ep.NetworkID != n.cfg.NetworkID || ep.P2PAddr == "" {
				continue
			}
			maddrStr := ep.P2PAddr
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

func lanBroadcastTargets(port int) []*net.UDPAddr {
	seen := make(map[string]struct{})
	var targets []*net.UDPAddr
	add := func(ip net.IP) {
		v4 := ip.To4()
		if v4 == nil {
			return
		}
		s := v4.String()
		if _, ok := seen[s]; ok {
			return
		}
		seen[s] = struct{}{}
		targets = append(targets, &net.UDPAddr{IP: v4, Port: port})
	}
	if ifaces, err := net.Interfaces(); err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagBroadcast == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, a := range addrs {
				ipNet, ok := a.(*net.IPNet)
				if !ok {
					continue
				}
				v4 := ipNet.IP.To4()
				if v4 == nil || !v4.IsPrivate() || len(ipNet.Mask) != 4 {
					continue
				}
				bcast := net.IPv4(
					v4[0]|^ipNet.Mask[0],
					v4[1]|^ipNet.Mask[1],
					v4[2]|^ipNet.Mask[2],
					v4[3]|^ipNet.Mask[3],
				)
				add(bcast)
			}
		}
	}
	add(net.IPv4bcast)
	return targets
}

func (n *Node) startLANBroadcaster() {
	pc, err := net.ListenPacket("udp4", ":0")
	if err != nil {
		return
	}

	go func() {
		defer pc.Close()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()

		sendBeacon := func() {
			tipH, _ := n.store.Tip()
			targets := lanBroadcastTargets(lanDiscoveryPort)
			for _, a := range n.Addrs() {
				ipStr, ok := privateIPv4FromMultiaddr(a)
				if !ok {
					continue
				}
				ep := discovery.NodeEndpoint{
					NetworkID: n.cfg.NetworkID,
					PeerID:    n.host.ID().String(),
					P2PAddr:   a,
					TipHeight: tipH,
				}
				if n.cfg.AdvertiseRPCPort > 0 {
					ep.RPCURL = fmt.Sprintf("http://%s:%d", ipStr, n.cfg.AdvertiseRPCPort)
				}
				payload := []byte(discovery.EncodeLANBeacon(ep))
				for _, dst := range targets {
					_, _ = pc.WriteTo(payload, dst)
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

func privateIPv4FromMultiaddr(maddr string) (string, bool) {
	if !strings.HasPrefix(maddr, "/ip4/") {
		return "", false
	}
	rest := strings.TrimPrefix(maddr, "/ip4/")
	ipStr, _, ok := strings.Cut(rest, "/")
	if !ok {
		return "", false
	}
	ip := net.ParseIP(ipStr)
	if ip == nil || !ip.IsPrivate() {
		return "", false
	}
	return ipStr, true
}
