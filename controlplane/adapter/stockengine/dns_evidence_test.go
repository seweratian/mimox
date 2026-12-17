//go:build dnsevidence

// DNS injection evidence (docs/architecture/dns-injection-evidence.md).
// It changes nothing in production: every scenario imports a subscription
// through the catalog, edits it the way the product does, compiles it as
// api.Settings does, prepares it with stock mihomo (-t) and runs it, then
// records three layers: what the source wrote, what the compiler emitted,
// and what the running engine did. The front proxy is a local SOCKS5
// server that records each request and refuses it, and the scenario
// subscriptions point their nameservers at a local DNS recorder. Nothing
// blocks other outbound traffic: scenarios on the default DNS template
// reach public DoH directly, and with dns disabled mihomo uses the system
// resolver. It is a one-off evidence collector, not a regression test:
// a failed prepare or start is written to the record, not failed.
//
//	MIMOX_MIHOMO_BIN=<stock mihomo> MIMOX_DNS_EVIDENCE_OUT=<dir> \
//	  go test -tags dnsevidence -run TestDNSEvidence -count=1 -v ./adapter/stockengine
package stockengine

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/seweratian/mimox/controlplane/adapter/scriptjs"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
)

// recorder keeps what a local fake server saw, in order.
type recorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *recorder) add(s string) { r.mu.Lock(); r.seen = append(r.seen, s); r.mu.Unlock() }
func (r *recorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// fakeFront is a SOCKS5 server that records CONNECT and UDP ASSOCIATE
// requests and refuses them: nothing reaches the target through it.
func fakeFront(t *testing.T) (int, *recorder) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	rec := &recorder{}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				head := make([]byte, 2)
				if _, err := io.ReadFull(c, head); err != nil {
					return
				}
				methods := make([]byte, head[1])
				if _, err := io.ReadFull(c, methods); err != nil {
					return
				}
				_, _ = c.Write([]byte{5, 0})
				req := make([]byte, 4)
				if _, err := io.ReadFull(c, req); err != nil {
					return
				}
				var host string
				switch req[3] {
				case 1:
					b := make([]byte, 4)
					_, _ = io.ReadFull(c, b)
					host = net.IP(b).String()
				case 4:
					b := make([]byte, 16)
					_, _ = io.ReadFull(c, b)
					host = net.IP(b).String()
				case 3:
					n := make([]byte, 1)
					_, _ = io.ReadFull(c, n)
					b := make([]byte, n[0])
					_, _ = io.ReadFull(c, b)
					host = string(b)
				}
				p := make([]byte, 2)
				_, _ = io.ReadFull(c, p)
				cmd := map[byte]string{1: "CONNECT", 3: "UDP-ASSOCIATE"}[req[1]]
				rec.add(fmt.Sprintf("%s %s", cmd, net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(p)))))
				_, _ = c.Write([]byte{5, 1, 0, 1, 0, 0, 0, 0, 0, 0})
			}()
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, rec
}

// fakeDNS answers every query REFUSED and records its name and type.
func fakeDNS(t *testing.T) (int, *recorder) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pc.Close() })
	rec := &recorder{}
	go func() {
		buf := make([]byte, 1500)
		for {
			n, from, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 12 {
				continue
			}
			var labels []string
			i := 12
			for i < n && buf[i] != 0 {
				l := int(buf[i])
				if i+1+l > n {
					break
				}
				labels = append(labels, string(buf[i+1:i+1+l]))
				i += 1 + l
			}
			qtype := uint16(0)
			if i+3 <= n {
				qtype = binary.BigEndian.Uint16(buf[i+1 : i+3])
			}
			rec.add(fmt.Sprintf("%s type=%d", strings.Join(labels, "."), qtype))
			reply := slices.Clone(buf[:n])
			reply[2] |= 0x80
			reply[3] = (reply[3] & 0xf0) | 5
			_, _ = pc.WriteTo(reply, from)
		}
	}()
	return pc.LocalAddr().(*net.UDPAddr).Port, rec
}

type evidenceScenario struct {
	id, title string
	// yaml is the subscription, with FRONT and DNS standing for the local
	// fake servers' ports; empty for the library scenarios.
	yaml string
	// edit applies the user's changes the way the product stores them.
	edit func(t *testing.T, s *catalog.Store, profile int64, nodes map[string]int64, ports [2]int) int64
	// managed changes the app's DNS settings; nil keeps the default.
	managed func(m *compiler.ManagedSettings, ports [2]int)
	// landing is the node the probes send traffic through.
	landing string
	// group is the select group to point at landing ("" to skip).
	group string
	// prepareOnly stops after mihomo -t: the fixture's servers are real.
	prepareOnly bool
}

type evidence struct {
	ID, Title string
	Layer1    struct {
		SourceDNS       any                `json:"sourceDNS"`
		CatalogBaseDNS  any                `json:"catalogBaseDNS"`
		Nodes           []map[string]any   `json:"nodes"`
		Overrides       []catalog.Override `json:"overrides"`
		ManagedDNS      any                `json:"managedDNS"`
		ManagedDNSForce bool               `json:"managedDNSForce"`
	}
	Layer2 struct {
		CompileError *string  `json:"compileError,omitempty"`
		DNS          any      `json:"dns"`
		Proxies      []any    `json:"proxies"`
		Warnings     []string `json:"warnings"`
		Rules        []string `json:"rules"`
	}
	Layer3 struct {
		PrepareError  string   `json:"prepareError,omitempty"`
		RenderedDNS   any      `json:"renderedDNS,omitempty"`
		ActivateError string   `json:"activateError,omitempty"`
		RuntimeConfig any      `json:"runtimeConfigs,omitempty"`
		DNSQueryAPI   any      `json:"dnsQueryAPI,omitempty"`
		TCPProbe      string   `json:"tcpProbe,omitempty"`
		FrontAfterTCP []string `json:"frontAfterTCP"`
		DNSAfterTCP   []string `json:"localDNSAfterTCP"`
		UDPProbe      string   `json:"udpProbe,omitempty"`
		FrontSaw      []string `json:"frontSaw"`
		LocalDNSSaw   []string `json:"localDNSSaw"`
		EngineLogs    []string `json:"engineLogs"`
	}
}

func evidenceNodeSpec(name, server string, extra string) string {
	return fmt.Sprintf("  - {name: %s, type: ss, server: %s, port: 8388, cipher: aes-128-gcm, password: evidence, udp: true%s}\n", name, server, extra)
}

const evidenceFront = "  - {name: Front, type: socks5, server: 127.0.0.1, port: FRONT, udp: true}\n"

// dnsBlock is a subscription dns section whose servers are the local
// recorder; extra lines are appended inside it.
func dnsBlock(extra string) string {
	return "dns:\n  enable: true\n  ipv6: false\n  enhanced-mode: fake-ip\n  fake-ip-range: 198.18.0.1/16\n  respect-rules: true\n" +
		"  default-nameserver: [127.0.0.1:DNS]\n  nameserver: [127.0.0.1:DNS]\n" + extra
}

const evidenceGroups = "proxy-groups:\n  - {name: Main, type: select, proxies: [Landing, Front, DIRECT]}\nrules:\n  - MATCH,Main\n"

func evidenceScenarios() []evidenceScenario {
	psn := "  proxy-server-nameserver: [127.0.0.1:DNS]\n"
	sub := func(dns, landingExtra string) string {
		return "proxies:\n" + evidenceFront + evidenceNodeSpec("Landing", "land.mimox.test", landingExtra) + dns + evidenceGroups
	}
	patchDialer := func(t *testing.T, s *catalog.Store, _ int64, nodes map[string]int64, _ [2]int) int64 {
		if err := s.SetNodePatch(t.Context(), nodes["Landing"], catalog.Config{"dialer-proxy": "Front"}); err != nil {
			t.Fatal(err)
		}
		return 0
	}
	override := func(kind, content string) func(*testing.T, *catalog.Store, int64, map[string]int64, [2]int) int64 {
		return func(t *testing.T, s *catalog.Store, profile int64, nodes map[string]int64, ports [2]int) int64 {
			patchDialer(t, s, profile, nodes, ports)
			if _, err := s.SaveOverride(t.Context(), catalog.OverrideSettings{
				Override:  catalog.Override{Name: "evidence", Kind: kind, Content: strings.ReplaceAll(content, "DNSPORT", fmt.Sprint(ports[1]))},
				ProfileID: &profile, Enabled: true,
			}); err != nil {
				t.Fatal(err)
			}
			return 0
		}
	}
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "native_first", "01_yukihasu_sanitized.yaml"))
	if err != nil {
		panic(err)
	}
	return []evidenceScenario{
		{id: "S00", title: "真实机场样例 01_yukihasu_sanitized（无链式）", yaml: string(fixture), prepareOnly: true},
		{id: "S01", title: "普通机场订阅，无链式代理", yaml: sub(dnsBlock(psn), ""), landing: "Landing", group: "Main"},
		{id: "S02", title: "机场原生 dialer-proxy", yaml: sub(dnsBlock(psn), ", dialer-proxy: Front"), landing: "Landing", group: "Main"},
		{id: "S03", title: "用户修改 dialer-proxy（节点补丁）", yaml: sub(dnsBlock(psn), ""), edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S04a", title: "用户创建的链式节点：节点库自有节点 dialer-proxy 指向另一自有节点", landing: "Landing"},
		{id: "S04b", title: "用户创建的链式节点：节点库自有节点内嵌前置（x-front-proxy）", landing: "Landing"},
		{id: "S05", title: "原始订阅没有 DNS（用户链式）", yaml: "proxies:\n" + evidenceFront + evidenceNodeSpec("Landing", "land.mimox.test", "") + evidenceGroups, edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S06", title: "原始订阅 DNS 禁用（用户链式）", yaml: sub("dns:\n  enable: false\n  nameserver: [127.0.0.1:DNS]\n  proxy-server-nameserver: [127.0.0.1:DNS]\n", ""), edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S07", title: "原始 DNS 没有 proxy-server-nameserver（用户链式）", yaml: sub(strings.Replace(dnsBlock(""), "  respect-rules: true\n", "", 1), ""), edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S08", title: "已有精确域名与通配符策略（用户链式）", yaml: sub(dnsBlock(psn+"  proxy-server-nameserver-policy:\n    '+.mimox.test': [127.0.0.1:DNS]\n    'exact.example.test': [127.0.0.1:DNS]\n"), ""), edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S08b", title: "已有策略只覆盖别的域名（用户链式）", yaml: sub(dnsBlock(psn+"  proxy-server-nameserver-policy:\n    'exact.example.test': [127.0.0.1:DNS]\n"), ""), edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S09", title: "存在 geosite 策略（无法静态判断，用户链式）", yaml: sub(dnsBlock(psn+"  proxy-server-nameserver-policy:\n    'geosite:cn': [127.0.0.1:DNS]\n"), ""), edit: patchDialer, landing: "Landing", group: "Main"},
		{id: "S10a", title: "用户覆写显式修改 DNS（yaml_merge，用户链式）", yaml: sub(dnsBlock(psn), ""), edit: override("yaml_merge", "dns:\n  fallback: [127.0.0.1:DNSPORT]\n"), landing: "Landing", group: "Main"},
		{id: "S10b", title: "应用 DNS 设置强制覆盖（DNSForce，用户链式）", yaml: sub(dnsBlock(psn), ""), edit: patchDialer, landing: "Landing", group: "Main",
			managed: func(m *compiler.ManagedSettings, ports [2]int) {
				dns := fmt.Sprintf("127.0.0.1:%d", ports[1])
				m.DNSForce = true
				m.DNS = catalog.Config{"enable": true, "ipv6": false, "enhanced-mode": "fake-ip", "fake-ip-range": "198.18.0.1/16",
					"default-nameserver": []any{dns}, "nameserver": []any{dns}, "proxy-server-nameserver": []any{dns}}
			}},
		{id: "S11", title: "覆写脚本改节点 server 与 dialer-proxy", yaml: sub(dnsBlock(psn), ""), edit: override("script",
			`function main(c) { for (const p of c.proxies) { if (p.name === "Landing") { p.server = "moved.mimox.test"; p["dialer-proxy"] = "Front" } } return c }`), landing: "Landing", group: "Main"},
		{id: "S11b", title: "覆写脚本给未链式的订阅节点加 dialer-proxy", yaml: sub(dnsBlock(psn), ""), edit: func(t *testing.T, s *catalog.Store, profile int64, nodes map[string]int64, ports [2]int) int64 {
			if _, err := s.SaveOverride(t.Context(), catalog.OverrideSettings{Override: catalog.Override{Name: "evidence", Kind: "script",
				Content: `function main(c) { for (const p of c.proxies) { if (p.name === "Landing") { p["dialer-proxy"] = "Front" } } return c }`}, ProfileID: &profile, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			return 0
		}, landing: "Landing", group: "Main"},
		{id: "S12", title: "覆写脚本删除前置代理", yaml: sub(dnsBlock(psn), ""), edit: override("script",
			`function main(c) { c.proxies = c.proxies.filter(p => p.name !== "Front"); for (const p of c.proxies) { delete p["dialer-proxy"] } c["proxy-groups"][0].proxies = ["Landing", "DIRECT"]; return c }`), landing: "Landing", group: "Main"},
	}
}

func TestDNSEvidence(t *testing.T) {
	out := os.Getenv("MIMOX_DNS_EVIDENCE_OUT")
	if out == "" {
		t.Skip("MIMOX_DNS_EVIDENCE_OUT is not set")
	}
	mihomo := resolveStockMihomo(t)
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, sc := range evidenceScenarios() {
		t.Run(sc.id, func(t *testing.T) {
			ev := runEvidence(t, mihomo, sc)
			data, _ := json.MarshalIndent(ev, "", "  ")
			if err := os.WriteFile(filepath.Join(out, sc.id+".json"), data, 0o644); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func runEvidence(t *testing.T, mihomo string, sc evidenceScenario) evidence {
	ctx := t.Context()
	frontPort, front := fakeFront(t)
	dnsPort, localDNS := fakeDNS(t)
	ports := [2]int{frontPort, dnsPort}
	ev := evidence{ID: sc.id, Title: sc.title}

	root := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	var profile int64
	if sc.yaml != "" {
		raw := sc.yaml
		if !sc.prepareOnly {
			raw = strings.NewReplacer("FRONT", fmt.Sprint(frontPort), "DNS", fmt.Sprint(dnsPort)).Replace(raw)
		}
		var doc map[string]any
		if err := yaml.Unmarshal([]byte(raw), &doc); err != nil {
			t.Fatal(err)
		}
		ev.Layer1.SourceDNS = doc["dns"]
		if profile, _, err = store.CreateLocalYAML(ctx, sc.id, []byte(raw), catalog.RefreshOptions{}); err != nil {
			t.Fatal(err)
		}
	} else {
		front := fmt.Sprintf("{name: Front, type: socks5, server: 127.0.0.1, port: %d, udp: true}", frontPort)
		landing := "{name: Landing, type: ss, server: land.mimox.test, port: 8388, cipher: aes-128-gcm, password: evidence, udp: true, dialer-proxy: Front}"
		if sc.id == "S04b" {
			landing = fmt.Sprintf("{name: Landing, type: ss, server: land.mimox.test, port: 8388, cipher: aes-128-gcm, password: evidence, udp: true, %s: %s}", catalog.FrontProxyKey, front)
		}
		specs := []string{landing}
		if sc.id == "S04a" {
			specs = []string{front, landing}
		}
		for _, spec := range specs {
			parsed, err := catalog.ParseSubscription([]byte("proxies:\n  - " + spec + "\n"))
			if err != nil {
				t.Fatal(err)
			}
			lib, _, err := store.AddOwnNode(ctx, parsed.Nodes[0], nil, "auto", true)
			if err != nil {
				t.Fatal(err)
			}
			profile = lib
		}
	}
	snap, err := store.Snapshot(ctx, profile)
	if err != nil {
		t.Fatal(err)
	}
	nodes := map[string]int64{}
	for _, n := range snap.Nodes {
		nodes[n.UpstreamName] = n.ID
	}
	if sc.edit != nil {
		sc.edit(t, store, profile, nodes, ports)
		if snap, err = store.Snapshot(ctx, profile); err != nil {
			t.Fatal(err)
		}
	}
	ev.Layer1.CatalogBaseDNS = snap.Profile.BaseExtra["dns"]
	for _, n := range snap.Nodes {
		ev.Layer1.Nodes = append(ev.Layer1.Nodes, map[string]any{"id": n.ID, "name": n.UpstreamName, "source": n.Source,
			"stale": n.Stale, "spec": n.MihomoSpec, "userPatch": n.UserPatch})
	}
	ev.Layer1.Overrides = snap.Overrides

	managed := compiler.DefaultManagedSettings()
	managed.MixedPort = 0
	if sc.managed != nil {
		sc.managed(&managed, ports)
	}
	ev.Layer1.ManagedDNS, ev.Layer1.ManagedDNSForce = managed.DNS, managed.DNSForce
	compiled, err := compiler.Compile(ctx, snap, compiler.Options{Managed: &managed, Script: scriptjs.Run, LibraryPicker: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range compiled.Warnings {
		ev.Layer2.Warnings = append(ev.Layer2.Warnings, w.Layer+": "+w.Message)
	}
	ev.Layer2.Warnings = append(ev.Layer2.Warnings, compiled.OverrideNotes...)
	if compiled.Error != nil {
		ev.Layer2.CompileError = compiled.Error
		return ev
	}
	ev.Layer2.DNS = compiled.Config["dns"]
	ev.Layer2.Proxies, _ = compiled.Config["proxies"].([]any)
	ev.Layer2.Rules = compiled.Rules

	// Layer 3: stock mihomo.
	adapter, err := New(t.TempDir(), mihomo, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	geo := filepath.Join("..", "..", "cmd", "mimoxd", "geo")
	adapter.SetGeoSeeder(func(dir string) error {
		for _, name := range []string{"GeoSite.dat", "geoip.metadb"} {
			b, err := os.ReadFile(filepath.Join(geo, name))
			if err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
				return err
			}
		}
		return nil
	})
	groups, providers := compiled.Providers()
	identity := session.DeploymentIdentity{NodeIDByName: maps.Clone(compiled.NodeIDByName), GroupProviders: groups, Providers: map[string]session.ProviderMeta{}}
	for _, p := range providers {
		identity.Providers[session.ProviderKey(p.Kind, p.Name)] = session.ProviderMeta{Kind: p.Kind, Name: p.Name, VehicleType: p.VehicleType, Interval: p.Interval}
	}
	cand := session.Candidate{PlanID: *compiled.PlanID, ProfileID: profile, Plan: compiled.Plan, Bindings: compiled.Bindings,
		Unbound: compiled.Unbound, GroupOrder: compiled.Groups, Selections: map[string]session.SelectionIntent{}, Identity: identity}
	dep, err := adapter.Prepare(ctx, cand)
	if err != nil {
		ev.Layer3.PrepareError = err.Error()
		return ev
	}
	if rendered, err := os.ReadFile(dep.ConfigPath); err == nil {
		var doc map[string]any
		if yaml.Unmarshal(rendered, &doc) == nil {
			ev.Layer3.RenderedDNS = doc["dns"]
		}
	}
	if sc.prepareOnly {
		return ev
	}
	dep.GroupOrder, dep.Selections, dep.Identity = cand.GroupOrder, cand.Selections, cand.Identity
	if _, err := adapter.Activate(ctx, dep); err != nil {
		ev.Layer3.ActivateError = err.Error()
		return ev
	}
	logCtx, stopLogs := context.WithCancel(ctx)
	var logMu sync.Mutex
	go func() {
		_ = adapter.StreamLogs(logCtx, dep.ID, func(level, msg string) {
			logMu.Lock()
			ev.Layer3.EngineLogs = append(ev.Layer3.EngineLogs, level+": "+msg)
			logMu.Unlock()
		})
	}()
	time.Sleep(300 * time.Millisecond)
	ev.Layer3.RuntimeConfig = controllerGet(dep, "/configs")
	if sc.group != "" {
		if err := adapter.Select(ctx, sc.group, sc.landing); err != nil {
			t.Logf("select: %v", err)
		}
	} else {
		for _, g := range compiled.Groups {
			_ = adapter.Select(ctx, g, sc.landing)
		}
	}
	// TCP through the landing node: the delay test dials it.
	if ms, err := adapter.Delay(ctx, dep.ID, sc.landing, "http://probe.mimox.test/", 4*time.Second); err != nil {
		ev.Layer3.TCPProbe = "error: " + err.Error()
	} else {
		ev.Layer3.TCPProbe = fmt.Sprintf("ok %d ms", ms)
	}
	time.Sleep(2 * time.Second)
	ev.Layer3.FrontAfterTCP, ev.Layer3.DNSAfterTCP = front.list(), localDNS.list()
	// UDP through the landing node: a SOCKS5 UDP ASSOCIATE on the mixed port.
	ev.Layer3.UDPProbe = udpProbe(dep.MixedPort)
	time.Sleep(4 * time.Second)
	ev.Layer3.DNSQueryAPI = controllerGet(dep, "/dns/query?name=land.mimox.test&type=A")
	time.Sleep(500 * time.Millisecond)
	stopLogs()
	ev.Layer3.FrontSaw, ev.Layer3.LocalDNSSaw = front.list(), localDNS.list()
	logMu.Lock()
	ev.Layer3.EngineLogs = slices.Clone(ev.Layer3.EngineLogs)
	logMu.Unlock()
	return ev
}

func controllerGet(dep session.Deployment, path string) any {
	req, _ := http.NewRequest(http.MethodGet, "http://"+dep.ControllerAddr+path, nil)
	req.Header.Set("Authorization", "Bearer "+dep.ControllerSecret)
	resp, err := (&http.Client{Timeout: 8 * time.Second}).Do(req)
	if err != nil {
		return "error: " + err.Error()
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var v any
	if json.Unmarshal(body, &v) != nil {
		return fmt.Sprintf("%d %s", resp.StatusCode, body)
	}
	return v
}

// udpProbe opens a SOCKS5 UDP association on mihomo's mixed port and sends
// one datagram to 192.0.2.53:53, which the MATCH rule sends to the landing node.
func udpProbe(port int) string {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 3*time.Second)
	if err != nil {
		return "error: " + err.Error()
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(6 * time.Second))
	if _, err := c.Write([]byte{5, 1, 0}); err != nil {
		return "error: " + err.Error()
	}
	b := make([]byte, 2)
	if _, err := io.ReadFull(c, b); err != nil {
		return "error: " + err.Error()
	}
	if _, err := c.Write([]byte{5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return "error: " + err.Error()
	}
	reply := make([]byte, 10)
	if _, err := io.ReadFull(c, reply); err != nil {
		return "error: " + err.Error()
	}
	if reply[1] != 0 {
		return fmt.Sprintf("associate refused: %d", reply[1])
	}
	relay := &net.UDPAddr{IP: net.IP(reply[4:8]), Port: int(binary.BigEndian.Uint16(reply[8:10]))}
	if relay.IP.IsUnspecified() {
		relay.IP = net.IPv4(127, 0, 0, 1)
	}
	u, err := net.DialUDP("udp", nil, relay)
	if err != nil {
		return "error: " + err.Error()
	}
	defer u.Close()
	query := []byte{0x12, 0x34, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0, 5, 'p', 'r', 'o', 'b', 'e', 4, 't', 'e', 's', 't', 0, 0, 1, 0, 1}
	packet := append([]byte{0, 0, 0, 1, 192, 0, 2, 53, 0, 53}, query...)
	if _, err := u.Write(packet); err != nil {
		return "error: " + err.Error()
	}
	_ = u.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := u.Read(make([]byte, 1500)); err != nil {
		return "sent; no answer: " + err.Error()
	}
	return "sent; answered"
}
