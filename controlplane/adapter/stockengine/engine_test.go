package stockengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

func TestOfflineDelayThroughStockProxy(t *testing.T) {
	bin := os.Getenv("MIMOX_MIHOMO_BIN")
	if bin == "" {
		t.Skip("set MIMOX_MIHOMO_BIN")
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "CONNECT" || r.Host != "probe.invalid:80" {
			t.Errorf("unexpected request %s %s", r.Method, r.Host)
			return
		}
		c, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(3 * time.Second))
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		if _, err := http.ReadRequest(b.Reader); err != nil {
			t.Error(err)
			return
		}
		time.Sleep(10 * time.Millisecond)
		io.WriteString(c, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
	}))
	defer proxy.Close()
	dir := t.TempDir()
	a, err := New(dir, bin, "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	spec := catalog.Config{"name": "demo", "server": "127.0.0.1", "port": proxy.Listener.Addr().(*net.TCPAddr).Port, "type": "http"}
	r := compiler.Result{Nodes: []string{"demo"}, Config: catalog.Config{"proxies": []any{spec}}}
	ms, err := a.OfflineDelay(t.Context(), r, "demo", "http://probe.invalid/204", 3000)
	if err != nil || ms < 1 {
		t.Fatalf("delay %d: %v", ms, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 || a.active() != nil {
		t.Fatal("probe leaked state", files, err)
	}
}

func TestStockRenderingBindsAndSplitsXray(t *testing.T) {
	const id = "9007199254740993"
	proxy := catalog.Config{
		"name": "via Xray", "type": "socks5", "server": "127.0.0.1",
		"port": 20000, "username": "check", "password": "check",
	}
	xray := catalog.Config{
		"inbounds": []any{catalog.Config{
			"tag": "in-1", "listen": "127.0.0.1", "port": 20000, "protocol": "socks",
			"settings": catalog.Config{"auth": "password", "accounts": []any{catalog.Config{"user": "check", "pass": "check"}}},
		}},
		"outbounds": []any{catalog.Config{"protocol": "freedom"}},
	}
	cfg := catalog.Config{
		"mixed-port": 7890, "allow-lan": true, "port": 10092, "dns": catalog.Config{"listen": "0.0.0.0:10093"},
		"proxies": []any{proxy}, "x-mimox-xray": xray,
	}
	plan, err := compiler.ExtractPlan(cfg, []compiler.PlanNode{{ID: 9007199254740993, Name: "via Xray"}})
	if err != nil {
		t.Fatal(err)
	}
	resources, err := shared.Render(t.Context(), session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer resources.Close()
	var mihomo struct {
		AllowLAN bool   `yaml:"allow-lan"`
		Mixed    int    `yaml:"mixed-port"`
		Port     int    `yaml:"port"`
		Address  string `yaml:"bind-address"`
		Control  string `yaml:"external-controller"`
		Secret   string `yaml:"secret"`
		MimoX    any    `yaml:"x-mimox-xray"`
		Proxies  []struct {
			Port               int
			Username, Password string
		}
		DNS struct{ Listen string }
	}
	if err := yaml.Unmarshal(resources.Mihomo, &mihomo); err != nil {
		t.Fatal(err)
	}
	ep := resources.Endpoints[0]
	if mihomo.Control != resources.Controller || mihomo.Secret == "" || mihomo.Port != 0 || mihomo.MimoX != nil || mihomo.AllowLAN || mihomo.Address != "127.0.0.1" || mihomo.DNS.Listen != "" {
		t.Fatalf("headless renderer exposed unscoped listeners or private keys")
	}
	if mihomo.Mixed != resources.Mixed || mihomo.Mixed == 0 || mihomo.Mixed == ep.Port || ep.Port == 20000 || ep.User == "check" || ep.Password == "check" {
		t.Fatal("renderer did not allocate distinct runtime bindings")
	}
	var plugin struct {
		Inbounds []struct {
			Port     int `json:"port"`
			Settings struct {
				Accounts []struct{ User, Pass string } `json:"accounts"`
			} `json:"settings"`
		} `json:"inbounds"`
	}
	if err := json.Unmarshal(resources.Xray, &plugin); err != nil {
		t.Fatal(err)
	}
	inbound := plugin.Inbounds[0]
	if p := mihomo.Proxies[0]; p.Port != inbound.Port || p.Username != inbound.Settings.Accounts[0].User || p.Password != inbound.Settings.Accounts[0].Pass {
		t.Fatal("Xray and mihomo slots differ")
	}
	if plan.Bindings["xray."+id+".port"] != 20000 {
		t.Fatal("compiler's preview bindings were overwritten")
	}
}

func TestUnboundPlanIsRejected(t *testing.T) {
	_, err := shared.Render(t.Context(), session.Candidate{PlanID: "invalid", Unbound: []string{"xray.1.port"}}, nil, false)
	if err == nil {
		t.Fatal("unbound runtime plan was accepted")
	}
}

func TestSOCKSReadinessAuthenticatesOwnedInbound(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	serverResult := make(chan error, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			serverResult <- err
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(time.Second))
		buffer := make([]byte, 3)
		if _, err = io.ReadFull(conn, buffer); err != nil {
			serverResult <- err
			return
		}
		if _, err = conn.Write([]byte{5, 2}); err != nil {
			serverResult <- err
			return
		}
		buffer = make([]byte, len([]byte{1, 4, 'u', 's', 'e', 'r', 4, 'p', 'a', 's', 's'}))
		if _, err = io.ReadFull(conn, buffer); err != nil {
			serverResult <- err
			return
		}
		response := byte(1)
		if string(buffer) == "\x01\x04user\x04pass" {
			response = 0
		}
		_, err = conn.Write([]byte{1, response})
		serverResult <- err
	}()
	endpoint := shared.SOCKSEndpoint{Port: listener.Addr().(*net.TCPAddr).Port, User: "user", Password: "pass"}
	if err = shared.ProbeSOCKS(t.Context(), endpoint); err != nil {
		t.Fatal(err)
	}
	if err = <-serverResult; err != nil {
		t.Fatal(err)
	}
}

func TestOwnedChildIsReaped(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestOwnedChildFixture$")
	cmd.Env = append(os.Environ(), "MIMOX_TEST_OWNED_CHILD=1")
	child, err := startChild(cmd)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = child.stop(ctx); err != nil {
		t.Fatal(err)
	}
	if child.running() {
		t.Fatal("stop returned before cmd.Wait")
	}
}

func TestOwnedChildFixture(t *testing.T) {
	if os.Getenv("MIMOX_TEST_OWNED_CHILD") != "1" {
		return
	}
	for {
		time.Sleep(time.Second)
	}
}

func TestPrivilegedUpstreamInjectsManagedSocksListenerWithoutLeakingCredentials(t *testing.T) {
	cfg := catalog.Config{
		"mixed-port": 7890,
		"allow-lan":  true,
		"listeners": []any{
			catalog.Config{"name": "user-socks", "type": "socks", "port": 1080, "listen": "0.0.0.0"},
		},
		"proxies": []any{
			catalog.Config{"name": "p1", "type": "socks5", "server": "192.0.2.1", "port": 1080},
		},
	}
	plan, err := compiler.ExtractPlan(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	candidate := session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound}

	// Opt-in enabled: keeps unauthenticated mixed-port, strips user listeners,
	// injects one managed loopback SOCKS5 listener with strong credentials.
	res, err := shared.Render(t.Context(), candidate, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()

	var mihomo struct {
		AllowLAN       bool  `yaml:"allow-lan"`
		MixedPort      int   `yaml:"mixed-port"`
		Authentication []any `yaml:"authentication"`
		Listeners      []struct {
			Name   string `yaml:"name"`
			Type   string `yaml:"type"`
			Listen string `yaml:"listen"`
			Port   int    `yaml:"port"`
			UDP    bool   `yaml:"udp"`
			Users  []struct {
				Username string `yaml:"username"`
				Password string `yaml:"password"`
			} `yaml:"users"`
		} `yaml:"listeners"`
	}
	if err := yaml.Unmarshal(res.Mihomo, &mihomo); err != nil {
		t.Fatal(err)
	}
	if mihomo.AllowLAN || mihomo.MixedPort != res.Mixed || len(mihomo.Authentication) != 0 {
		t.Fatalf("mixed-port or loopback isolation broken: %+v", mihomo)
	}
	if len(mihomo.Listeners) != 2 {
		t.Fatalf("listeners = %+v, want the managed listener and the ready probe", mihomo.Listeners)
	}
	if p := mihomo.Listeners[1]; !strings.HasPrefix(p.Name, "mimox-probe-") || p.Listen != "127.0.0.1" || p.UDP || p.Port != res.Probe || len(p.Users) != 0 {
		t.Fatalf("unexpected ready probe: %+v", p)
	}
	l := mihomo.Listeners[0]
	if l.Name != "mimox-privileged-socks" || l.Type != "socks" || l.Listen != "127.0.0.1" || !l.UDP ||
		l.Port != res.PrivPort || l.Port == res.Mixed || len(l.Users) != 1 {
		t.Fatalf("unexpected managed listener: %+v", l)
	}
	u := l.Users[0]
	if u.Username != res.PrivUser || u.Password != res.PrivPass ||
		!validPrivilegedAccount(u.Username) || !validPrivilegedAccount(u.Password) ||
		len(u.Username) < 24 || len(u.Password) < 24 {
		t.Fatalf("invalid privileged credentials: user=%q pass=%q", u.Username, u.Password)
	}

	// Credentials live only on private Deployment and must never appear in DeploymentView JSON.
	view := session.DeploymentView{
		ID:        "dep-1",
		PlanID:    plan.ID,
		ProfileID: 1,
		MixedPort: res.Mixed,
	}
	rawView, err := json.Marshal(view)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawView), res.PrivUser) || strings.Contains(string(rawView), res.PrivPass) ||
		strings.Contains(string(rawView), "privilegedSocks") {
		t.Fatalf("DeploymentView leaked privileged upstream details: %s", rawView)
	}

	// Disabled (default): no privileged listener, only the ready probe.
	plain, err := shared.Render(t.Context(), candidate, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if plain.PrivPort != 0 || plain.PrivUser != "" || plain.PrivPass != "" || strings.Contains(string(plain.Mihomo), "mimox-privileged") {
		t.Fatalf("disabled privileged upstream rendered a listener: port=%d\n%s", plain.PrivPort, plain.Mihomo)
	}
}

func TestManagedListeners(t *testing.T) {
	cfg := catalog.Config{"mixed-port": 7890, "allow-lan": true, "listeners": []any{catalog.Config{"name": "untrusted"}}, "rules": []any{"MATCH,DIRECT"}}
	plan, err := compiler.ExtractPlan(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var held []io.Closer
	release := func() (err error) {
		for _, c := range held {
			err = errors.Join(err, c.Close())
		}
		held = nil
		return err
	}
	defer release()
	next := func() int {
		port, ports, err := shared.ReservePort(t.Context(), &net.ListenConfig{}, true)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, ports...)
		return port
	}
	in := session.Inbounds{Mixed: next(), HTTP: next(), SOCKS: next(), Address: "192.168.42.123", User: "fixture", Password: "test-only"}
	candidate := session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Inbounds: in}
	hosted, err := shared.RenderHosted(t.Context(), candidate)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Listeners []struct {
			Name, Listen, Type string
			Port               int
			UDP                bool
			Users              []struct{ Username, Password string }
		}
		Port  int
		Socks int  `yaml:"socks-port"`
		Allow bool `yaml:"allow-lan"`
	}
	if err := yaml.Unmarshal(hosted.Mihomo, &out); err != nil {
		t.Fatal(err)
	}
	if hosted.MixedPort != in.Mixed || out.Allow || out.Port != in.HTTP || out.Socks != in.SOCKS || len(out.Listeners) != 3 {
		t.Fatal("missing or unexpected listeners")
	}
	for _, l := range out.Listeners {
		if l.Listen != in.Address || l.UDP || len(l.Users) != 1 || l.Users[0].Username != in.User || l.Users[0].Password != in.Password {
			t.Fatal("unprotected listener")
		}
	}
	candidate.Inbounds.Password = ""
	if _, err := shared.RenderHosted(t.Context(), candidate); err == nil {
		t.Fatal("accepted missing password")
	}
	candidate.Inbounds.User = ""
	open, err := shared.RenderHosted(t.Context(), candidate)
	if err != nil || bytes.Count(open.Mihomo, []byte("users: []")) != 3 {
		t.Fatalf("sharing without an account must say so to mihomo: %v\n%s", err, open.Mihomo)
	}
	candidate.Inbounds = in
	if _, err := shared.Render(t.Context(), candidate, &shared.Gateway{RedirPort: in.HTTP}, false); err == nil {
		t.Fatal("accepted gateway collision")
	}
	if bin := os.Getenv("MIMOX_MIHOMO_BIN"); bin != "" {
		if err := release(); err != nil {
			t.Fatal(err)
		}
		testLiveListeners(t, bin, candidate)
		candidate.Inbounds.User, candidate.Inbounds.Password = "", ""
		testLiveListeners(t, bin, candidate)
		testVanishedLAN(t, bin, candidate)
	}
}

// A rollback may start a deployment whose LAN address a network change took
// away: it runs without sharing.
func testVanishedLAN(t *testing.T, bin string, candidate session.Candidate) {
	candidate.Inbounds.Address = "10.255.255.254"
	a, err := New(t.TempDir(), bin, "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	d, err := a.Prepare(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activate(ctx, d); err != nil {
		t.Fatal(err)
	}
	defer a.Stop(ctx)
	if obs, err := a.Observe(ctx); err != nil || !obs.Running {
		t.Fatalf("a vanished LAN address broke the session: %+v %v", obs, err)
	}
}

// Exercise the exact stock config without exposing a test proxy to the LAN.
func testLiveListeners(t *testing.T, bin string, candidate session.Candidate) {
	ctx := t.Context()
	a, err := New(t.TempDir(), bin, "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	d, err := a.Prepare(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	const host = "127.0.0.2"
	data = bytes.ReplaceAll(data, []byte(d.LANAddress), []byte(host))
	d.LANAddress = host
	d.ConfigSHA256 = artifactDigest(data)
	if err := os.WriteFile(d.ConfigPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activate(ctx, d); err != nil {
		t.Fatal(err)
	}
	defer a.Stop(ctx)
	lan := false
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		snap, err := a.Connections(ctx, d.ID)
		if err != nil {
			t.Error(err)
		}
		lan = slices.ContainsFunc(snap.Connections, func(c session.ConnectionInfo) bool { return c.LAN })
		w.WriteHeader(204)
	}))
	defer target.Close()
	for _, tc := range []struct {
		scheme string
		port   int
	}{{"http", d.HTTPPort}, {"socks5", d.SocksPort}, {"http", d.MixedPort}, {"socks5", d.MixedPort}} {
		for _, test := range []struct {
			ip   string
			user *url.Userinfo
			ok   bool
		}{
			{shared.Loopback, nil, true}, {host, nil, candidate.Inbounds.User == ""}, {host, url.UserPassword("fixture", "wrong"), candidate.Inbounds.User == ""}, {host, url.UserPassword("fixture", "test-only"), true},
		} {
			proxy := &url.URL{Scheme: tc.scheme, Host: net.JoinHostPort(test.ip, strconv.Itoa(tc.port)), User: test.user}
			tr := &http.Transport{Proxy: http.ProxyURL(proxy), DisableKeepAlives: true}
			client := http.Client{Timeout: 3 * time.Second, Transport: tr}
			res, err := client.Get(target.URL)
			if res != nil {
				res.Body.Close()
			}
			if ok := err == nil && res.StatusCode == 204; ok != test.ok {
				t.Fatalf("%s %s want success=%t, got %v %v", tc.scheme, proxy.Host, test.ok, res, err)
			}
			if test.ok && lan != (test.ip == host) {
				t.Fatalf("%s %s marked as another device: %t", tc.scheme, proxy.Host, lan)
			}
		}
	}
}

func TestProbeExitAsksThroughTheNode(t *testing.T) {
	bin := os.Getenv("MIMOX_MIHOMO_BIN")
	if bin == "" {
		t.Skip("set MIMOX_MIHOMO_BIN")
	}
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, b, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(3 * time.Second))
		io.WriteString(c, "HTTP/1.1 200 OK\r\n\r\n")
		if _, err := http.ReadRequest(b.Reader); err != nil {
			t.Error(err)
			return
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\nCf-Meta-Ip: 203.0.113.9\r\nCf-Meta-Country: JP\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
	}))
	defer node.Close()
	endpoints := exitEndpoints
	exitEndpoints = []string{"http://exit.invalid/"}
	defer func() { exitEndpoints = endpoints }()
	dir := t.TempDir()
	a, err := New(dir, bin, "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	spec := catalog.Config{"name": "demo", "server": "127.0.0.1", "port": node.Listener.Addr().(*net.TCPAddr).Port, "type": "http"}
	r := compiler.Result{Nodes: []string{"demo"}, Config: catalog.Config{"proxies": []any{spec}}}
	loc, err := a.ProbeExit(t.Context(), r, "demo", 3000)
	if err != nil || loc.IP != "203.0.113.9" || loc.Country != "JP" {
		t.Fatalf("%+v %v", loc, err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("probe leaked state", files, err)
	}
}
