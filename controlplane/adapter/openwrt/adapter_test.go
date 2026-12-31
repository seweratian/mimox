package openwrt

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

// fakeNft models the parts of nft the adapter uses: one foreign table that
// must never be touched, and the MimoX table loaded atomically from scripts.
type fakeNft struct {
	mu        sync.Mutex
	missing   bool
	present   bool
	comment   string
	rules     []string
	handle    int
	failCheck error
	failLoad  error
	calls     [][]string
}

var commentPattern = regexp.MustCompile(`comment "([^"]*)"`)

func (f *fakeNft) LookPath(name string) (string, error) {
	if f.missing || name != "nft" {
		return "", errors.New("not found")
	}
	return "/usr/sbin/nft", nil
}

func (f *fakeNft) Run(_ context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if name != "/usr/sbin/nft" {
		return nil, errors.New("unexpected binary " + name)
	}
	f.calls = append(f.calls, slices.Clone(args))
	f.handle++
	switch strings.Join(args, " ") {
	case "-j list tables":
		tables := []any{map[string]any{"metainfo": map[string]any{"version": "1.0.9"}},
			map[string]any{"table": map[string]any{"family": "inet", "name": "fw4", "handle": 1}}}
		if f.present {
			tables = append(tables, map[string]any{"table": map[string]any{"family": "inet", "name": TableName, "handle": f.handle}})
		}
		return json.Marshal(map[string]any{"nftables": tables})
	case "-j list table inet " + TableName:
		if !f.present {
			return nil, errors.New("No such file or directory")
		}
		objects := []any{map[string]any{"metainfo": map[string]any{"json_schema_version": 1}},
			map[string]any{"table": map[string]any{"family": "inet", "name": TableName, "handle": f.handle, "comment": f.comment}}}
		for i, rule := range f.rules {
			objects = append(objects, map[string]any{"rule": map[string]any{
				"family": "inet", "table": TableName, "handle": f.handle + i + 1, "expr": rule}})
		}
		return json.Marshal(map[string]any{"nftables": objects})
	case "-c -f -":
		if f.failCheck != nil {
			return nil, f.failCheck
		}
		_, _, err := parseScript(stdin)
		return nil, err
	case "-f -":
		if f.failLoad != nil {
			return nil, f.failLoad
		}
		comment, rules, err := parseScript(stdin)
		if err != nil {
			return nil, err
		}
		f.present, f.comment, f.rules = true, comment, rules
		return nil, nil
	case "delete table inet " + TableName:
		if !f.present {
			return nil, errors.New("No such file or directory")
		}
		f.present, f.comment, f.rules = false, "", nil
		return nil, nil
	}
	return nil, errors.New("unexpected nft arguments: " + strings.Join(args, " "))
}

func parseScript(script []byte) (string, []string, error) {
	text := string(script)
	if !strings.Contains(text, "table inet "+TableName+" {") {
		return "", nil, errors.New("script does not define the MimoX table")
	}
	match := commentPattern.FindStringSubmatch(text)
	if match == nil {
		return "", nil, errors.New("script has no table comment")
	}
	return match[1], strings.Split(strings.TrimSpace(text), "\n"), nil
}

func (f *fakeNft) dropTable() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.present, f.comment, f.rules = false, "", nil
}

func (f *fakeNft) count(args ...string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, call := range f.calls {
		if slices.Equal(call, args) {
			n++
		}
	}
	return n
}

func (f *fakeNft) neverTouchedOthers(t *testing.T) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, call := range f.calls {
		joined := strings.Join(call, " ")
		if strings.Contains(joined, "fw4") || strings.Contains(joined, "flush") ||
			slices.Contains(call, "delete") && !strings.HasSuffix(joined, "inet "+TableName) {
			t.Fatalf("command reached beyond the MimoX table: nft %s", joined)
		}
	}
}

func testSpec() GatewaySpec {
	return GatewaySpec{
		RouterSelf: true, LanSubnets: []string{"192.168.1.0/24", "fd00:1::/64"},
		ExcludeSubnets: []string{"203.0.113.0/24"}, IPv4: true, IPv6: true,
		DNSRedirect: true, RedirectPort: 7892, DNSPort: 1053, RoutingMark: 0x162,
	}
}

func newAdapter(t *testing.T, nft *fakeNft) (*Adapter, string) {
	t.Helper()
	dir := t.TempDir()
	adapter, err := New(dir, testSpec(), nft)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nft.neverTouchedOthers(t) })
	return adapter, filepath.Join(dir, "session", "openwrt-gateway-receipt.json")
}

var deployment = session.Deployment{ID: "d1", MixedPort: 43001}

func requireFact(t *testing.T, fact session.ResourceFact, observed, owner, reason string) {
	t.Helper()
	got := ""
	if fact.Reason != nil {
		got = fact.Reason.Code
	}
	if fact.Observed != observed || fact.Owner != owner || got != reason {
		t.Fatalf("fact = %s/%s/%q, want %s/%s/%q", fact.Observed, fact.Owner, got, observed, owner, reason)
	}
}

func TestNormalizeKeepsManagementAndRejectsUnsafeSpecs(t *testing.T) {
	spec := testSpec()
	spec.LanSubnets = []string{"192.168.1.77/24", "10.0.0.0/8", "192.168.1.0/24"}
	spec.ManagementPorts = []int{8443, 22}
	normal, err := spec.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(normal.LanSubnets, []string{"10.0.0.0/8", "192.168.1.0/24"}) {
		t.Fatalf("LAN subnets = %v", normal.LanSubnets)
	}
	if !slices.Equal(normal.ManagementPorts, []int{22, 80, 443, 8443}) {
		t.Fatalf("management ports = %v", normal.ManagementPorts)
	}

	cases := map[string]func(*GatewaySpec){
		"bad CIDR":            func(s *GatewaySpec) { s.LanSubnets = []string{"192.168.1.0/33"} },
		"not CIDR":            func(s *GatewaySpec) { s.ExcludeSubnets = []string{"192.168.1.1"} },
		"disabled family":     func(s *GatewaySpec) { s.IPv6 = false },
		"no family":           func(s *GatewaySpec) { s.IPv4, s.IPv6 = false, false },
		"no scope":            func(s *GatewaySpec) { s.RouterSelf, s.LanSubnets = false, nil },
		"redirect on SSH":     func(s *GatewaySpec) { s.RedirectPort = 22 },
		"redirect on mgmt":    func(s *GatewaySpec) { s.ManagementPorts = []int{7892} },
		"DNS on LuCI":         func(s *GatewaySpec) { s.DNSPort = 443 },
		"DNS port shared":     func(s *GatewaySpec) { s.DNSPort = s.RedirectPort },
		"DNS mgmt 53":         func(s *GatewaySpec) { s.ManagementPorts = []int{53} },
		"DNS port without on": func(s *GatewaySpec) { s.DNSRedirect = false },
		"TProxy":              func(s *GatewaySpec) { s.TProxyPort = s.RedirectPort },
		"no mark":             func(s *GatewaySpec) { s.RoutingMark = 0 },
		"bad mgmt port":       func(s *GatewaySpec) { s.ManagementPorts = []int{70000} },
		"too many":            func(s *GatewaySpec) { s.ExcludeSubnets = slices.Repeat([]string{"10.0.0.0/8"}, maxSubnets+1) },
	}
	for name, mutate := range cases {
		spec := testSpec()
		mutate(&spec)
		if _, err := spec.Normalize(); err == nil {
			t.Errorf("%s: spec was accepted", name)
		}
		if _, err := New(t.TempDir(), spec, &fakeNft{}); err == nil {
			t.Errorf("%s: adapter was created", name)
		}
	}
}

func TestRenderIsDeterministicAndScoped(t *testing.T) {
	a := testSpec()
	b := testSpec()
	b.LanSubnets = []string{"fd00:1::/64", "192.168.1.0/24", "192.168.1.0/24"}
	b.ManagementPorts = []int{443, 22}
	na, _ := a.Normalize()
	nb, _ := b.Normalize()
	if render(na) != render(nb) {
		t.Fatal("equivalent specs render differently")
	}
	text := render(na)
	for _, want := range []string{
		"table inet mimox_gateway {",
		`comment "mimox-gateway v1 ` + na.digest() + `"`,
		"fib daddr type local tcp dport { 22, 80, 443 } return",
		"ip saddr @lan_v4 meta l4proto { tcp, udp } th dport 53 redirect to :1053",
		"ip6 saddr @lan_v6 meta l4proto tcp redirect to :7892",
		"meta mark 0x162 return",
		"203.0.113.0/24",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("ruleset lacks %q:\n%s", want, text)
		}
	}
	// The local-destination return must come after DNS and before redirects.
	if strings.Index(text, "th dport 53") > strings.Index(text, "fib daddr type local return") {
		t.Error("DNS redirect is shadowed by the local-destination return")
	}
	if strings.Contains(text, "fw4") || strings.Contains(text, "flush") {
		t.Fatal("ruleset references tables MimoX does not own")
	}

	v4only := testSpec()
	v4only.IPv6, v4only.LanSubnets, v4only.RouterSelf, v4only.DNSRedirect, v4only.DNSPort = false, []string{"192.168.1.0/24"}, false, false, 0
	n4, err := v4only.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	text = render(n4)
	for _, absent := range []string{"ip6 ", "bypass_v6", "chain output", "dport 53"} {
		if strings.Contains(text, absent) {
			t.Errorf("IPv4-only LAN ruleset contains %q", absent)
		}
	}
}

func TestApplyReadsBackAndReleaseRemovesOnlyOurTable(t *testing.T) {
	nft := &fakeNft{}
	adapter, receiptPath := newAdapter(t, nft)
	if !adapter.Capabilities().CaptureSupported {
		t.Fatal("nft present but capability is off")
	}
	fact, err := adapter.Apply(t.Context(), deployment)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if fact.Target != "gateway:tcp/7892" || fact.Target != adapter.CaptureTarget(deployment) {
		t.Fatalf("target = %q", fact.Target)
	}
	if nft.count("-c", "-f", "-") != 1 || nft.count("-f", "-") != 1 {
		t.Fatal("apply must check once, then load once")
	}
	r, err := loadReceipt(receiptPath)
	if err != nil || r == nil || r.Stage != stageApplied || r.Ruleset != adapter.Ruleset() {
		t.Fatalf("receipt = %+v, %v", r, err)
	}

	// Handles change on every listing; the digest must not.
	observed, err := adapter.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, observed, session.ResourceOn, session.OwnerMimoX, "")

	// A switch re-applies over our own table.
	if _, err := adapter.Apply(t.Context(), session.Deployment{ID: "d2", MixedPort: 43002}); err != nil {
		t.Fatal(err)
	}

	released, err := adapter.Release(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, released, session.ResourceOff, session.OwnerNone, "")
	if r, _ := loadReceipt(receiptPath); r != nil {
		t.Fatal("receipt kept after release")
	}
	again, err := adapter.Release(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, again, session.ResourceOff, session.OwnerNone, "")
	if nft.count("delete", "table", "inet", TableName) != 1 {
		t.Fatal("repeated release deleted again")
	}
}

func TestRejectedRulesetLoadsNothing(t *testing.T) {
	nft := &fakeNft{failCheck: errors.New("Error: syntax error")}
	adapter, receiptPath := newAdapter(t, nft)
	fact, err := adapter.Apply(t.Context(), deployment)
	if err == nil {
		t.Fatal("rejected ruleset applied")
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "RulesetRejected")
	if nft.count("-f", "-") != 0 {
		t.Fatal("ruleset was loaded after a failed check")
	}
	if _, err := os.Stat(receiptPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("receipt written for a rejected ruleset")
	}
}

func TestFailedLoadLeavesNoReceipt(t *testing.T) {
	nft := &fakeNft{failLoad: errors.New("Error: Could not process rule: No such file or directory")}
	adapter, receiptPath := newAdapter(t, nft)
	fact, err := adapter.Apply(t.Context(), deployment)
	if err == nil {
		t.Fatal("failed load reported success")
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "ApplyFailed")
	if _, err := os.Stat(receiptPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("receipt kept after an atomic load failure")
	}
}

func TestExternalEditIsMixedAndOnlyExplicitRepairRemovesIt(t *testing.T) {
	nft := &fakeNft{}
	adapter, receiptPath := newAdapter(t, nft)
	if _, err := adapter.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	nft.mu.Lock()
	nft.rules = append(nft.rules, "ip saddr 192.168.1.9 accept")
	nft.mu.Unlock()

	fact, err := adapter.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMixed, "ExternalConflict")
	if _, err := adapter.Apply(t.Context(), deployment); !errors.Is(err, ErrConflict) {
		t.Fatalf("apply over an edited table: %v", err)
	}
	if _, err := adapter.Release(t.Context()); !errors.Is(err, ErrConflict) {
		t.Fatalf("release of an edited table: %v", err)
	}
	if nft.count("delete", "table", "inet", TableName) != 0 || nft.count("-f", "-") != 1 {
		t.Fatal("an edited table was changed without an explicit repair")
	}

	repaired, err := adapter.Repair(t.Context(), "restoreOriginal")
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, repaired, session.ResourceOff, session.OwnerNone, "")
	if _, err := os.Stat(receiptPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("receipt kept after repair")
	}
}

func TestKeepCurrentHandsTheTableOver(t *testing.T) {
	nft := &fakeNft{}
	adapter, _ := newAdapter(t, nft)
	if _, err := adapter.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	fact, err := adapter.Repair(t.Context(), "keepCurrent")
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerExternal, "")
	if fact, err = adapter.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerExternal, "")
	if nft.count("delete", "table", "inet", TableName) != 0 {
		t.Fatal("a handed-over table was deleted")
	}
	if _, err := adapter.Repair(t.Context(), "dropEverything"); err == nil {
		t.Fatal("unknown repair action accepted")
	}
}

func TestForeignTableIsNeverReplaced(t *testing.T) {
	nft := &fakeNft{present: true, comment: "someone else", rules: []string{"x"}}
	adapter, _ := newAdapter(t, nft)
	fact, err := adapter.Apply(t.Context(), deployment)
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("apply over a foreign table: %v", err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerExternal, "")
	if nft.count("-f", "-") != 0 || nft.count("-c", "-f", "-") != 0 {
		t.Fatal("foreign table was replaced")
	}
	if fact, err = adapter.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerExternal, "")
}

func TestMissingNftIsUnavailable(t *testing.T) {
	nft := &fakeNft{missing: true}
	adapter, _ := newAdapter(t, nft)
	if adapter.Capabilities().CaptureSupported {
		t.Fatal("capability on without nft")
	}
	fact, err := adapter.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceUnavailable, session.OwnerNone, "Unsupported")
	if fact, err = adapter.Apply(t.Context(), deployment); !errors.Is(err, ErrUnsupported) || fact.Owner != session.OwnerNone {
		t.Fatalf("apply without nft: %+v %v", fact, err)
	}
	if fact, err = adapter.Release(t.Context()); err != nil || fact.Observed != session.ResourceUnavailable {
		t.Fatalf("release without nft: %+v %v", fact, err)
	}
	if len(nft.calls) != 0 {
		t.Fatal("nft was run although it is missing")
	}
}

func TestFirewallReloadIsReconciled(t *testing.T) {
	nft := &fakeNft{}
	adapter, _ := newAdapter(t, nft)
	if _, err := adapter.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	nft.dropTable() // e.g. `nft flush ruleset` during a firewall restart

	idle, err := adapter.Observe(t.Context(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, idle, session.ResourceOff, session.OwnerNone, "")
	fact, err := adapter.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if nft.count("-f", "-") != 2 {
		t.Fatal("dropped table was not loaded again")
	}
}

func TestInterruptedLoadIsReconciled(t *testing.T) {
	nft := &fakeNft{}
	adapter, receiptPath := newAdapter(t, nft)
	// The service died after loading, before confirming the receipt.
	if _, err := nft.Run(t.Context(), "/usr/sbin/nft", []string{"-f", "-"}, []byte(adapter.Ruleset())); err != nil {
		t.Fatal(err)
	}
	pending := &receipt{Version: receiptVersion, Stage: stagePending, Spec: adapter.comment, Ruleset: adapter.Ruleset()}
	if err := saveReceipt(receiptPath, pending); err != nil {
		t.Fatal(err)
	}
	unresolved, err := adapter.Observe(t.Context(), nil, false)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, unresolved, session.ResourceOn, session.OwnerUnknown, "OwnershipUnresolved")
	fact, err := adapter.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if r, _ := loadReceipt(receiptPath); r == nil || r.Stage != stageApplied {
		t.Fatalf("receipt = %+v", r)
	}
}

// Points at which dyingNft ends the process during an apply.
const (
	dieBeforeLoad    = "receipt saved, not loaded"
	dieAfterLoad     = "loaded, not read back"
	dieBeforeConfirm = "read back, not confirmed"
)

// dyingNft panics at one point of an apply, so that nothing the adapter would
// do afterwards happens, as when the process is killed there.
type dyingNft struct {
	*fakeNft
	at     string
	loaded bool
}

func (d *dyingNft) Run(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	load := slices.Equal(args, []string{"-f", "-"})
	if load && d.at == dieBeforeLoad {
		panic(d.at)
	}
	out, err := d.fakeNft.Run(ctx, name, args, stdin)
	if load && d.at == dieAfterLoad || d.loaded && slices.Contains(args, "table") && d.at == dieBeforeConfirm {
		panic(d.at)
	}
	d.loaded = d.loaded || load
	return out, err
}

func adapterFor(t *testing.T, dir string, runner CommandRunner, redirectPort int) *Adapter {
	t.Helper()
	spec := testSpec()
	spec.RedirectPort = redirectPort
	adapter, err := New(dir, spec, runner)
	if err != nil {
		t.Fatal(err)
	}
	return adapter
}

func applyAndDie(t *testing.T, dir string, nft *fakeNft, redirectPort int, at string) {
	t.Helper()
	adapter := adapterFor(t, dir, &dyingNft{fakeNft: nft, at: at}, redirectPort)
	defer func() {
		if got := recover(); got != at {
			t.Fatalf("apply ended with %v, want death at %q", got, at)
		}
	}()
	_, err := adapter.Apply(t.Context(), deployment)
	t.Errorf("apply survived: %v", err)
}

// interruptedSwitch confirms port 7892, then dies while moving to next.
func interruptedSwitch(t *testing.T, next int, at string) (*fakeNft, string) {
	t.Helper()
	nft, dir := &fakeNft{}, t.TempDir()
	t.Cleanup(func() { nft.neverTouchedOthers(t) })
	if _, err := adapterFor(t, dir, nft, 7892).Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	applyAndDie(t, dir, nft, next, at)
	return nft, dir
}

func requireApplied(t *testing.T, dir string, adapter *Adapter, fact session.ResourceFact, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	data, err := os.ReadFile(filepath.Join(dir, "session", "openwrt-gateway-receipt.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"stage":"applied","spec":"`+adapter.comment) || strings.Contains(string(data), `"previous"`) {
		t.Fatalf("confirmed receipt = %s", data)
	}
}

func TestInterruptedSwitchKeepsOwnership(t *testing.T) {
	for _, at := range []string{dieBeforeLoad, dieAfterLoad, dieBeforeConfirm} {
		t.Run(at, func(t *testing.T) {
			t.Run("release", func(t *testing.T) {
				nft, dir := interruptedSwitch(t, 7894, at)
				fact, err := ReleaseOwned(t.Context(), dir, nft)
				if err != nil {
					t.Fatal(err)
				}
				requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")
				if nft.present {
					t.Fatal("the MimoX table is still loaded")
				}
			})
			t.Run("observe", func(t *testing.T) {
				nft, dir := interruptedSwitch(t, 7894, at)
				adapter := adapterFor(t, dir, nft, 7894)
				fact, err := adapter.Observe(t.Context(), nil, false)
				if err != nil {
					t.Fatal(err)
				}
				requireFact(t, fact, session.ResourceOn, session.OwnerUnknown, "OwnershipUnresolved")
				fact, err = adapter.Observe(t.Context(), &deployment, true)
				requireApplied(t, dir, adapter, fact, err)
			})
			for name, port := range map[string]int{"back": 7892, "again": 7894, "elsewhere": 7896} {
				t.Run("apply "+name, func(t *testing.T) {
					nft, dir := interruptedSwitch(t, 7894, at)
					adapter := adapterFor(t, dir, nft, port)
					fact, err := adapter.Apply(t.Context(), deployment)
					requireApplied(t, dir, adapter, fact, err)
				})
			}
			t.Run("interrupted again", func(t *testing.T) {
				nft, dir := interruptedSwitch(t, 7894, at)
				applyAndDie(t, dir, nft, 7896, dieBeforeLoad)
				if fact, err := ReleaseOwned(t.Context(), dir, nft); err != nil || nft.present {
					t.Fatalf("release = %+v, %v", fact, err)
				}
			})
		})
	}
}

func TestInterruptedSwitchLeavesOthersAlone(t *testing.T) {
	// Moving to 7892 reloads the same rules, so the comment alone cannot
	// tell an edited table from ours.
	for name, next := range map[string]int{"new rules": 7894, "same rules": 7892} {
		t.Run("edited, "+name, func(t *testing.T) {
			nft, dir := interruptedSwitch(t, next, dieBeforeLoad)
			nft.rules = append(nft.rules, "ip saddr 192.168.1.9 accept")
			loads := nft.count("-f", "-")
			adapter := adapterFor(t, dir, nft, next)
			fact, err := adapter.Observe(t.Context(), &deployment, true)
			if err != nil {
				t.Fatal(err)
			}
			requireFact(t, fact, session.ResourceOn, session.OwnerMixed, "ExternalConflict")
			if _, err := adapter.Apply(t.Context(), deployment); !errors.Is(err, ErrConflict) {
				t.Fatalf("apply over an edited table: %v", err)
			}
			if _, err := adapter.Release(t.Context()); !errors.Is(err, ErrConflict) {
				t.Fatalf("release of an edited table: %v", err)
			}
			if !nft.present || nft.count("-f", "-") != loads {
				t.Fatal("an edited table was changed without an explicit repair")
			}
			if fact, err = adapter.Repair(t.Context(), "restoreOriginal"); err != nil {
				t.Fatal(err)
			}
			requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")
		})
	}
	t.Run("foreign", func(t *testing.T) {
		nft, dir := interruptedSwitch(t, 7894, dieBeforeLoad)
		nft.comment = "someone else"
		if _, err := adapterFor(t, dir, nft, 7894).Apply(t.Context(), deployment); !errors.Is(err, ErrConflict) {
			t.Fatalf("apply over a foreign table: %v", err)
		}
		fact, err := ReleaseOwned(t.Context(), dir, nft)
		if err != nil {
			t.Fatal(err)
		}
		requireFact(t, fact, session.ResourceOn, session.OwnerExternal, "")
	})
}

func TestFailedSwitchKeepsTheOldTableOwned(t *testing.T) {
	nft, dir := &fakeNft{}, t.TempDir()
	if _, err := adapterFor(t, dir, nft, 7892).Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	nft.failLoad = errors.New("Error: Could not process rule: Device or resource busy")
	fact, err := adapterFor(t, dir, nft, 7894).Apply(t.Context(), deployment)
	if !errors.Is(err, nft.failLoad) {
		t.Fatalf("failed switch: %v", err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerUnknown, "OwnershipUnresolved")
	if fact, err := ReleaseOwned(t.Context(), dir, nft); err != nil || nft.present {
		t.Fatalf("release = %+v, %v", fact, err)
	}
}

// Receipts written before the previous table was recorded.
func TestOldReceiptsAreStillRead(t *testing.T) {
	for _, stage := range []string{stagePending, stageApplied} {
		nft := &fakeNft{}
		adapter, receiptPath := newAdapter(t, nft)
		if _, err := adapter.Apply(t.Context(), deployment); err != nil {
			t.Fatal(err)
		}
		state, err := adapter.inspect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		old := `{"v":1,"stage":"` + stage + `","spec":"` + adapter.comment + `","ruleset":"x"`
		if stage == stageApplied {
			old += `,"observed":"` + state.digest + `"`
		}
		if err := os.WriteFile(receiptPath, []byte(old+"}"), 0600); err != nil {
			t.Fatal(err)
		}
		if fact, err := adapter.Release(t.Context()); err != nil || nft.present {
			t.Fatalf("%s: release = %+v, %v", stage, fact, err)
		}
	}
}

func TestChangedSpecIsReportedAndReplaced(t *testing.T) {
	nft := &fakeNft{}
	dir := t.TempDir()
	old, err := New(dir, testSpec(), nft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	spec := testSpec()
	spec.RedirectPort = 7894
	current, err := New(dir, spec, nft)
	if err != nil {
		t.Fatal(err)
	}
	fact, err := current.Observe(t.Context(), &deployment, true)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "TargetMismatch")
	if fact, err = current.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if fact.Target != "gateway:tcp/7894" {
		t.Fatalf("target = %q", fact.Target)
	}
}

func TestCorruptReceiptIsNotTrusted(t *testing.T) {
	nft := &fakeNft{}
	adapter, receiptPath := newAdapter(t, nft)
	if err := os.WriteFile(receiptPath, []byte(`{"v":1,"stage":"applied","spec":"x","ruleset":"y"}`), 0600); err != nil {
		t.Fatal(err)
	}
	fact, err := adapter.Apply(t.Context(), deployment)
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("apply with corrupt receipt: %v", err)
	}
	requireFact(t, fact, session.ResourceUnknown, session.OwnerUnknown, "InvalidReceipt")
	if nft.count("-f", "-") != 0 {
		t.Fatal("loaded with an untrusted receipt")
	}
}

func TestSnapshotReadsLiveTable(t *testing.T) {
	f := &fakeNft{present: true, comment: "old", rules: []string{"first"}}
	a := &Adapter{runner: f, nft: "/usr/sbin/nft", snapshot: &tableSnapshot{}}
	read := func() tableState {
		state, err := a.inspect(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return state
	}
	original := read()
	f.handle--
	if read() != original || len(f.calls) != 3 {
		t.Fatal("identical dump needs one live read")
	}
	f.rules = []string{"changed"}
	if read().digest == original.digest {
		t.Fatal("missed rule drift")
	}
	f.comment = "foreign"
	if read().comment != "foreign" {
		t.Fatal("missed ownership change")
	}
	f.dropTable()
	if read().present {
		t.Fatal("missed deletion")
	}
}
