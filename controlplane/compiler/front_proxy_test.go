package compiler

import (
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func frontSnapshot(nodes ...catalog.Node) catalog.Snapshot {
	for i := range nodes {
		nodes[i].OwnerProfile, nodes[i].Source, nodes[i].Engine = 1, "user", "auto"
		nodes[i].SortOrder = int64(i)
	}
	solo := nodes[0].ID
	return catalog.Snapshot{Profile: catalog.Profile{ID: 1, Kind: "library", Name: "节点库", SoloNode: &solo}, Nodes: nodes}
}

func proxyNamed(t *testing.T, r Result, name string) catalog.Config {
	t.Helper()
	for _, p := range listOf(r.Config["proxies"]) {
		if asMap(p)["name"] == name {
			return asMap(p)
		}
	}
	t.Fatalf("no proxy %q in %v", name, r.Config["proxies"])
	return nil
}

func TestEmbeddedFrontProxyExpandsAndChainsDNS(t *testing.T) {
	spec := catalog.Config{"name": "Edge", "type": "trojan", "server": "edge.example.com", "port": int64(443), "password": "synthetic",
		catalog.FrontProxyKey: catalog.Config{"type": "http", "server": "front.example.org", "port": int64(3128), "username": "u", "password": "synthetic", "tls": true}}
	node := catalog.Node{ID: 5, UpstreamName: "Edge", Type: "trojan", MihomoSpec: spec}
	remark := "Renamed"
	node.Remark = &remark
	r, err := Compile(t.Context(), frontSnapshot(node), Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	name := r.NameByNodeID[5]
	front := proxyNamed(t, r, name+" · 前置")
	if front["type"] != "http" || front["tls"] != true || front["server"] != "front.example.org" {
		t.Fatalf("front proxy outbound: %v", front)
	}
	edge := proxyNamed(t, r, name)
	if edge["dialer-proxy"] != name+" · 前置" || edge[catalog.FrontProxyKey] != nil {
		t.Fatalf("the node must dial through its front proxy: %v", edge)
	}
	for _, g := range listOf(r.Config["proxy-groups"]) {
		for _, member := range listOf(asMap(g)["proxies"]) {
			if strings.HasSuffix(text(member), "· 前置") {
				t.Fatalf("front proxy joined group %v", asMap(g)["name"])
			}
		}
	}
	policy := asMap(asMap(r.Config["dns"])["proxy-server-nameserver-policy"])
	servers := listOf(policy["edge.example.com"])
	if len(servers) == 0 || !strings.Contains(text(servers[0]), "#"+uriComponent(name+" · 前置")) {
		t.Fatalf("the node's server must resolve through its front proxy: %v", policy)
	}
	if policy["front.example.org"] != nil {
		t.Fatalf("the front proxy itself resolves directly: %v", policy)
	}
}

func TestDialerProxyTargetMustExistAfterDeduplication(t *testing.T) {
	front := catalog.Node{ID: 1, UpstreamName: "Front", Type: "socks5",
		MihomoSpec: catalog.Config{"name": "Front", "type": "socks5", "server": "front.invalid", "port": int64(1080)}}
	chained := catalog.Node{ID: 2, UpstreamName: "Edge", Type: "socks5",
		MihomoSpec: catalog.Config{"name": "Edge", "type": "socks5", "server": "edge.invalid", "port": int64(1080), "dialer-proxy": "Front"}}
	snap := frontSnapshot(chained, front)
	snap.Profile.SoloNode = nil
	snap.LibraryPicks = []int64{2, 1}
	if r, err := Compile(t.Context(), snap, Options{}); err != nil || r.Error != nil {
		t.Fatalf("a chain to an existing node compiles: %v %v", err, r.Error)
	}
	// A single node still pulls in the front it names.
	solo := int64(2)
	snap.Profile.SoloNode, snap.LibraryPicks = &solo, nil
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil || proxyNamed(t, r, "Edge")["dialer-proxy"] != "Front" {
		t.Fatalf("the solo node must keep its front: %v %v", err, r.Error)
	}
	proxyNamed(t, r, "Front")
	// A target that is in no node or group after deduplication is named.
	chained.MihomoSpec = catalog.Config{"name": "Edge", "type": "socks5", "server": "edge.invalid", "port": int64(1080), "dialer-proxy": "Ghost"}
	r, err = Compile(t.Context(), frontSnapshot(chained, front), Options{})
	if err != nil || r.Error == nil || !strings.Contains(*r.Error, "Edge") || !strings.Contains(*r.Error, "Ghost") {
		t.Fatalf("a missing dialer-proxy target must name the node: %v %v", err, r.Error)
	}
}
