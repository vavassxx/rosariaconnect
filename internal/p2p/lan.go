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
		recentDial := make(map[string]time.Time)

		for {
			sz, srcAddr, err := pc.ReadFrom(buf)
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
			maddrStr := rewriteMultiaddrWithSourceIP(ep.P2PAddr, srcAddr)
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
			if last, ok := recentDial[maddrStr]; ok && now.Sub(last) < lanDialCooldown {
				continue
			}
			recentDial[maddrStr] = now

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

// rewriteMultiaddrWithSourceIP replaces the /ip4/<ip> component with the actual UDP sender IP
// when available, avoiding unreachable Docker/bridge IPs advertised by multi-homed hosts.
func rewriteMultiaddrWithSourceIP(maddr string, src net.Addr) string {
	udpAddr, ok := src.(*net.UDPAddr)
	if !ok || udpAddr == nil {
		return maddr
	}
	v4 := udpAddr.IP.To4()
	if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() {
		return maddr
	}
	if !strings.HasPrefix(maddr, "/ip4/") {
		return maddr
	}
	rest := strings.TrimPrefix(maddr, "/ip4/")
	_, tail, ok := strings.Cut(rest, "/")
	if !ok {
		return maddr
	}
	return "/ip4/" + v4.String() + "/" + tail
}

type lanInterfaceTarget struct {
	localIP string
	bcast   *net.UDPAddr
}

func lanInterfaceTargets(port int) []lanInterfaceTarget {
	var out []lanInterfaceTarget
	seen := make(map[string]struct{})
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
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
			key := v4.String() + "->" + bcast.String()
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, lanInterfaceTarget{
				localIP: v4.String(),
				bcast:   &net.UDPAddr{IP: bcast, Port: port},
			})
		}
	}
	return out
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
			ifaceTargets := lanInterfaceTargets(lanDiscoveryPort)
			bcastByIP := make(map[string][]*net.UDPAddr, len(ifaceTargets))
			for _, t := range ifaceTargets {
				bcastByIP[t.localIP] = append(bcastByIP[t.localIP], t.bcast)
			}
			globalBcast := &net.UDPAddr{IP: net.IPv4bcast, Port: lanDiscoveryPort}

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
				// Only advertise each interface's IP on its own subnet broadcast so
				// Docker/VPN bridge IPs are never advertised into Wi-Fi LANs.
				if dsts := bcastByIP[ipStr]; len(dsts) > 0 {
					for _, dst := range dsts {
						_, _ = pc.WriteTo(payload, dst)
					}
				} else {
					_, _ = pc.WriteTo(payload, globalBcast)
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
