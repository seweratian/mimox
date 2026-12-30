package openwrt

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/openwrt/flow"
	"github.com/seweratian/mimox/controlplane/session"
)

// startHelper serves a helper on loopback TCP whose peers are all uid peer;
// the Unix socket and SO_PEERCRED are covered by the netns test on Linux.
func startHelper(t *testing.T, nft *fakeNft, peer uint32) (*HelperServer, *HelperClient, string) {
	t.Helper()
	server := &HelperServer{stateDir: t.TempDir(), runner: nft,
		allowed: func(uid uint32) bool { return uid == 0 || uid == 1000 },
		peer:    func(net.Conn) (uint32, error) { return peer, nil }}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		nft.neverTouchedOthers(t)
	})
	return server, clientTo(t, listener.Addr().String()), listener.Addr().String()
}

func clientTo(t *testing.T, address string) *HelperClient {
	t.Helper()
	client, err := NewHelperClient("/unused", testSpec())
	if err != nil {
		t.Fatal(err)
	}
	client.dial = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", address)
	}
	return client
}

func TestHelperDrivesTheGatewayThroughTheProtocol(t *testing.T) {
	nft := &fakeNft{}
	server, client, _ := startHelper(t, nft, 1000)
	if !client.Capabilities().CaptureSupported {
		t.Fatal("helper with nft is not supported")
	}
	fact, err := client.Apply(t.Context(), deployment)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if fact.Target != client.CaptureTarget(deployment) {
		t.Fatalf("target %q, client expects %q", fact.Target, client.CaptureTarget(deployment))
	}
	if fact, err = client.Observe(t.Context(), &deployment, true); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")

	// A firewall reload drops the table; the next observe reloads it.
	nft.dropTable()
	if fact, err = client.Observe(t.Context(), &deployment, true); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")

	// An outside edit is mixed, a conflict keeps its type across the socket,
	// and only an explicit repair removes the table.
	nft.mu.Lock()
	nft.rules = append(nft.rules, "ip saddr 192.168.1.9 accept")
	nft.mu.Unlock()
	if fact, err = client.Observe(t.Context(), &deployment, true); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMixed, "ExternalConflict")
	if _, err := client.Apply(t.Context(), deployment); !errors.Is(err, ErrConflict) {
		t.Fatalf("apply over an edited table: %v", err)
	}
	if _, err := client.Release(t.Context()); !errors.Is(err, ErrConflict) {
		t.Fatalf("release of an edited table: %v", err)
	}
	if fact, err = client.Repair(t.Context(), "restoreOriginal"); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")

	// The helper's own shutdown removes a table it loaded.
	if _, err := client.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	if fact, err = server.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")
	if nft.present {
		t.Fatal("table left after the helper's release")
	}
}

func TestHelperRefusesOtherUsersBeforeReading(t *testing.T) {
	nft := &fakeNft{}
	_, client, _ := startHelper(t, nft, 1001)
	if client.Capabilities().CaptureSupported {
		t.Fatal("a refused peer was told the gateway is supported")
	}
	fact, err := client.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceUnavailable, session.OwnerNone, "HelperUnavailable")
	if _, err := client.Apply(t.Context(), deployment); !errors.Is(err, errHelperDown) || errors.Is(err, ErrUnsupported) {
		t.Fatalf("apply by a refused peer: %v", err)
	}
	if len(nft.calls) != 0 {
		t.Fatalf("a refused peer reached nft: %v", nft.calls)
	}
}

func TestMissingHelperMakesTheGatewayUnavailable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	client := clientTo(t, address)
	if client.Capabilities().CaptureSupported {
		t.Fatal("no helper, yet supported")
	}
	fact, err := client.Observe(t.Context(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceUnavailable, session.OwnerNone, "HelperUnavailable")
	for name, change := range map[string]func() (session.ResourceFact, error){
		"apply":   func() (session.ResourceFact, error) { return client.Apply(t.Context(), deployment) },
		"release": func() (session.ResourceFact, error) { return client.Release(t.Context()) },
		"repair":  func() (session.ResourceFact, error) { return client.Repair(t.Context(), "keepCurrent") },
	} {
		fact, err := change()
		if !errors.Is(err, errHelperDown) || errors.Is(err, ErrUnsupported) || fact.Reason == nil || fact.Reason.Code != "HelperUnavailable" {
			t.Errorf("%s without a helper = %+v, %v", name, fact, err)
		}
	}
}

func TestHelperRejectsMalformedRequests(t *testing.T) {
	nft := &fakeNft{}
	_, _, address := startHelper(t, nft, 0)
	valid := `"spec":{"routerSelf":true,"lanSubnets":null,"excludeSubnets":null,"managementPorts":null,"ipv4":true,"ipv6":false,"dnsRedirect":false,"redirectPort":7892,"dnsPort":0,"tproxyPort":0,"routingMark":1}`
	for name, line := range map[string]string{
		"old version":   `{"v":0,"op":"capabilities",` + valid + `}`,
		"unknown op":    `{"v":1,"op":"exec",` + valid + `}`,
		"unknown field": `{"v":1,"op":"apply","script":"flush ruleset",` + valid + `}`,
		"unsafe spec":   `{"v":1,"op":"apply",` + strings.Replace(valid, `"tproxyPort":0`, `"tproxyPort":1`, 1) + `}`,
		// One byte too long: what the helper leaves unread could reset the
		// connection before its reply arrives.
		"no newline": fmt.Sprintf("%-*s", maxHelperMessage+1, `{"v":1,"op":"apply",`+valid+`}`),
	} {
		t.Run(name, func(t *testing.T) {
			conn, err := net.Dial("tcp", address)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if !strings.HasSuffix(line, " ") {
				line += "\n"
			}
			if _, err := conn.Write([]byte(line)); err != nil {
				t.Fatal(err)
			}
			var resp helperResponse
			if err := readMessage(conn, &resp); err != nil {
				t.Fatal(err)
			}
			if resp.Kind != "invalid" {
				t.Fatalf("reply = %+v", resp)
			}
		})
	}
	if len(nft.calls) != 0 {
		t.Fatalf("a malformed request reached nft: %v", nft.calls)
	}
}

func TestHelperRejectsCrossVersionBeforeMutation(t *testing.T) {
	server := &HelperServer{}
	basic := testSpec()
	advanced := basic
	advanced.Tun = true
	for _, req := range []helperRequest{
		{Version: HelperProtocol, Spec: advanced, Op: opApply},
		{Version: advancedProtocol, Spec: basic, Op: opRelease},
	} {
		if resp := server.answer(context.Background(), req); resp.Kind != "invalid" || !strings.Contains(resp.Error, "version") {
			t.Fatalf("unexpected reply: %+v", resp)
		}
	}
}

func TestFlowRequestGuards(t *testing.T) {
	spec := testSpec()
	spec.RouterSelf = false
	spec.Flow = true
	spec.TProxyTCP = true
	spec.TProxyPort = 7893
	if _, err := spec.Normalize(); err != nil {
		t.Fatal(err)
	}
	nft := &fakeNft{}
	server := &HelperServer{stateDir: t.TempDir(), runner: nft}
	for _, tc := range []struct {
		v, lease int
		slot     uint8
		reason   string
	}{
		{2, 20, 1, "version"}, {6, 121, 1, "invalid flow"}, {6, 0, 1, "invalid flow"}, {6, 20, 9, "invalid flow"}, {6, 20, 1, "stale flow"},
	} {
		req := helperRequest{Version: tc.v, Spec: spec, Op: opApply, Deployment: strings.Repeat("e", 32), Schedule: &flow.Schedule{Lease: tc.lease, TCP: [128]uint8{tc.slot}}}
		if r := server.answer(context.Background(), req); r.Kind != "invalid" || !strings.Contains(r.Error, tc.reason) {
			t.Fatalf("unexpected reply %+v", r)
		}
	}
	if len(nft.calls) != 0 {
		t.Fatal("invalid schedule reached nft")
	}
}

func TestFlowScopeContract(t *testing.T) {
	s := testSpec()
	s.RouterSelf = false
	s.Flow = true
	s.TProxyTCP = true
	s.TProxyPort = 7893
	if s.protocol() != 6 {
		t.Fatal("changed plain flow protocol")
	}
	s.Interfaces = []string{"lan", "iot_2"}
	s.Processes = []string{"fetch"}
	s.Native = true
	n, err := s.Normalize()
	if err != nil || n.protocol() != 6 {
		t.Fatalf("typed scope: %v", err)
	}
	rules := render(n)
	for _, required := range []string{
		`iifname != "lo" meta mark 0x4d5801 meta priority 4d5a:1-4d5a:8 tcp flags & (fin | syn | rst | ack) == syn meta priority set 4d5d:1`,
		"meta priority 4d5d:1 meta priority set 0",
		"meta priority 4d5e:1-4d5e:8 ip saddr @lan_v4 meta l4proto udp",
		"meta priority 4d5e:1-4d5e:8 meta priority set 0",
	} {
		if !strings.Contains(rules, required) {
			t.Fatal("missing native scope guard", required)
		}
	}
	if strings.Contains(rules, "fetch") || strings.Contains(rules, "iot_2") || strings.Contains(rules, "br-lan") || !strings.Contains(rules, "4d5a:1") || !strings.Contains(rules, "chain local_apps") {
		t.Fatal("unexpected device or process text in nft")
	}
	for _, bad := range [][]string{{"lo"}, {"wan;reboot"}, {"lan", "lan"}, {"/tmp/ip"}, {"mihomo"}, {"0123456789012345"}} {
		s.Interfaces = bad
		if _, e := s.Normalize(); e == nil {
			t.Fatalf("accepted selector %q", bad)
		}
	}
	s.Interfaces = nil
	s.Processes = nil
	s.Native = false
	if strings.Contains(render(s), "4d5d:") || strings.Contains(render(s), "4d5e:") {
		t.Fatal("native hint outside native mode")
	}
	if strings.Contains(render(s), "local_apps") {
		t.Fatal("unexpected router traffic")
	}
}

func TestProcessAndDeviceSelectors(t *testing.T) {
	s := testSpec()
	s.RouterSelf = false
	s.TProxyPort = 7893
	s.Flow = true
	s.TProxyTCP = true
	s.Interfaces = []string{"@br-lan", "iot"}
	s.Processes = []string{"app=1", "app2=8", "weighted"}
	if _, err := s.Normalize(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{{"a=0"}, {"a=9"}, {"a=11"}, {"a=3", "a"}, {"a=2", "a=4"}, {"mihomo=2"}, {"@bad"}} {
		s.Processes = bad
		if _, err := s.Normalize(); err == nil {
			t.Fatal(bad)
		}
	}
	s.Processes = nil
	for _, bad := range []string{"@lo", "@mx-tun", "@../wan", "@", "@dev;ip"} {
		s.Interfaces = []string{bad}
		if _, err := s.Normalize(); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestCapabilitiesKeepsSnapshotAndReconcileRenders(t *testing.T) {
	runner := &fakeNft{}
	server := &HelperServer{stateDir: t.TempDir(), runner: runner}
	spec := testSpec()
	call := func(op string) helperResponse {
		resp := server.answer(context.Background(), helperRequest{Version: spec.protocol(), Op: op, Spec: spec, Deployed: true, Requested: true})
		if resp.Kind != "" {
			t.Fatalf("%s: %v", op, resp)
		}
		return resp
	}
	call(opApply)
	call(opObserve)
	if !server.table.state.present {
		t.Fatal("no table observation")
	}
	server.table.generation = 42
	call(opCapabilities)
	if server.table.generation != 42 {
		t.Fatal("capabilities invalidated observation")
	}
	runner.dropTable()
	call(opObserve)
	if !runner.present || len(runner.rules) == 0 {
		t.Fatal("empty reconciliation")
	}
	call(opRelease)
	if server.table.state.present || runner.present {
		t.Fatal("stale state on release")
	}
}
