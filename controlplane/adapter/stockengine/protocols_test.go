package stockengine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/policy"
	"github.com/seweratian/mimox/controlplane/session"
)

// protocolSample is one node as a user imports it, and the Xray inbound that
// serves it. The port in Node is replaced by a free one.
type protocolSample struct {
	Name   string         `json:"name"`
	Node   string         `json:"node"`
	Server catalog.Config `json:"server"`
	// Engines are those that must be able to run the node.
	Engines []string `json:"engines"`
}

// TestStockProtocols imports each sample, compiles it for every engine that
// can run it and sends TCP and UDP through the deployment. The server
// redirects everything to the local targets, so an answer proves the traffic
// went through it.
func TestStockProtocols(t *testing.T) {
	mihomo, xray := os.Getenv("MIMOX_MIHOMO_BIN"), os.Getenv("MIMOX_XRAY_BIN")
	if mihomo == "" || xray == "" {
		t.Skip("set MIMOX_MIHOMO_BIN and MIMOX_XRAY_BIN")
	}
	data, err := os.ReadFile(filepath.Join("testdata", "protocols.json"))
	if err != nil {
		t.Fatal(err)
	}
	var samples []protocolSample
	if err := json.Unmarshal(data, &samples); err != nil {
		t.Fatal(err)
	}
	target := startTarget(t)
	for _, s := range samples {
		t.Run(s.Name, func(t *testing.T) {
			node := startProtocolServer(t, xray, s, target)
			for _, engine := range s.Engines {
				t.Run(engine, func(t *testing.T) {
					testProtocol(t, mihomo, xray, node, engine)
				})
			}
		})
	}
}

func testProtocol(t *testing.T, mihomo, xray string, node catalog.SubscriptionNode, engine string) {
	ctx := t.Context()
	a, err := New(t.TempDir(), mihomo, xray, Options{})
	if err != nil {
		t.Fatal(err)
	}
	deployment, err := a.Prepare(ctx, protocolCandidate(t, node, engine))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Activate(ctx, deployment); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	proxy := net.JoinHostPort(shared.Loopback, strconv.Itoa(deployment.MixedPort))
	// A tunnel may drop what arrives before its handshake is done.
	for name, probe := range map[string]func(string) error{"TCP": probeTCP, "UDP": probeUDP} {
		var err error
		for range 4 {
			if err = probe(proxy); err == nil {
				break
			}
		}
		if err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// protocolCandidate compiles the node in a library of its own and routes
// everything to it.
func protocolCandidate(t *testing.T, node catalog.SubscriptionNode, engine string) session.Candidate {
	t.Helper()
	ctx, root := t.Context(), t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	library, id, err := store.AddOwnNode(ctx, node, nil, engine, true)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := store.Snapshot(ctx, library)
	if err != nil {
		t.Fatal(err)
	}
	compiled, err := compiler.Compile(ctx, snapshot, compiler.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if compiled.Error != nil {
		t.Fatal(*compiled.Error)
	}
	name := compiled.NameByNodeID[id]
	config := catalog.Config{
		"mixed-port": 7890, "ipv6": false, "dns": catalog.Config{"enable": false},
		"proxies": compiled.Config["proxies"], "rules": []any{"MATCH," + name},
	}
	plugin, onXray := compiled.Config["x-mimox-xray"]
	if onXray != (engine == "xray" || engine == "auto" && node.Spec == nil) {
		t.Fatalf("compiled for the wrong engine, want %s", engine)
	}
	var nodes []compiler.PlanNode
	if onXray {
		config["x-mimox-xray"] = plugin
		nodes = []compiler.PlanNode{{ID: id, Name: name}}
	}
	plan, err := compiler.ExtractPlan(config, nodes)
	if err != nil {
		t.Fatal(err)
	}
	return session.Candidate{PlanID: plan.ID, Plan: plan.Body, Bindings: plan.Bindings, Unbound: plan.Unbound}
}

// startProtocolServer runs the sample's inbound on a free port and returns
// the node that reaches it.
func startProtocolServer(t *testing.T, xray string, s protocolSample, target string) catalog.SubscriptionNode {
	t.Helper()
	// Protocols differ in the transport they listen on: take a port free on both.
	port, held, err := shared.ReservePort(t.Context(), &net.ListenConfig{}, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range held {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	inbound := catalog.Config{"listen": shared.Loopback, "port": port}
	for key, value := range s.Server {
		inbound[key] = value
	}
	config, err := json.Marshal(catalog.Config{
		"log":      catalog.Config{"loglevel": "info"},
		"inbounds": []any{inbound},
		// Xray keeps a server's clients out of private networks by default; the
		// target is one.
		"outbounds": []any{catalog.Config{"protocol": "freedom", "settings": catalog.Config{"redirect": target, "finalRules": []any{catalog.Config{"action": "allow"}}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(xray, "run", "-config", "stdin:")
	cmd.Stdin = bytes.NewReader(config)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	started := make(chan string, 1)
	go func() {
		var seen strings.Builder
		lines := bufio.NewScanner(stdout)
		for lines.Scan() {
			fmt.Fprintln(&seen, lines.Text())
			if strings.Contains(lines.Text(), " started") {
				started <- ""
				_, _ = io.Copy(io.Discard, stdout)
				return
			}
		}
		started <- seen.String()
	}()
	select {
	case output := <-started:
		if output != "" {
			t.Fatalf("server exited: %s", output)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("server did not start")
	}

	text := strings.ReplaceAll(s.Node, "{port}", strconv.Itoa(port))
	nodes, _, err := catalog.ParseNodeImport(text, func(spec catalog.Config) catalog.Config {
		outbound, _ := policy.XrayFor(spec)
		return outbound
	})
	if err != nil || len(nodes) != 1 {
		t.Fatalf("import: %d nodes, %v", len(nodes), err)
	}
	return nodes[0]
}

const probeText = "mimox-protocol-probe"

// startTarget answers HTTP and UDP on one loopback port.
func startTarget(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, probeText)
	}))
	t.Cleanup(server.Close)
	address := server.Listener.Addr().String()
	packets, err := net.ListenPacket("udp", address)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { packets.Close() })
	go func() {
		buf := make([]byte, 2048)
		for {
			n, from, err := packets.ReadFrom(buf)
			if err != nil {
				return
			}
			_, _ = packets.WriteTo(buf[:n], from)
		}
	}()
	return address
}

// probeHost exists only behind the sample's server.
const probeHost = "10.9.8.7"

func probeTCP(proxy string) error {
	transport := &http.Transport{Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: proxy}), DisableKeepAlives: true}
	client := http.Client{Timeout: 5 * time.Second, Transport: transport}
	res, err := client.Get("http://" + probeHost)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err == nil && string(body) != probeText {
		err = fmt.Errorf("answer %q", body)
	}
	return err
}

// probeUDP echoes one datagram through a SOCKS5 association.
func probeUDP(proxy string) error {
	control, err := net.DialTimeout("tcp", proxy, 3*time.Second)
	if err != nil {
		return err
	}
	defer control.Close()
	if err := control.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	if _, err := control.Write([]byte{5, 1, 0, 5, 3, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return err
	}
	reply := make([]byte, 2+10)
	if _, err := io.ReadFull(control, reply); err != nil {
		return err
	}
	if !slices.Equal(reply[:6], []byte{5, 0, 5, 0, 0, 1}) {
		return fmt.Errorf("SOCKS5 reply %v", reply)
	}
	relay, err := net.Dial("udp", net.JoinHostPort(shared.Loopback, strconv.Itoa(int(binary.BigEndian.Uint16(reply[10:])))))
	if err != nil {
		return err
	}
	defer relay.Close()
	if err := relay.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	header := append([]byte{0, 0, 0, 1}, net.ParseIP(probeHost).To4()...)
	if _, err := relay.Write(append(append(header, 0, 80), probeText...)); err != nil {
		return err
	}
	buf := make([]byte, 2048)
	n, err := relay.Read(buf)
	if err != nil {
		return err
	}
	if !bytes.HasSuffix(buf[:n], []byte(probeText)) {
		return errors.New("wrong UDP answer")
	}
	return nil
}
