package stockengine

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

func renderWithGateway(t *testing.T, cfg catalog.Config, gateway *Gateway) (*rendered, error) {
	t.Helper()
	plan, err := compiler.ExtractPlan(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	return render(t.Context(), session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound}, gateway)
}

func TestGatewayAddsOnlyItsOwnInbound(t *testing.T) {
	cfg := catalog.Config{
		"mixed-port": 7890, "allow-lan": true, "redir-port": 7777, "routing-mark": 9,
		"listeners": []any{catalog.Config{"name": "user", "type": "socks", "port": 1080}},
		"dns":       catalog.Config{"enable": false, "listen": "0.0.0.0:53", "nameserver": []any{"223.5.5.5"}},
	}
	resources, err := renderWithGateway(t, cfg, &Gateway{RedirPort: 7892, DNSPort: 1053, RoutingMark: 0x162})
	if err != nil {
		t.Fatal(err)
	}
	defer resources.close()
	var mihomo struct {
		AllowLAN  bool   `yaml:"allow-lan"`
		Address   string `yaml:"bind-address"`
		Redir     int    `yaml:"redir-port"`
		Mark      int    `yaml:"routing-mark"`
		Listeners []struct {
			Name, Type, Listen string
			Port               int
		}
		DNS struct {
			Enable bool
			Listen string
		}
	}
	if err := yaml.Unmarshal(resources.mihomo, &mihomo); err != nil {
		t.Fatal(err)
	}
	if mihomo.AllowLAN || mihomo.Address != loopback || mihomo.Redir != 0 || mihomo.Mark != 0x162 {
		t.Fatalf("gateway rendering changed loopback scope or kept imported inbounds: %+v", mihomo)
	}
	if len(mihomo.Listeners) != 1 || mihomo.Listeners[0].Name != "mimox-gateway" || mihomo.Listeners[0].Type != "redir" ||
		mihomo.Listeners[0].Port != 7892 || mihomo.Listeners[0].Listen != "0.0.0.0" {
		t.Fatalf("gateway listeners = %+v", mihomo.Listeners)
	}
	if !mihomo.DNS.Enable || mihomo.DNS.Listen != "0.0.0.0:1053" {
		t.Fatalf("gateway DNS = %+v", mihomo.DNS)
	}

	// Without a gateway the same profile stays loopback-only.
	plain, err := renderWithGateway(t, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.close()
	if strings.Contains(string(plain.mihomo), "mimox-gateway") || strings.Contains(string(plain.mihomo), "listeners") ||
		!strings.Contains(string(plain.mihomo), "routing-mark: 9") {
		t.Fatal("gateway inbound rendered without a gateway, or the profile's own mark was changed")
	}
}

func TestGatewayDNSNeedsProfileNameservers(t *testing.T) {
	for _, cfg := range []catalog.Config{
		{"mixed-port": 7890},
		{"mixed-port": 7890, "dns": catalog.Config{"enable": true}},
	} {
		if _, err := renderWithGateway(t, cfg, &Gateway{RedirPort: 7892, DNSPort: 1053, RoutingMark: 1}); err == nil {
			t.Fatalf("DNS redirect rendered without nameservers: %v", cfg)
		}
	}
	resources, err := renderWithGateway(t, catalog.Config{"mixed-port": 7890}, &Gateway{RedirPort: 7892, RoutingMark: 1})
	if err != nil {
		t.Fatalf("gateway without DNS redirect: %v", err)
	}
	resources.close()
}

func TestEnableGatewayValidates(t *testing.T) {
	adapter, err := New(t.TempDir(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "linux" {
		if err := adapter.EnableGateway(Gateway{RedirPort: 7892, RoutingMark: 1}); err == nil {
			t.Fatal("gateway enabled off Linux")
		}
		return
	}
	for _, bad := range []Gateway{
		{RedirPort: 0, RoutingMark: 1},
		{RedirPort: 7892, DNSPort: 7892, RoutingMark: 1},
		{RedirPort: 7892, DNSPort: 70000, RoutingMark: 1},
		{RedirPort: 7892, RoutingMark: 1 << 31},
	} {
		if err := adapter.EnableGateway(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if err := adapter.EnableGateway(Gateway{RedirPort: 7892, DNSPort: 1053, RoutingMark: 0x162}); err != nil || adapter.gatewayPort() != 7892 {
		t.Fatalf("valid gateway: %v", err)
	}
}

func TestGatewayMarksXrayOutbounds(t *testing.T) {
	xrayPlan := func() catalog.Config {
		return catalog.Config{
			"mixed-port": 7890,
			"proxies": []any{catalog.Config{"name": "via Xray", "type": "socks5", "server": "127.0.0.1",
				"port": 20000, "username": "u", "password": "p"}},
			"x-mimox-xray": catalog.Config{
				"inbounds": []any{catalog.Config{"tag": "in-1", "listen": "127.0.0.1", "port": 20000, "protocol": "socks",
					"settings": catalog.Config{"auth": "password", "accounts": []any{catalog.Config{"user": "u", "pass": "p"}}}}},
				"outbounds": []any{
					catalog.Config{"protocol": "freedom"},
					catalog.Config{"protocol": "vless", "streamSettings": catalog.Config{"network": "tcp", "sockopt": catalog.Config{"tcpFastOpen": true}}},
				},
			},
		}
	}
	extract := func(gateway *Gateway) []byte {
		plan, err := compiler.ExtractPlan(xrayPlan(), []compiler.PlanNode{{ID: 1, Name: "via Xray"}})
		if err != nil {
			t.Fatal(err)
		}
		resources, err := render(t.Context(), session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound}, gateway)
		if err != nil {
			t.Fatal(err)
		}
		defer resources.close()
		return resources.xray
	}
	var xray struct {
		Outbounds []struct {
			StreamSettings struct {
				Network string
				Sockopt map[string]any
			}
		}
	}
	if err := json.Unmarshal(extract(&Gateway{RedirPort: 7892, RoutingMark: 0x162}), &xray); err != nil {
		t.Fatal(err)
	}
	for i, outbound := range xray.Outbounds {
		if outbound.StreamSettings.Sockopt["mark"] != float64(0x162) {
			t.Fatalf("outbound %d is not marked: %+v", i, outbound)
		}
	}
	if xray.Outbounds[1].StreamSettings.Network != "tcp" || xray.Outbounds[1].StreamSettings.Sockopt["tcpFastOpen"] != true {
		t.Fatal("marking dropped existing stream settings")
	}
	if strings.Contains(string(extract(nil)), `"mark"`) {
		t.Fatal("Xray outbounds marked without a gateway")
	}
}

// A LAN-only gateway never redirects the router's own traffic, so the
// engines set no mark and need no CAP_NET_ADMIN, even if the profile has one.
func TestGatewayWithoutMarkSetsNone(t *testing.T) {
	cfg := catalog.Config{"mixed-port": 7890, "routing-mark": 9}
	resources, err := renderWithGateway(t, cfg, &Gateway{RedirPort: 7892})
	if err != nil {
		t.Fatal(err)
	}
	defer resources.close()
	if strings.Contains(string(resources.mihomo), "routing-mark") {
		t.Fatalf("unmarked gateway kept a routing mark: %s", resources.mihomo)
	}
	if !strings.Contains(string(resources.mihomo), "mimox-gateway") {
		t.Fatal("gateway inbound missing")
	}
	var plugin any = catalog.Config{"outbounds": []any{catalog.Config{"protocol": "freedom"}}}
	if err := markXrayOutbounds(plugin, &Gateway{RedirPort: 7892}); err != nil {
		t.Fatal(err)
	}
	if data, _ := json.Marshal(plugin); strings.Contains(string(data), "mark") {
		t.Fatalf("unmarked gateway marked Xray: %s", data)
	}
}
