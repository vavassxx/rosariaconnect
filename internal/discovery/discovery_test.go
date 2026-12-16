package discovery

import (
	"context"
	"testing"
)

type staticProvider struct {
	name  string
	nodes []NodeEndpoint
}

func (s staticProvider) Name() string { return s.name }
func (s staticProvider) Discover(context.Context, uint32) ([]NodeEndpoint, error) {
	return s.nodes, nil
}

func TestBeaconRoundTripAndDiscoverAllSorting(t *testing.T) {
	ep := NodeEndpoint{
		NetworkID: 2,
		PeerID:    "12D3KooWTest",
		P2PAddr:   "/ip4/192.168.1.10/tcp/19777/p2p/12D3KooWTest",
		RPCURL:    "http://192.168.1.10:19778",
		TipHeight: 42,
	}
	raw := EncodeLANBeacon(ep)
	parsed, ok := ParseLANBeacon(raw)
	if !ok || parsed.NetworkID != 2 || parsed.RPCURL != ep.RPCURL || parsed.TipHeight != 42 || parsed.Source != "lan" {
		t.Fatalf("unexpected parsed v1 beacon: %+v (ok=%v)", parsed, ok)
	}

	legacy, ok := ParseLANBeacon("ROSARIA_LAN:2:/ip4/10.0.0.5/tcp/19777/p2p/12D3KooWLegacy")
	if !ok || legacy.NetworkID != 2 || legacy.P2PAddr == "" {
		t.Fatalf("unexpected legacy beacon: %+v (ok=%v)", legacy, ok)
	}

	nodes := DiscoverAll(context.Background(), 2,
		staticProvider{name: "lan", nodes: []NodeEndpoint{
			{NetworkID: 2, PeerID: "p1", P2PAddr: "/ip4/10.0.0.1/tcp/19777/p2p/p1", TipHeight: 100},
			{NetworkID: 2, PeerID: "p2", RPCURL: "http://10.0.0.2:19778", TipHeight: 50},
		}},
		staticProvider{name: "gossip", nodes: []NodeEndpoint{
			{NetworkID: 2, PeerID: "p3", RPCURL: "http://10.0.0.3:19778", TipHeight: 120},
			{NetworkID: 3, PeerID: "wrongnet", RPCURL: "http://10.0.0.4:19778", TipHeight: 999},
		}},
	)
	if len(nodes) != 3 {
		t.Fatalf("expected 3 net=2 nodes, got %d", len(nodes))
	}
	if nodes[0].PeerID != "p3" || nodes[1].PeerID != "p2" || nodes[2].PeerID != "p1" {
		t.Fatalf("unexpected sort order: %+v", nodes)
	}
}
