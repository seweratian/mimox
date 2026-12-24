package catalog

import (
	"encoding/base64"
	"errors"
	"testing"
)

const providerFile = `proxies:
  - {name: "HK 01", type: ss, server: hk.example, port: 8388, cipher: aes-128-gcm, password: p}
  - {name: "US 01", type: ss, server: us.example, port: 8388, cipher: aes-128-gcm, password: p}
`

func TestProviderNodeIsTheOneTheEngineRuns(t *testing.T) {
	provider := Config{"type": "http", "override": Config{
		"udp": true, "additional-prefix": "A ", "additional-suffix": " z",
		"proxy-name": []any{Config{"pattern": `^(\w+) 0*(\d)`, "target": "$2-$1"}},
	}}
	n, err := ProviderNode(provider, []byte(providerFile), "A 1-US z", nil)
	if err != nil || n.Name != "A 1-US z" || n.Spec["server"] != "us.example" || n.Spec["udp"] != true {
		t.Fatalf("node %+v, %v", n, err)
	}
	links := []byte(base64.StdEncoding.EncodeToString([]byte("trojan://p@h.example:443#one\n")))
	if n, err = ProviderNode(Config{"type": "file"}, links, "one", nil); err != nil || n.Spec["server"] != "h.example" {
		t.Fatalf("from links: %+v, %v", n, err)
	}
	inline := Config{"type": "inline", "payload": []any{Config{"name": "in", "type": "socks5", "server": "s.example", "port": 1080}}}
	if n, err = ProviderNode(inline, nil, "in", nil); err != nil || n.Type != "socks5" {
		t.Fatalf("inline: %+v, %v", n, err)
	}
}

func TestProviderNodeRefusesWhatCannotStandAlone(t *testing.T) {
	for reason, provider := range map[string]Config{
		"unknown name":         {},
		"front of provider":    {"dialer-proxy": "Relay"},
		"front by override":    {"override": Config{"dialer-proxy": "Relay"}},
		"override expressions": {"override": Config{"override-expr": []any{"x"}}},
	} {
		name := "HK 01"
		if reason == "unknown name" {
			name = "gone"
		}
		if n, err := ProviderNode(provider, []byte(providerFile), name, nil); !errors.Is(err, ErrProviderNode) {
			t.Errorf("%s: %+v, %v", reason, n, err)
		}
	}
	if _, err := ProviderNode(Config{}, []byte("age-encryption.org/v1"), "HK 01", nil); !errors.Is(err, ErrProviderNode) {
		t.Errorf("unreadable source: %v", err)
	}
}
