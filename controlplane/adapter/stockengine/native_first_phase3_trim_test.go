package stockengine

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// trimSession runs the profile through a real Coordinator on stock mihomo,
// as the daemon does, with a mixed inbound on a free loopback port.
type trimSession struct {
	t       *testing.T
	store   *catalog.Store
	profile int64
	adapter *Adapter
	coord   *session.Coordinator
	mixed   int
	last    session.Receipt
	n       int
}

func newTrimSession(t *testing.T, rawYAML string) *trimSession {
	t.Helper()
	store, profileID := phase3Profile(t, rawYAML)
	phase3Compile(t, store, profileID) // the catalog side runs without mihomo too
	adapter, err := New(t.TempDir(), resolveStockMihomo(t), "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mixed := l.Addr().(*net.TCPAddr).Port
	l.Close()
	coord, err := session.Open(t.Context(), statefile.New(filepath.Join(t.TempDir(), "state.json")), adapter, store.Epoch,
		func(ctx context.Context, id int64) (session.Candidate, error) {
			cand, _ := phase3Compile(t, store, id)
			cand.Inbounds = session.Inbounds{Mixed: mixed}
			return cand, nil
		}, api.NewSelectionPersister(store))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = coord.Shutdown(context.Background()) })
	return &trimSession{t: t, store: store, profile: profileID, adapter: adapter, coord: coord, mixed: mixed}
}

// run submits a command and waits for its receipt.
func (s *trimSession) run(command string, payload session.Payload) session.Receipt {
	s.t.Helper()
	epoch, err := s.store.Epoch(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	s.n++
	req := session.Request{ClientID: "trim", RequestID: command + "-" + strconv.Itoa(s.n), Command: command,
		CatalogEpoch: session.Counter(epoch), ExpectedGeneration: s.last.Generation, Payload: payload}
	if _, err := s.coord.Submit(s.t.Context(), req); err != nil {
		s.t.Fatalf("%s: %v", command, err)
	}
	s.last = waitReceipt(s.t, s.coord, req)
	return s.last
}

func (s *trimSession) start() session.Receipt {
	s.t.Helper()
	got := s.run("start", session.Payload{ProfileID: session.Counter(s.profile)})
	if got.Status != session.Succeeded || got.Active == nil {
		s.t.Fatalf("start = %+v %s", got, faultText(got.Failure))
	}
	return got
}

func (s *trimSession) groups() map[string]session.ObservedGroup {
	s.t.Helper()
	obs, err := s.adapter.Observe(s.t.Context())
	if err != nil {
		s.t.Fatal(err)
	}
	return obs.Groups
}

func (s *trimSession) saved() map[string]catalog.Selection {
	s.t.Helper()
	snap, err := s.store.Snapshot(s.t.Context(), s.profile)
	if err != nil {
		s.t.Fatal(err)
	}
	return snap.Selections
}

// T8e and T12d on real mihomo: a globe click on a node three groups deep
// switches the Selector and pins the Fallback and URLTest on the way, saves
// each group, keeps the pins across a restart and carries a real request
// through the node; unpinning the URLTest hands it back to the engine.
func TestPhase3TrimStockEnginePathSelect(t *testing.T) {
	probe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer probe.Close()
	s := newTrimSession(t, `
proxies:
  - {name: JP-01, type: direct}
  - {name: Dead, type: ss, server: 127.0.0.1, port: 9, cipher: aes-128-gcm, password: p}
proxy-groups:
  - {name: Main, type: select, proxies: [DIRECT, Backup]}
  - {name: Backup, type: fallback, url: "`+probe.URL+`/generate_204", interval: 0, proxies: [Dead, Fast]}
  - {name: Fast, type: url-test, url: "`+probe.URL+`/generate_204", interval: 0, proxies: [Dead, JP-01]}
rules:
  - MATCH,Main
`)
	s.start()
	got := s.run("select", session.Payload{Group: "Main", Member: "JP-01", Path: true})
	if got.Status != session.Succeeded || !slices.Equal(got.Changed, []string{"Fast", "Backup", "Main"}) {
		t.Fatalf("path select = %+v %s", got, faultText(got.Failure))
	}
	pinned := func(when string) {
		t.Helper()
		g := s.groups()
		if g["Fast"].Now != "JP-01" || g["Fast"].Fixed != "JP-01" || g["Backup"].Fixed != "Fast" || g["Main"].Now != "Backup" {
			t.Fatalf("%s: Main %+v, Backup %+v, Fast %+v", when, g["Main"], g["Backup"], g["Fast"])
		}
	}
	pinned("after the click")
	saved := s.saved()
	jp := s.nodeID(t, "JP-01")
	if sel := saved["Fast"]; !sel.Fixed || sel.Member.Node == nil || *sel.Member.Node != jp {
		t.Fatalf("saved Fast = %+v", sel)
	}
	if sel := saved["Backup"]; !sel.Fixed || sel.Member.Group == nil || *sel.Member.Group != "Fast" {
		t.Fatalf("saved Backup = %+v", sel)
	}
	if sel := saved["Main"]; sel.Fixed || sel.Member.Group == nil || *sel.Member.Group != "Backup" {
		t.Fatalf("saved Main = %+v", sel)
	}

	// T12d: a new connection through the mixed port runs through JP-01.
	unique := "/t12d-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	release := make(chan struct{})
	var once sync.Once
	free := func() { once.Do(func() { close(release) }) }
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == unique {
			<-release
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer target.Close()
	defer free()
	client := http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort("127.0.0.1", strconv.Itoa(s.mixed))})}}
	done := make(chan error, 1)
	go func() {
		res, err := client.Get(target.URL + unique)
		if err == nil {
			res.Body.Close()
		}
		done <- err
	}()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(target.URL, "http://"))
	var chains []string
	for deadline := time.Now().Add(10 * time.Second); chains == nil && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		conns, err := s.adapter.Connections(t.Context(), got.Active.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range conns.Connections {
			if c.DestinationPort == port {
				chains = c.Chains
			}
		}
	}
	free()
	if err := <-done; err != nil {
		t.Fatalf("request through the mixed port: %v", err)
	}
	if !slices.Contains(chains, "JP-01") || !slices.Contains(chains, "Main") {
		t.Fatalf("the connection ran through %v", chains)
	}

	// The pins survive a restart from the saved choices.
	if got := s.run("stop", session.Payload{}); got.Status != session.Succeeded {
		t.Fatalf("stop = %+v", got)
	}
	s.start()
	pinned("after a restart")

	// Unpinned on the proxies page, the URLTest picks for itself again.
	if got := s.run("unpin", session.Payload{Group: "Fast"}); got.Status != session.Succeeded {
		t.Fatalf("unpin = %+v %s", got, faultText(got.Failure))
	}
	if g := s.groups(); g["Fast"].Fixed != "" {
		t.Fatalf("unpinned Fast = %+v", g["Fast"])
	}
	if _, kept := s.saved()["Fast"]; kept {
		t.Fatal("the unpinned choice is still saved")
	}
}

func (s *trimSession) nodeID(t *testing.T, name string) int64 {
	t.Helper()
	_, compiled := phase3Compile(t, s.store, s.profile)
	id := compiled.NodeIDByName[name]
	if id == 0 {
		t.Fatalf("no node %q", name)
	}
	return id
}

// T10 on real mihomo: a name two providers of the group both load is saved
// without a provider and warned about, and the next start refuses to guess
// between them; a name only one provider loads is saved with it and
// restored.
func TestPhase3TrimStockEngineProviderSources(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := "proxies:\n  - {name: JP-01, type: direct}\n"
		if r.URL.Path == "/b.yaml" {
			body += "  - {name: HK-01, type: direct}\n"
		}
		w.Write([]byte(body))
	}))
	defer server.Close()
	s := newTrimSession(t, `
proxy-providers:
  a: {type: http, url: `+server.URL+`/a.yaml, interval: 0}
  b: {type: http, url: `+server.URL+`/b.yaml, interval: 0}
proxies: []
proxy-groups:
  - {name: Sub, type: select, use: [a, b], proxies: [DIRECT]}
rules:
  - MATCH,Sub
`)
	s.start()
	got := s.run("select", session.Payload{Group: "Sub", Member: "JP-01"})
	ambiguous := []session.SelectionWarning{{Group: "Sub", Member: "JP-01", Runtime: true, Code: "AmbiguousRuntimeMember", Reason: "ambiguous"}}
	if got.Status != session.Succeeded || !reflect.DeepEqual(got.Active.SelectionWarnings, ambiguous) {
		t.Fatalf("select JP-01 = %+v %s", got.Active, faultText(got.Failure))
	}
	if ref := s.saved()["Sub"].Member.RuntimeProxy; ref == nil || ref.Name != "JP-01" || ref.Provider != "" {
		t.Fatalf("saved = %+v", s.saved()["Sub"])
	}
	s.run("stop", session.Payload{})
	got = s.start()
	if !slices.ContainsFunc(got.Active.SelectionWarnings, func(w session.SelectionWarning) bool {
		return w.Group == "Sub" && w.Code == "SelectionStale" && w.Reason == "ambiguous"
	}) {
		t.Fatalf("restart warnings = %+v", got.Active.SelectionWarnings)
	}

	got = s.run("select", session.Payload{Group: "Sub", Member: "HK-01"})
	if got.Status != session.Succeeded || len(got.Active.SelectionWarnings) != 0 {
		t.Fatalf("select HK-01 = %+v", got.Active)
	}
	if ref := s.saved()["Sub"].Member.RuntimeProxy; ref == nil || ref.Provider != "b" {
		t.Fatalf("saved = %+v", s.saved()["Sub"])
	}
	s.run("stop", session.Payload{})
	got = s.start()
	if len(got.Active.SelectionWarnings) != 0 || s.groups()["Sub"].Now != "HK-01" {
		t.Fatalf("restored = %+v, Sub %+v", got.Active.SelectionWarnings, s.groups()["Sub"])
	}
}

// T10e on real mihomo: a provider whose file holds no proxy never loads
// (mihomo refuses it: "file doesn't have any proxy"), so an empty provider
// always means one that has not loaded. A name only the other provider
// holds is saved without a provider, since the empty one may yet bring the
// same name, and the next start reports it waiting instead of guessing.
func TestPhase3TrimStockEngineEmptyProvider(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/b.yaml" {
			w.Write([]byte("proxies:\n  - {name: HK-01, type: direct}\n"))
			return
		}
		w.Write([]byte("proxies: []\n"))
	}))
	defer server.Close()
	s := newTrimSession(t, `
proxy-providers:
  b: {type: http, url: `+server.URL+`/b.yaml, interval: 0}
  c: {type: http, url: `+server.URL+`/c.yaml, interval: 0}
proxies: []
proxy-groups:
  - {name: Sub, type: select, use: [b, c], proxies: [DIRECT]}
rules:
  - MATCH,Sub
`)
	s.start()
	loaded, err := s.adapter.ProviderMembers(t.Context())
	if err != nil || !slices.Equal(loaded["b"], []string{"HK-01"}) || len(loaded["c"]) != 0 {
		t.Fatalf("provider members = %v, %v", loaded, err)
	}
	got := s.run("select", session.Payload{Group: "Sub", Member: "HK-01"})
	if got.Status != session.Succeeded || len(got.Active.SelectionWarnings) != 0 {
		t.Fatalf("select HK-01 = %+v %s", got.Active, faultText(got.Failure))
	}
	if ref := s.saved()["Sub"].Member.RuntimeProxy; ref == nil || ref.Name != "HK-01" || ref.Provider != "" {
		t.Fatalf("saved = %+v", s.saved()["Sub"])
	}
	s.run("stop", session.Payload{})
	got = s.start()
	if !slices.ContainsFunc(got.Active.SelectionWarnings, func(w session.SelectionWarning) bool {
		return w.Group == "Sub" && w.Code == "ProviderFailed"
	}) {
		t.Fatalf("restart warnings = %+v", got.Active.SelectionWarnings)
	}
}
