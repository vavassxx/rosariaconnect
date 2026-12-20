// Package discovery provides pluggable RosariaConnect node discovery for light/mobile clients.
// It currently implements passive LAN UDP discovery (port 19779) and defines the Provider
// interface for future global peer-gossip and signed seed-list node distribution.
package discovery

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	LANDiscoveryPort = 19779
	BeaconPrefixV1   = "ROSARIA_NODE_V1:"
	LegacyPrefix     = "ROSARIA_LAN:"
)

// NodeEndpoint describes a reachable RosariaConnect full node discovered via LAN or future gossip.
type NodeEndpoint struct {
	NetworkID uint32 `json:"network_id"`
	PeerID    string `json:"peer_id,omitempty"`
	P2PAddr   string `json:"p2p_addr,omitempty"`
	RPCURL    string `json:"rpc_url,omitempty"`
	RelayAddr string `json:"relay_addr,omitempty"`
	TipHeight uint64 `json:"tip_height"`
	Source    string `json:"source"`
	SeenAt    int64  `json:"seen_at"`
}

// Provider is implemented by node discovery backends (LAN UDP, future P2P gossip, seed lists).
type Provider interface {
	Name() string
	Discover(ctx context.Context, networkID uint32) ([]NodeEndpoint, error)
}

// EncodeLANBeacon formats a NodeEndpoint as a compact UDP beacon payload.
func EncodeLANBeacon(ep NodeEndpoint) string {
	ep.Source = ""
	ep.SeenAt = 0
	b, _ := json.Marshal(ep)
	return BeaconPrefixV1 + string(b)
}

// ParseLANBeacon parses either a v1 JSON node beacon or a legacy ROSARIA_LAN:<netID>:<maddr> beacon.
func ParseLANBeacon(raw string) (NodeEndpoint, bool) {
	msg := strings.TrimSpace(raw)
	now := time.Now().Unix()
	if strings.HasPrefix(msg, BeaconPrefixV1) {
		var ep NodeEndpoint
		if err := json.Unmarshal([]byte(strings.TrimPrefix(msg, BeaconPrefixV1)), &ep); err != nil || ep.NetworkID == 0 {
			return NodeEndpoint{}, false
		}
		ep.Source = "lan"
		ep.SeenAt = now
		return ep, true
	}
	if strings.HasPrefix(msg, LegacyPrefix) {
		rest := strings.TrimPrefix(msg, LegacyPrefix)
		netStr, maddr, ok := strings.Cut(rest, ":")
		if !ok {
			return NodeEndpoint{}, false
		}
		nid, err := strconv.ParseUint(netStr, 10, 32)
		if err != nil || nid == 0 || maddr == "" {
			return NodeEndpoint{}, false
		}
		return NodeEndpoint{
			NetworkID: uint32(nid),
			P2PAddr:   maddr,
			Source:    "lan",
			SeenAt:    now,
		}, true
	}
	return NodeEndpoint{}, false
}

// LANProvider passively listens for UDP node beacons on the local Wi-Fi / LAN without running a node.
type LANProvider struct {
	Port int
}

func (p LANProvider) Name() string { return "lan" }

func (p LANProvider) Discover(ctx context.Context, networkID uint32) ([]NodeEndpoint, error) {
	port := p.Port
	if port <= 0 {
		port = LANDiscoveryPort
	}
	pc, err := net.ListenPacket("udp4", fmt.Sprintf("0.0.0.0:%d", port))
	if err != nil {
		return nil, fmt.Errorf("discovery: listen udp4 :%d: %w", port, err)
	}
	defer pc.Close()

	go func() {
		<-ctx.Done()
		_ = pc.Close()
	}()

	found := make(map[string]NodeEndpoint)
	buf := make([]byte, 2048)
	for {
		sz, srcAddr, err := pc.ReadFrom(buf)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		ep, ok := ParseLANBeacon(string(buf[:sz]))
		if !ok {
			continue
		}
		if networkID != 0 && ep.NetworkID != networkID {
			continue
		}
		ep = normalizeEndpointWithSource(ep, srcAddr)
		key := endpointKey(ep)
		prev, exists := found[key]
		if !exists || ep.RPCURL != "" && prev.RPCURL == "" || ep.TipHeight > prev.TipHeight {
			found[key] = ep
		}
	}

	out := make([]NodeEndpoint, 0, len(found))
	for _, ep := range found {
		out = append(out, ep)
	}
	return out, nil
}

// DiscoverAll queries all configured providers concurrently, merges/deduplicates endpoints,
// and sorts them with highest tip_height and RPC-capable nodes first.
func DiscoverAll(ctx context.Context, networkID uint32, providers ...Provider) []NodeEndpoint {
	if len(providers) == 0 {
		providers = []Provider{LANProvider{}}
	}
	var (
		mu     sync.Mutex
		merged = make(map[string]NodeEndpoint)
		wg     sync.WaitGroup
	)
	for _, prov := range providers {
		wg.Add(1)
		go func(p Provider) {
			defer wg.Done()
			list, err := p.Discover(ctx, networkID)
			if err != nil {
				return
			}
			mu.Lock()
			for _, ep := range list {
				if networkID != 0 && ep.NetworkID != networkID {
					continue
				}
				k := endpointKey(ep)
				prev, ok := merged[k]
				if !ok || (ep.RPCURL != "" && prev.RPCURL == "") || ep.TipHeight > prev.TipHeight {
					merged[k] = ep
				}
			}
			mu.Unlock()
		}(prov)
	}
	wg.Wait()

	out := make([]NodeEndpoint, 0, len(merged))
	for _, ep := range merged {
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].RPCURL != "") != (out[j].RPCURL != "") {
			return out[i].RPCURL != ""
		}
		if out[i].TipHeight != out[j].TipHeight {
			return out[i].TipHeight > out[j].TipHeight
		}
		return out[i].RPCURL < out[j].RPCURL
	})
	return out
}

func normalizeEndpointWithSource(ep NodeEndpoint, src net.Addr) NodeEndpoint {
	udpAddr, ok := src.(*net.UDPAddr)
	if !ok || udpAddr == nil {
		ep.RPCURL = ""
		ep.RelayAddr = ""
		return ep
	}
	v4 := udpAddr.IP.To4()
	if v4 == nil || v4.IsLoopback() || v4.IsUnspecified() {
		ep.RPCURL = ""
		ep.RelayAddr = ""
		return ep
	}
	srcIP := v4.String()
	if strings.HasPrefix(ep.P2PAddr, "/ip4/") {
		rest := strings.TrimPrefix(ep.P2PAddr, "/ip4/")
		if _, tail, ok := strings.Cut(rest, "/"); ok {
			ep.P2PAddr = "/ip4/" + srcIP + "/" + tail
		} else {
			ep.P2PAddr = ""
		}
	} else {
		ep.P2PAddr = ""
	}
	if ep.RelayAddr != "" {
		if strings.HasPrefix(ep.RelayAddr, "/ip4/") {
			rest := strings.TrimPrefix(ep.RelayAddr, "/ip4/")
			if _, tail, ok := strings.Cut(rest, "/"); ok {
				ep.RelayAddr = "/ip4/" + srcIP + "/" + tail
			} else {
				ep.RelayAddr = ""
			}
		} else {
			ep.RelayAddr = ""
		}
	}
	if ep.RPCURL != "" {
		u, err := url.Parse(ep.RPCURL)
		if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			ep.RPCURL = ""
		} else if p, err := strconv.Atoi(u.Port()); err != nil || p < 1 || p > 65535 {
			ep.RPCURL = ""
		} else {
			ep.RPCURL = "http://" + srcIP + ":" + strconv.Itoa(p)
		}
	}
	return ep
}

func endpointKey(ep NodeEndpoint) string {
	if ep.PeerID != "" {
		return ep.PeerID
	}
	if ep.RPCURL != "" {
		return ep.RPCURL
	}
	return ep.P2PAddr
}
