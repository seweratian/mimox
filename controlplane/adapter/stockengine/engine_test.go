package stockengine

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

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
		"proxies": []any{proxy}, "x-mimox-xray": xray, "x-mimox-select": catalog.Config{"GROUP": "via Xray"},
	}
	plan, err := compiler.ExtractPlan(cfg, []compiler.PlanNode{{ID: 9007199254740993, Name: "via Xray"}})
	if err != nil {
		t.Fatal(err)
	}
	resources, err := render(t.Context(), session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer resources.close()
	var mihomo struct {
		AllowLAN bool   `yaml:"allow-lan"`
		Mixed    int    `yaml:"mixed-port"`
		Port     int    `yaml:"port"`
		Address  string `yaml:"bind-address"`
		Control  string `yaml:"external-controller"`
		Secret   string `yaml:"secret"`
		MimoX    any    `yaml:"x-mimox-xray"`
		Select   any    `yaml:"x-mimox-select"`
		Proxies  []struct {
			Port               int
			Username, Password string
		}
		DNS struct{ Listen string }
	}
	if err := yaml.Unmarshal(resources.mihomo, &mihomo); err != nil {
		t.Fatal(err)
	}
	ep := resources.endpoints[0]
	if mihomo.Control != resources.controller || mihomo.Secret == "" || mihomo.Port != 0 || mihomo.MimoX != nil || mihomo.Select != nil || mihomo.AllowLAN || mihomo.Address != "127.0.0.1" || mihomo.DNS.Listen != "" {
		t.Fatalf("headless renderer exposed unscoped listeners or private keys")
	}
	if mihomo.Mixed != resources.mixed || mihomo.Mixed == 0 || mihomo.Mixed == ep.port || ep.port == 20000 || ep.user == "check" || ep.password == "check" {
		t.Fatal("renderer did not allocate distinct runtime bindings")
	}
	var plugin xrayConfig
	if err := json.Unmarshal(resources.xray, &plugin); err != nil {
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
	_, err := render(t.Context(), session.Candidate{PlanID: "invalid", Unbound: []string{"xray.1.port"}}, nil)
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
	endpoint := socksEndpoint{port: listener.Addr().(*net.TCPAddr).Port, user: "user", password: "pass"}
	if err = probeSOCKS(t.Context(), endpoint); err != nil {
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
