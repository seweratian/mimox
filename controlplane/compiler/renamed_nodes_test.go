package compiler

import (
	"slices"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestSourceNamesFollowARenamedNode(t *testing.T) {
	node := func(id int64, name, remark string, more catalog.Config) catalog.Node {
		spec := catalog.Config{"name": name, "type": "socks5", "server": "127.0.0.1", "port": id}
		for k, v := range more {
			spec[k] = v
		}
		n := catalog.Node{ID: id, OwnerProfile: 1, Source: "subscription", Engine: "auto", UpstreamName: name, Type: "socks5", MihomoSpec: spec, SortOrder: id}
		if remark != "" {
			n.Remark = &remark
		}
		return n
	}
	snap := catalog.Snapshot{
		Profile: catalog.Profile{
			ID: 1, Kind: "subscription", Name: "S",
			BaseExtra: catalog.Config{"sub-rules": catalog.Config{"sub": []any{"DOMAIN,s.invalid,D"}}},
		},
		Nodes: []catalog.Node{node(1, "D", "my note", nil), node(2, "E", "", catalog.Config{"dialer-proxy": "D"})},
	}
	snap.Layers.Rules = []string{"DOMAIN,a.invalid,D", "IP-CIDR,192.0.2.0/24,D,no-resolve", "MATCH,E"}
	snap.Layers.PrependRules = []string{"DOMAIN,b.invalid,D", "DOMAIN,c.invalid,my note"}
	snap.Layers.RuleProviders = map[string]catalog.Config{"p": {"type": "http", "proxy": "D"}}
	r, err := Compile(t.Context(), snap, Options{})
	if err != nil || r.Error != nil {
		t.Fatalf("compile: %v %v", err, r.Error)
	}
	want := []string{"DOMAIN,b.invalid,my note", "DOMAIN,c.invalid,my note", "DOMAIN,a.invalid,my note", "IP-CIDR,192.0.2.0/24,my note,no-resolve", "MATCH,E"}
	if !slices.Equal(r.Rules, want) {
		t.Errorf("rules %q", r.Rules)
	}
	if got := proxyNamed(t, r, "E")["dialer-proxy"]; got != "my note" {
		t.Errorf("dialer-proxy %v", got)
	}
	if got := stringsOf(asMap(r.Config["sub-rules"])["sub"]); !slices.Equal(got, []string{"DOMAIN,s.invalid,my note"}) {
		t.Errorf("sub-rules %q", got)
	}
	if got := asMap(asMap(r.Config["rule-providers"])["p"])["proxy"]; got != "my note" {
		t.Errorf("provider proxy %v", got)
	}
}
