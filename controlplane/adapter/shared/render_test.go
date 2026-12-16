package shared

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestUnmarkedGatewayLeavesXrayUnmarked(t *testing.T) {
	var plugin any = catalog.Config{"outbounds": []any{catalog.Config{"protocol": "freedom"}}}
	if err := markXrayOutbounds(plugin, &Gateway{RedirPort: 7892}); err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(plugin); strings.Contains(string(data), "mark") {
		t.Fatalf("unmarked gateway marked Xray: %s", data)
	}
}

func TestProviderCacheIsolationKeepsFileProviders(t *testing.T) {
	build := func() catalog.Config {
		return catalog.Config{
			"proxy-providers": catalog.Config{
				"sub":   catalog.Config{"type": "http", "url": "https://example.test/sub.yaml", "path": "./shared.yaml"},
				"local": catalog.Config{"type": "file", "path": "./mine.yaml"},
			},
			"rule-providers": catalog.Config{"gfw": catalog.Config{"type": "http", "url": "https://example.test/gfw.mrs", "format": "mrs"}},
		}
	}
	a, again := build(), build()
	isolateProviderCache(a, "providers/7/g1")
	isolateProviderCache(again, "providers/7/g1")
	path := func(c catalog.Config, key, name string) string {
		return c[key].(catalog.Config)[name].(catalog.Config)["path"].(string)
	}
	sub := path(a, "proxy-providers", "sub")
	if !strings.HasPrefix(sub, "./providers/7/g1/proxy/") || !strings.HasSuffix(sub, ".yaml") || sub != path(again, "proxy-providers", "sub") {
		t.Fatalf("http provider path = %q, not stable within a generation", sub)
	}
	if got := path(a, "proxy-providers", "local"); got != "./mine.yaml" {
		t.Fatalf("file provider path changed to %q", got)
	}
	if got := path(a, "rule-providers", "gfw"); !strings.HasPrefix(got, "./providers/7/g1/rule/") || !strings.HasSuffix(got, ".mrs") {
		t.Fatalf("rule provider path = %q", got)
	}
}
