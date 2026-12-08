package winsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

type fakeService struct {
	mu       sync.Mutex
	dialErr  error
	version  string
	ndis     bool
	running  bool
	only     bool
	proxify  bool
	stopped  string
	lastReq  *Request
	requests []Request
	failCmd  map[string]string
}

func newFakeService() *fakeService {
	return &fakeService{version: ProtocolVersion, ndis: true}
}

func (f *fakeService) handle(req Request) Response {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := req
	f.lastReq = &copied
	f.requests = append(f.requests, copied)
	resp := func(ok bool, errMsg string) Response {
		return Response{
			OK:      ok,
			Error:   errMsg,
			Running: f.running,
			Only:    f.only,
			Proxify: f.proxify,
			Stopped: f.stopped,
			Version: f.version,
			Ndis:    f.ndis,
		}
	}
	if msg, bad := f.failCmd[req.Cmd]; bad {
		return resp(false, msg)
	}
	switch req.Cmd {
	case "status":
		return resp(true, "")
	case "start":
		if f.proxify {
			return resp(false, "process proxy is running")
		}
		f.running = true
		f.only = req.Tun != nil && req.Tun.Only
		f.stopped = ""
		return resp(true, "")
	case "stop":
		f.running = false
		f.only = false
		f.proxify = false
		f.stopped = ""
		return resp(true, "")
	case "proxify":
		if f.running {
			return resp(false, "TUN is running")
		}
		f.proxify = true
		f.stopped = ""
		return resp(true, "")
	case "proxify_stop":
		f.running = false
		f.only = false
		f.proxify = false
		f.stopped = ""
		return resp(true, "")
	default:
		return resp(false, "unknown command")
	}
}

// pipeTransport exercises LineClient JSON-line framing over net.Pipe.
type pipeTransport struct {
	svc *fakeService
}

func (p pipeTransport) Dial(context.Context) (io.ReadWriteCloser, error) {
	p.svc.mu.Lock()
	err := p.svc.dialErr
	p.svc.mu.Unlock()
	if err != nil {
		return nil, err
	}
	clientConn, serverConn := net.Pipe()
	go func() {
		defer serverConn.Close()
		line, err := bufio.NewReader(serverConn).ReadBytes('\n')
		if err != nil {
			return
		}
		var req Request
		if err := json.Unmarshal(line, &req); err != nil {
			b, _ := json.Marshal(Response{OK: false, Error: err.Error()})
			_, _ = serverConn.Write(append(b, '\n'))
			return
		}
		b, _ := json.Marshal(p.svc.handle(req))
		_, _ = serverConn.Write(append(b, '\n'))
	}()
	return clientConn, nil
}

func testDeployment(id string) session.Deployment {
	return session.Deployment{
		ID:                  id,
		PlanID:              "plan-1",
		MixedPort:           17890,
		PrivilegedSocksPort: 17891,
		PrivilegedSocksUser: "user_0123456789abcdef",
		PrivilegedSocksPass: "pass_0123456789abcdef0123",
	}
}

func newTestAdapter(t *testing.T, svc *fakeService) *Adapter {
	t.Helper()
	a, err := NewWithClient(t.TempDir(), LineClient{Transport: pipeTransport{svc: svc}})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestCapabilitiesAndErrorClassification(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)

	caps := a.Capabilities(t.Context())
	if !caps.ServiceAvailable || caps.ServiceVersion != "5" || !caps.TunSupported || !caps.ProxifierSupported || !caps.NdisAvailable || caps.Reason != "" {
		t.Fatalf("healthy capabilities = %+v", caps)
	}

	svc.dialErr = ErrServiceNotInstalled
	if caps := a.Capabilities(t.Context()); caps.ServiceAvailable || caps.Reason != "ServiceNotInstalled" {
		t.Fatalf("not installed = %+v", caps)
	}
	fact, err := a.Observe(t.Context(), nil, nil)
	if err != nil || fact.Observed != session.ResourceUnavailable || fact.Reason == nil || fact.Reason.Code != "ServiceNotInstalled" {
		t.Fatalf("observe uninstalled = %+v, %v", fact, err)
	}
	// Release on uninstalled service is non-fatal so stop/shutdown never stall.
	rel, err := a.Release(t.Context())
	if err != nil || rel.Observed != session.ResourceUnavailable || rel.Owner != session.OwnerNone {
		t.Fatalf("release uninstalled = %+v, %v", rel, err)
	}

	svc.dialErr = ErrAccessDenied
	if caps := a.Capabilities(t.Context()); caps.ServiceAvailable || caps.Reason != "AccessDenied" {
		t.Fatalf("access denied = %+v", caps)
	}

	svc.dialErr = nil
	svc.version = "4"
	if caps := a.Capabilities(t.Context()); !caps.ServiceAvailable || caps.ServiceVersion != "4" || caps.TunSupported || caps.Reason != "ProtocolMismatch" {
		t.Fatalf("protocol mismatch = %+v", caps)
	}
	if fact, err := a.Apply(t.Context(), testDeployment("d1"), session.PrivilegedIntent{Mode: session.PrivilegedTun}); err == nil || fact.Reason == nil || fact.Reason.Code != "ProtocolMismatch" {
		t.Fatalf("apply version mismatch = %+v, %v", fact, err)
	}

	svc.version = ProtocolVersion
	svc.ndis = false
	if fact, err := a.Apply(t.Context(), testDeployment("d1"), session.PrivilegedIntent{Mode: session.PrivilegedProxify}); err == nil || fact.Observed != session.ResourceUnavailable || fact.Reason == nil || fact.Reason.Code != "DriverUnavailable" {
		t.Fatalf("apply proxify without ndis = %+v, %v", fact, err)
	}
}

func TestTunTunOnlyProxifyLifecycleAndAntiLoopRules(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")

	// Start full TUN with user rule.
	tunIntent := session.PrivilegedIntent{
		Mode:  session.PrivilegedTun,
		Stack: "gvisor",
		MTU:   1400,
		IPv6:  true,
		Rules: []session.PrivilegedRule{
			{Kind: "name", Pattern: "Game.exe", Action: "core", Children: true},
		},
	}
	fact, err := a.Apply(t.Context(), dep, tunIntent)
	if err != nil || fact.Observed != session.ResourceOn || fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-1" {
		t.Fatalf("apply tun = %+v, %v", fact, err)
	}
	// Verify defense-in-depth anti-loop rules were prepended before user rules.
	var startReq *Request
	for i := range svc.requests {
		if svc.requests[i].Cmd == "start" {
			startReq = &svc.requests[i]
		}
	}
	if startReq == nil || startReq.Tun == nil || startReq.Tun.CorePort != dep.PrivilegedSocksPort ||
		startReq.Tun.User != dep.PrivilegedSocksUser || startReq.Tun.Pass != dep.PrivilegedSocksPass ||
		startReq.Tun.Only || startReq.Tun.Stack != "gvisor" || startReq.Tun.MTU != 1400 || !startReq.Tun.IPv6 {
		t.Fatalf("start request = %+v", startReq)
	}
	if len(startReq.Tun.Rules) != len(selfPrograms)+1 {
		t.Fatalf("rules = %+v", startReq.Tun.Rules)
	}
	for i, exe := range selfPrograms {
		r := startReq.Tun.Rules[i]
		if r.Kind != "name" || r.Pattern != exe || r.Action != "direct" {
			t.Fatalf("anti-loop rule %d = %+v, want direct %s", i, r, exe)
		}
	}
	if last := startReq.Tun.Rules[len(selfPrograms)]; last.Pattern != "Game.exe" || last.Action != "core" || !last.Children {
		t.Fatalf("user rule = %+v", last)
	}

	// Switch online to tun_only.
	tunOnlyIntent := session.PrivilegedIntent{Mode: session.PrivilegedTunOnly, Rules: tunIntent.Rules}
	fact, err = a.Apply(t.Context(), dep, tunOnlyIntent)
	if err != nil || fact.Target != "tun_only:dep-1" || !svc.only {
		t.Fatalf("apply tun_only = %+v, %v (only=%v)", fact, err, svc.only)
	}

	// Switch online from TUN family to Proxify (must stop TUN first, then proxify).
	proxIntent := session.PrivilegedIntent{Mode: session.PrivilegedProxify, Rules: tunIntent.Rules}
	fact, err = a.Apply(t.Context(), dep, proxIntent)
	if err != nil || fact.Target != "proxify:dep-1" || !svc.proxify || svc.running {
		t.Fatalf("apply proxify = %+v, %v (running=%v proxify=%v)", fact, err, svc.running, svc.proxify)
	}
	if svc.lastReq == nil {
		t.Fatal("missing requests")
	}

	// Switch to off releases cleanly.
	fact, err = a.Apply(t.Context(), dep, session.PrivilegedIntent{Mode: session.PrivilegedOff})
	if err != nil || fact.Observed != session.ResourceOff || fact.Owner != session.OwnerNone || svc.proxify || svc.running {
		t.Fatalf("apply off = %+v, %v", fact, err)
	}
}

func TestExternalOwnershipConflictIsNeverSilentlyOverwritten(t *testing.T) {
	svc := newFakeService()
	svc.running = true // externally started (no receipt in our dataDir)
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")

	fact, err := a.Apply(t.Context(), dep, session.PrivilegedIntent{Mode: session.PrivilegedTun})
	if err == nil || fact.Owner != session.OwnerExternal || fact.Reason == nil || fact.Reason.Code != "ExternalConflict" {
		t.Fatalf("apply over external = %+v, %v", fact, err)
	}
	// Release must leave the externally owned service running.
	rel, err := a.Release(t.Context())
	if err != nil || rel.Owner != session.OwnerExternal || !svc.running {
		t.Fatalf("release external = %+v, %v (running=%v)", rel, err, svc.running)
	}
}

func TestUnexpectedServiceStopReportedAsDegradedDrift(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	dep := testDeployment("dep-1")
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}

	if _, err := a.Apply(t.Context(), dep, intent); err != nil {
		t.Fatal(err)
	}
	// Simulate watchdog stopping mimox-svc because the core stopped answering.
	svc.mu.Lock()
	svc.running = false
	svc.stopped = "core on 127.0.0.1:17891 stopped answering"
	svc.mu.Unlock()

	fact, err := a.Observe(t.Context(), &dep, &intent)
	if err != nil || fact.Observed != session.ResourceOff || fact.Reason == nil ||
		fact.Reason.Code != "ServiceStopped" || !strings.Contains(fact.Reason.Message, "stopped answering") {
		t.Fatalf("observe stopped = %+v, %v", fact, err)
	}
}

func TestValidateIntentRejectsUnsafeInputs(t *testing.T) {
	cases := []session.PrivilegedIntent{
		{Mode: "shell"},
		{Mode: session.PrivilegedTun, Stack: "bad"},
		{Mode: session.PrivilegedTun, MTU: 500},
		{Mode: session.PrivilegedTun, Rules: []session.PrivilegedRule{{Kind: "geoip", Pattern: "cn", Action: "direct"}}},
		{Mode: session.PrivilegedTun, Rules: []session.PrivilegedRule{{Kind: "name", Pattern: "a.exe,DIRECT", Action: "direct"}}},
		{Mode: session.PrivilegedTun, Rules: []session.PrivilegedRule{{Kind: "name", Pattern: "a.exe", Action: "listener"}}},
	}
	for i, tc := range cases {
		if err := ValidateIntent(tc); err == nil {
			t.Errorf("case %d accepted: %+v", i, tc)
		}
	}
	// Verify >508 user rules rejected so total stays <= 512 with anti-loop rules.
	tooMany := make([]session.PrivilegedRule, maxTotalRules-len(selfPrograms)+1)
	for i := range tooMany {
		tooMany[i] = session.PrivilegedRule{Kind: "name", Pattern: "app.exe", Action: "core"}
	}
	if err := ValidateIntent(session.PrivilegedIntent{Mode: session.PrivilegedTun, Rules: tooMany}); err == nil {
		t.Fatal("accepted more than 512 total rules")
	}
	// Confirm ErrUnsupportedPlatform maps cleanly.
	if code, _ := classifyError(errors.Join(ErrUnsupportedPlatform)); code != "Unsupported" {
		t.Fatalf("classify unsupported = %q", code)
	}
}

func TestFailedSwitchKeepsTheReceiptOfTheModeStillRunning(t *testing.T) {
	svc := newFakeService()
	a := newTestAdapter(t, svc)
	intent := session.PrivilegedIntent{Mode: session.PrivilegedTun}
	depA, depB := testDeployment("dep-a"), testDeployment("dep-b")
	if _, err := a.Apply(t.Context(), depA, intent); err != nil {
		t.Fatal(err)
	}

	// The service refuses B and keeps running A.
	svc.mu.Lock()
	svc.failCmd = map[string]string{"start": "core B unreachable"}
	svc.mu.Unlock()
	if _, err := a.Apply(t.Context(), depB, intent); err == nil {
		t.Fatal("failed switch reported success")
	}
	receipt, err := a.loadReceipt()
	if err != nil || receipt == nil || receipt.DeploymentID != "dep-a" || receipt.Target != "tun:dep-a" {
		t.Fatalf("receipt after failed switch = %+v, %v", receipt, err)
	}
	if fact, err := a.Observe(t.Context(), &depA, &intent); err != nil || fact.Observed != session.ResourceOn ||
		fact.Owner != session.OwnerMimoX || fact.Target != "tun:dep-a" {
		t.Fatalf("restored A = %+v, %v", fact, err)
	}

	// If the refused start also stopped the service, nothing is owned.
	svc.mu.Lock()
	svc.running = false
	svc.mu.Unlock()
	if _, err := a.Apply(t.Context(), depB, intent); err == nil {
		t.Fatal("failed start reported success")
	}
	if receipt, err := a.loadReceipt(); err != nil || receipt != nil {
		t.Fatalf("receipt with the service off = %+v, %v", receipt, err)
	}
}
