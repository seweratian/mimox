package stockengine

import (
	"context"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

func nativeFirstFixtureDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "native_first")
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("native_first fixture directory missing: %v", err)
	}
	return dir
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(nativeFirstFixtureDir(t), name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

type pinnedMihomoManifest struct {
	Engines struct {
		Mihomo struct {
			Tag       string `json:"tag"`
			Commit    string `json:"commit"`
			Artifacts map[string]struct {
				SHA256 string `json:"sha256"`
			} `json:"artifacts"`
		} `json:"mihomo"`
	} `json:"engines"`
}

func verifyStockMihomoIdentity(t *testing.T, bin string) {
	t.Helper()
	manifestBytes, err := os.ReadFile(filepath.Join("..", "..", "upstream-manifest.json"))
	if err != nil {
		t.Fatalf("read upstream-manifest.json: %v", err)
	}
	var manifest pinnedMihomoManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("parse upstream-manifest.json: %v", err)
	}
	wantCommit := manifest.Engines.Mihomo.Commit
	if wantCommit == "" {
		t.Fatal("upstream-manifest.json missing engines.mihomo.commit")
	}

	info, err := buildinfo.ReadFile(bin)
	if err != nil {
		t.Fatalf("read Go buildinfo from %q: %v", bin, err)
	}
	if info.Main.Path != "github.com/metacubex/mihomo" {
		t.Fatalf("unexpected mihomo binary module path %q (want github.com/metacubex/mihomo)", info.Main.Path)
	}
	var gotCommit, gotModified string
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			gotCommit = s.Value
		case "vcs.modified":
			gotModified = s.Value
		}
	}
	if gotCommit != wantCommit || gotModified != "false" {
		t.Fatalf("mihomo binary identity mismatch: vcs.revision=%q (want %q), vcs.modified=%q (want false)", gotCommit, wantCommit, gotModified)
	}

	target := runtime.GOOS + "/" + runtime.GOARCH
	if wantSHA := manifest.Engines.Mihomo.Artifacts[target].SHA256; wantSHA != "" {
		raw, err := os.ReadFile(bin)
		if err != nil {
			t.Fatalf("read mihomo binary %q: %v", bin, err)
		}
		sum := sha256.Sum256(raw)
		gotSHA := hex.EncodeToString(sum[:])
		if gotSHA != wantSHA {
			t.Fatalf("mihomo binary SHA-256 mismatch for %s: got %s, want %s (from upstream-manifest.json)", target, gotSHA, wantSHA)
		}
	}
}

func resolveStockMihomo(t *testing.T) string {
	t.Helper()
	if bin := strings.TrimSpace(os.Getenv("MIMOX_MIHOMO_BIN")); bin != "" {
		if _, err := os.Stat(bin); err != nil {
			t.Fatalf("MIMOX_MIHOMO_BIN=%q unavailable: %v", bin, err)
		}
		verifyStockMihomoIdentity(t, bin)
		return bin
	}
	if os.Getenv("MIMOX_REQUIRE_STOCK") != "" {
		t.Fatal("MIMOX_REQUIRE_STOCK is set but MIMOX_MIHOMO_BIN is empty")
	}
	// Local Windows build output pinned by controlplane/upstream-manifest.json.
	candidate := filepath.Join("..", "..", "..", "build", "windows", "x64", "runner", "Release", "mihomo.exe")
	if _, err := os.Stat(candidate); err == nil {
		abs, err := filepath.Abs(candidate)
		if err == nil {
			verifyStockMihomoIdentity(t, abs)
			return abs
		}
	}
	t.Skip("stock mihomo binary unavailable; set MIMOX_MIHOMO_BIN to run real mihomo -t validation")
	return ""
}

func stageFixtureWorkDir(t *testing.T, fixtureName string) (workDir, configPath string) {
	t.Helper()
	workDir = t.TempDir()
	// Copy companion file-provider payloads used by 03_dynamic_providers.yaml.
	for _, companion := range []string{"03_provider_nodes.yaml", "03_provider_rules.yaml"} {
		data := readFixture(t, companion)
		if err := os.WriteFile(filepath.Join(workDir, companion), data, 0o600); err != nil {
			t.Fatalf("stage companion %s: %v", companion, err)
		}
	}
	configPath = filepath.Join(workDir, fixtureName)
	if err := os.WriteFile(configPath, readFixture(t, fixtureName), 0o600); err != nil {
		t.Fatalf("stage fixture %s: %v", fixtureName, err)
	}
	return workDir, configPath
}

func runMihomoTestCheck(t *testing.T, mihomoBin, workDir, configPath string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), mihomoBin, "-t", "-d", workDir, "-f", configPath)
	cmd.Dir = workDir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func importAndCompileFixture(t *testing.T, name string, opts ...compiler.Options) (*catalog.Store, int64, catalog.Snapshot, compiler.Result) {
	t.Helper()
	ctx := context.Background()
	root := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), filepath.Join(root, "data"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	id, err := store.CreateProfile(ctx, catalog.ProfileSettings{
		Kind: "local_yaml",
		Name: name,
	})
	if err != nil {
		t.Fatalf("CreateProfile(%s): %v", name, err)
	}
	_, err = store.ApplySubscriptionContent(ctx, id, catalog.FetchResult{
		Body: readFixture(t, name),
	}, catalog.RefreshOptions{
		Validate: compiler.ValidateSource,
	})
	if err != nil {
		t.Fatalf("ApplySubscriptionContent(%s): %v", name, err)
	}
	snap, err := store.Snapshot(ctx, id)
	if err != nil {
		t.Fatalf("Snapshot(%s): %v", name, err)
	}
	var compileOpts compiler.Options
	if len(opts) > 0 {
		compileOpts = opts[0]
	}
	res, err := compiler.Compile(ctx, snap, compileOpts)
	if err != nil {
		t.Fatalf("Compile(%s): %v", name, err)
	}
	if res.Error != nil {
		t.Fatalf("Compile(%s) rejected at layer %v: %s", name, res.Layer, *res.Error)
	}
	return store, id, snap, res
}

// TestPhase0FixturesMihomoValidation validates every Phase 0 fixture directly
// against the locked stock Mihomo v1.19.34 binary (-t):
// - 5 valid fixtures + migrated relay fixture MUST pass `mihomo -t`
// - Legacy `type: relay` fixture MUST fail `mihomo -t` with relay removal error
func TestPhase0FixturesMihomoValidation(t *testing.T) {
	mihomoBin := resolveStockMihomo(t)

	validFixtures := []string{
		"01_yukihasu_sanitized.yaml",
		"02_nested_groups_all_types.yaml",
		"03_dynamic_providers.yaml",
		"04_custom_global.yaml",
		"05_sub_dns_and_chained.yaml",
		"06b_legacy_relay_migrated.yaml",
	}
	for _, name := range validFixtures {
		t.Run("valid/"+name, func(t *testing.T) {
			workDir, cfgPath := stageFixtureWorkDir(t, name)
			out, err := runMihomoTestCheck(t, mihomoBin, workDir, cfgPath)
			if err != nil {
				t.Fatalf("expected %s to pass mihomo -t, got err=%v\noutput:\n%s", name, err, out)
			}
		})
	}

	t.Run("expected_fail/06_legacy_relay.yaml", func(t *testing.T) {
		workDir, cfgPath := stageFixtureWorkDir(t, "06_legacy_relay.yaml")
		out, err := runMihomoTestCheck(t, mihomoBin, workDir, cfgPath)
		if err == nil {
			t.Fatalf("expected 06_legacy_relay.yaml to fail mihomo v1.19.34 -t, but it passed:\n%s", out)
		}
		lower := strings.ToLower(out)
		if !strings.Contains(lower, "relay") || !strings.Contains(lower, "dialer-proxy") {
			t.Fatalf("expected Mihomo relay removal error mentioning dialer-proxy, got:\n%s", out)
		}
		// Native-First Phase 1: the check error must classify Mihomo's
		// removed-relay error specifically as "relay-unsupported".
		cat := shared.EngineCheck("mihomo", "", "preflight", 1, out, nil).Category
		if cat != "relay-unsupported" {
			t.Fatalf("expected category \"relay-unsupported\", got %q (raw=%q)", cat, strings.TrimSpace(out))
		}
		t.Logf("category for relay error = %q", cat)
	})
}

// TestPhase0FixturesCatalogImportCompileAndRender verifies that all valid
// fixtures round-trip through Catalog import, Compiler, and StockEngine render,
// and that the rendered configs pass real `mihomo -t`.
func TestPhase0FixturesCatalogImportCompileAndRender(t *testing.T) {
	mihomoBin := resolveStockMihomo(t)
	fixtures := []string{
		"01_yukihasu_sanitized.yaml",
		"02_nested_groups_all_types.yaml",
		"03_dynamic_providers.yaml",
		"04_custom_global.yaml",
		"05_sub_dns_and_chained.yaml",
		"06b_legacy_relay_migrated.yaml",
	}

	for _, name := range fixtures {
		t.Run(name, func(t *testing.T) {
			// Supply an offline-safe fallback DNS template (DNSForce=false) so
			// fixtures without their own `dns:` do not trigger GeoIP/GeoSite
			// network downloads during offline `mihomo -t`, while fixtures that
			// declare `dns:` (01 and 05) keep their own DNS section untouched.
			managed := compiler.DefaultManagedSettings()
			managed.DNS = catalog.Config{
				"enable":        true,
				"enhanced-mode": "fake-ip",
				"nameserver":    []any{"223.5.5.5"},
			}
			_, _, _, compiled := importAndCompileFixture(t, name, compiler.Options{Managed: &managed})
			cand := session.Candidate{
				PreferredNode: compiled.PreferredNode,
				PrimaryGroup:  compiled.PrimaryGroup,
				GroupOrder:    compiled.Groups,
				Inbounds:      session.Inbounds{Mixed: 0},
				PlanID:        *compiled.PlanID,
				Plan:          compiled.Plan,
				Bindings:      compiled.Bindings,
				Unbound:       compiled.Unbound,
				Selections:    intents(compiled.Selections),
			}
			rendered, err := shared.Render(t.Context(), cand, nil, false)
			if err != nil {
				t.Fatalf("render(%s): %v", name, err)
			}
			defer func() { _ = rendered.Close() }()

			workDir := t.TempDir()
			for _, companion := range []string{"03_provider_nodes.yaml", "03_provider_rules.yaml"} {
				if err := os.WriteFile(filepath.Join(workDir, companion), readFixture(t, companion), 0o600); err != nil {
					t.Fatalf("stage companion %s: %v", companion, err)
				}
			}
			cfgPath := filepath.Join(workDir, "rendered.yaml")
			if err := os.WriteFile(cfgPath, rendered.Mihomo, 0o600); err != nil {
				t.Fatalf("write rendered yaml: %v", err)
			}
			out, err := runMihomoTestCheck(t, mihomoBin, workDir, cfgPath)
			if err != nil {
				t.Fatalf("rendered %s failed mihomo -t: %v\noutput:\n%s\nyaml:\n%s", name, err, out, string(rendered.Mihomo))
			}
		})
	}
}

// TestPhase1NativeFirstInvariants verifies that all Phase 0 baseline defects
// (B1–B7) have been eliminated in Phase 1 under Mihomo Native-First v1.7.1.
func TestPhase1NativeFirstInvariants(t *testing.T) {
	t.Run("T11_B1_subscription_dns_preserved_verbatim_no_auto_doh", func(t *testing.T) {
		var rawDoc map[string]any
		if err := yaml.Unmarshal(readFixture(t, "01_yukihasu_sanitized.yaml"), &rawDoc); err != nil {
			t.Fatal(err)
		}
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		origDNS := rawDoc["dns"]
		compiledDNS := compiled.Config["dns"]
		// Re-marshal both via YAML to compare normalized structure cleanly.
		origBytes, err := yaml.Marshal(origDNS)
		if err != nil {
			t.Fatal(err)
		}
		gotBytes, err := yaml.Marshal(compiledDNS)
		if err != nil {
			t.Fatal(err)
		}
		var normOrig, normGot any
		if err := yaml.Unmarshal(origBytes, &normOrig); err != nil {
			t.Fatal(err)
		}
		if err := yaml.Unmarshal(gotBytes, &normGot); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(normOrig, normGot) {
			t.Fatalf("subscription dns was mutated by compiler!\ngot:\n%s\nwant:\n%s", string(gotBytes), string(origBytes))
		}
	})

	t.Run("T12_B2_airport_native_dialer_proxy_does_not_mutate_subscription_dns", func(t *testing.T) {
		var rawDoc map[string]any
		if err := yaml.Unmarshal(readFixture(t, "05_sub_dns_and_chained.yaml"), &rawDoc); err != nil {
			t.Fatal(err)
		}
		_, _, _, compiled := importAndCompileFixture(t, "05_sub_dns_and_chained.yaml")
		origBytes, _ := yaml.Marshal(rawDoc["dns"])
		gotBytes, _ := yaml.Marshal(compiled.Config["dns"])
		var normOrig, normGot any
		_ = yaml.Unmarshal(origBytes, &normOrig)
		_ = yaml.Unmarshal(gotBytes, &normGot)
		if !reflect.DeepEqual(normOrig, normGot) {
			t.Fatalf("airport-native dialer-proxy mutated subscription dns!\ngot:\n%s\nwant:\n%s", string(gotBytes), string(origBytes))
		}
	})

	// T12a on real subscriptions: with no primary group saved, the target of
	// the first MATCH rule is shown as automatic, and nothing else is guessed.
	t.Run("T21_B3_primary_group_is_the_MATCH_target", func(t *testing.T) {
		for fixture, want := range map[string]string{"01_yukihasu_sanitized.yaml": "🐟 漏网之鱼", "02_nested_groups_all_types.yaml": "Main"} {
			_, _, _, compiled := importAndCompileFixture(t, fixture)
			if compiled.PrimaryGroup != want || compiled.PrimaryGroupStatus != compiler.PrimaryGroupAuto {
				t.Fatalf("%s primary group = %q (%q), want %q (auto)", fixture, compiled.PrimaryGroup, compiled.PrimaryGroupStatus, want)
			}
		}
	})

	t.Run("T04_independent_exit_selectors_kept_apart", func(t *testing.T) {
		var source struct {
			Groups []struct {
				Name, Type string
				Proxies    []string
			} `yaml:"proxy-groups"`
		}
		if err := yaml.Unmarshal(readFixture(t, "02_nested_groups_all_types.yaml"), &source); err != nil {
			t.Fatal(err)
		}
		_, _, _, compiled := importAndCompileFixture(t, "02_nested_groups_all_types.yaml")
		options := compiled.SelectorOptions()
		selectors := 0
		for _, g := range source.Groups {
			if g.Type != "select" {
				continue
			}
			selectors++
			if !reflect.DeepEqual(options[g.Name], g.Proxies) {
				t.Fatalf("selector %q: %v, written as %v", g.Name, options[g.Name], g.Proxies)
			}
		}
		if selectors < 2 || len(options) != selectors || compiled.PrimaryGroupStatus != compiler.PrimaryGroupAuto {
			t.Fatalf("%d selectors written, %d compiled, primary %q", selectors, len(options), compiled.PrimaryGroupStatus)
		}
	})

	t.Run("T10_B4_prefer_exit_preserves_leading_direct", func(t *testing.T) {
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		if compiled.PreferredNode != "" || compiled.PreferredExit.Selections != nil || compiled.PreferredExit.Code != "" {
			t.Fatalf("PreferExit must preserve leading DIRECT when PreferredNode is empty, got %+v", compiled.PreferredExit)
		}
	})

	t.Run("T05_T06_B5_offline_preview_no_synthetic_global_but_keeps_declared_global", func(t *testing.T) {
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		for _, g := range compiled.PolicyGroups() {
			if g.Name == "GLOBAL" {
				t.Fatal("offline PolicyGroups must not synthesize GLOBAL when profile omits it")
			}
		}
		_, _, _, customGlobal := importAndCompileFixture(t, "04_custom_global.yaml")
		foundDeclaredGlobal := false
		for _, g := range customGlobal.PolicyGroups() {
			if g.Name == "GLOBAL" {
				foundDeclaredGlobal = true
			}
		}
		if !foundDeclaredGlobal {
			t.Fatal("explicitly declared GLOBAL in 04_custom_global.yaml must be preserved")
		}
	})

	t.Run("T16_B6a_subscription_import_preserves_relay_and_stock_mihomo_rejects", func(t *testing.T) {
		mihomoBin := resolveStockMihomo(t)
		_, _, _, compiled := importAndCompileFixture(t, "06_legacy_relay.yaml")
		groups, _ := compiled.Config["proxy-groups"].([]any)
		foundRawRelay := false
		for _, raw := range groups {
			if m, ok := raw.(map[string]any); ok && m["name"] == "Relay-Chain" && m["type"] == "relay" {
				foundRawRelay = true
			}
		}
		if !foundRawRelay {
			t.Fatalf("expected legacy type: relay to be preserved verbatim at import (not silently rewritten), got %v", groups)
		}
		cand := session.Candidate{
			PlanID:   *compiled.PlanID,
			Plan:     compiled.Plan,
			Bindings: compiled.Bindings,
			Unbound:  compiled.Unbound,
		}
		rendered, err := shared.Render(t.Context(), cand, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rendered.Close() }()
		workDir := t.TempDir()
		cfgPath := filepath.Join(workDir, "rendered-relay.yaml")
		if err := os.WriteFile(cfgPath, rendered.Mihomo, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runMihomoTestCheck(t, mihomoBin, workDir, cfgPath)
		if err == nil {
			t.Fatalf("expected stock mihomo -t to reject rendered legacy relay config:\n%s", out)
		}
		if cat := shared.EngineCheck("mihomo", "", "preflight", 1, out, nil).Category; cat != "relay-unsupported" {
			t.Fatalf("expected relay-unsupported category, got %q (raw=%q)", cat, strings.TrimSpace(out))
		}
	})

	t.Run("T16_B6b_override_added_relay_preserved_and_stock_mihomo_rejects", func(t *testing.T) {
		mihomoBin := resolveStockMihomo(t)
		_, _, snap, _ := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		snap.Overrides = []catalog.Override{{
			ID:      1,
			Kind:    "yaml_merge",
			Name:    "InjectRelay",
			Content: "append-proxy-groups:\n  - name: Override-Relay\n    type: relay\n    proxies: [HK-01, JP-01]\n",
		}}
		compiled, err := compiler.Compile(t.Context(), snap, compiler.Options{})
		if err != nil || compiled.Error != nil {
			t.Fatalf("compile with relay override: err=%v reject=%v", err, compiled.Error)
		}
		groups, _ := compiled.Config["proxy-groups"].([]any)
		foundOverrideRelay := false
		for _, raw := range groups {
			if m, ok := raw.(map[string]any); ok && m["name"] == "Override-Relay" && m["type"] == "relay" {
				foundOverrideRelay = true
			}
		}
		if !foundOverrideRelay {
			t.Fatalf("expected finalize() to preserve override-added type: relay verbatim, got %v", groups)
		}
		cand := session.Candidate{
			PlanID:   *compiled.PlanID,
			Plan:     compiled.Plan,
			Bindings: compiled.Bindings,
			Unbound:  compiled.Unbound,
		}
		rendered, err := shared.Render(t.Context(), cand, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rendered.Close() }()
		workDir := t.TempDir()
		cfgPath := filepath.Join(workDir, "rendered-override-relay.yaml")
		if err := os.WriteFile(cfgPath, rendered.Mihomo, 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runMihomoTestCheck(t, mihomoBin, workDir, cfgPath)
		if err == nil {
			t.Fatalf("expected stock mihomo -t to reject override-added relay config:\n%s", out)
		}
		if cat := shared.EngineCheck("mihomo", "", "preflight", 1, out, nil).Category; cat != "relay-unsupported" {
			t.Fatalf("expected relay-unsupported category for override relay, got %q (raw=%q)", cat, strings.TrimSpace(out))
		}
	})

	t.Run("T06_T19_B7_D6_store_selected_forced_false_and_no_x_mimox_select", func(t *testing.T) {
		managed := compiler.DefaultManagedSettings()
		managed.Advanced = catalog.Config{
			"profile": catalog.Config{"store-selected": true},
		}
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml", compiler.Options{Managed: &managed})
		if _, hasDead := compiled.Config["x-mimox-select"]; hasDead {
			t.Fatalf("dead key x-mimox-select must not be emitted")
		}
		prof, _ := compiled.Config["profile"].(map[string]any)
		if prof["store-selected"] != false {
			t.Fatalf("compiler must force profile.store-selected=false even when advanced sets true, got %v", prof["store-selected"])
		}
		if prof["store-fake-ip"] != true {
			t.Fatalf("compiler must keep profile.store-fake-ip=true by default, got %v", prof["store-fake-ip"])
		}
		cand := session.Candidate{
			PlanID:   *compiled.PlanID,
			Plan:     compiled.Plan,
			Bindings: compiled.Bindings,
			Unbound:  compiled.Unbound,
		}
		// Check both desktop render() and Android shared.RenderHosted().
		rendered, err := shared.Render(t.Context(), cand, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rendered.Close() }()
		hosted, err := shared.RenderHosted(t.Context(), cand)
		if err != nil {
			t.Fatal(err)
		}
		for label, rawYAML := range map[string][]byte{"desktop": rendered.Mihomo, "hosted": hosted.Mihomo} {
			var doc map[string]any
			if err := yaml.Unmarshal(rawYAML, &doc); err != nil {
				t.Fatalf("%s unmarshal: %v", label, err)
			}
			rprof, _ := doc["profile"].(map[string]any)
			if rprof["store-selected"] != false {
				t.Fatalf("%s render must force profile.store-selected=false, got %v", label, rprof["store-selected"])
			}
			if rprof["store-fake-ip"] != true {
				t.Fatalf("%s render must preserve profile.store-fake-ip=true, got %v", label, rprof["store-fake-ip"])
			}
		}
	})

	t.Run("D4_stockengine_prepare_never_auto_writes_global", func(t *testing.T) {
		mihomoBin := resolveStockMihomo(t)
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		adapter, err := New(t.TempDir(), mihomoBin, "")
		if err != nil {
			t.Fatalf("stockengine.New: %v", err)
		}
		cand := session.Candidate{
			PrimaryGroup: "♻️ 手动切换",
			PlanID:       *compiled.PlanID,
			Plan:         compiled.Plan,
			Bindings:     compiled.Bindings,
			Unbound:      compiled.Unbound,
			Selections:   map[string]session.SelectionIntent{},
		}
		dep, err := adapter.Prepare(t.Context(), cand)
		if err != nil {
			t.Fatalf("stockengine.Prepare: %v", err)
		}
		if _, hasGlobal := dep.Selections["GLOBAL"]; hasGlobal {
			t.Fatalf("stockengine.Prepare must never auto-write GLOBAL selection: %+v", dep.Selections)
		}
	})
}

// TestPhase2StockEngineNativeGroupOrderAndTypes exercises a live locked Mihomo
// v1.19.34 process through stockengine.Adapter to verify Phase 2 runtime
// guarantees: YAML GroupOrder preservation, native Selector/URLTest/Fallback/
// LoadBalance/GLOBAL behavior, DIRECT default preservation, and URLTest
// Pin/Unpin without mutating unrelated groups.
func TestPhase2StockEngineNativeGroupOrderAndTypes(t *testing.T) {
	mihomoBin := resolveStockMihomo(t)
	const rawYAML = `
dns:
  enable: true
  enhanced-mode: fake-ip
  nameserver:
    - 1.1.1.1
proxies:
  - {name: HK-01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: JP-01, type: ss, server: 198.51.100.2, port: 443, cipher: aes-128-gcm, password: p2}
proxy-groups:
  - {name: Z-手动选择, type: select, proxies: [DIRECT, HK-01, JP-01, A-自动测速]}
  - {name: A-自动测速, type: url-test, proxies: [HK-01, JP-01], url: https://www.gstatic.com/generate_204, interval: 300}
  - {name: M-故障转移, type: fallback, proxies: [HK-01, JP-01], url: https://www.gstatic.com/generate_204, interval: 300}
  - {name: B-负载均衡, type: load-balance, proxies: [HK-01, JP-01], url: https://www.gstatic.com/generate_204, interval: 300}
  - {name: C-外层分流, type: select, proxies: [Z-手动选择, DIRECT]}
rules:
  - MATCH,C-外层分流
`
	ctx := t.Context()
	root := t.TempDir()
	store, err := catalog.OpenStore(ctx, filepath.Join(root, "catalog.db"), filepath.Join(root, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	profileID, err := store.CreateProfile(ctx, catalog.ProfileSettings{
		Kind: "local_yaml",
		Name: "phase2-live",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ApplySubscriptionContent(ctx, profileID, catalog.FetchResult{Body: []byte(rawYAML)}, catalog.RefreshOptions{Validate: compiler.ValidateSource}); err != nil {
		t.Fatal(err)
	}
	snap, err := store.Snapshot(ctx, profileID)
	if err != nil {
		t.Fatal(err)
	}
	managed := compiler.DefaultManagedSettings()
	managed.MixedPort = 0
	compiled, err := compiler.Compile(ctx, snap, compiler.Options{Managed: &managed})
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	// No primary group saved: the select group the first MATCH targets is
	// the automatic one (V2.3 §3.1).
	if compiled.PrimaryGroup != "C-外层分流" || compiled.PrimaryGroupStatus != compiler.PrimaryGroupAuto {
		t.Fatalf("unsaved primary group = %q (%q), want the MATCH target C-外层分流 (auto)", compiled.PrimaryGroup, compiled.PrimaryGroupStatus)
	}

	adapter, err := New(t.TempDir(), mihomoBin, "")
	if err != nil {
		t.Fatalf("stockengine.New: %v", err)
	}
	cand := session.Candidate{
		PlanID:     *compiled.PlanID,
		Plan:       compiled.Plan,
		Bindings:   compiled.Bindings,
		Unbound:    compiled.Unbound,
		GroupOrder: compiled.Groups,
		Selections: map[string]session.SelectionIntent{},
	}
	dep, err := adapter.Prepare(ctx, cand)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	dep.GroupOrder = cand.GroupOrder // as the Coordinator copies it
	if _, err := adapter.Activate(ctx, dep); err != nil {
		t.Fatalf("Activate: %v", err)
	}
	defer func() {
		_ = adapter.Stop(ctx)
	}()

	groups, err := adapter.ProxyGroups(ctx, dep.ID)
	if err != nil {
		t.Fatalf("ProxyGroups: %v", err)
	}
	gotNames := make([]string, 0, len(groups))
	byName := map[string]session.ProxyGroup{}
	for _, g := range groups {
		gotNames = append(gotNames, g.Name)
		byName[g.Name] = g
	}
	wantNames := []string{"Z-手动选择", "A-自动测速", "M-故障转移", "B-负载均衡", "C-外层分流", "GLOBAL"}
	if !reflect.DeepEqual(gotNames, wantNames) {
		t.Fatalf("live ProxyGroups order = %v, want %v", gotNames, wantNames)
	}
	if byName["Z-手动选择"].Current != "DIRECT" {
		t.Fatalf("Z-手动选择 must preserve DIRECT default, got %q", byName["Z-手动选择"].Current)
	}
	if byName["B-负载均衡"].Type != "LoadBalance" {
		t.Fatalf("B-负载均衡 type = %q, want LoadBalance", byName["B-负载均衡"].Type)
	}
	if byName["A-自动测速"].Type != "URLTest" || byName["M-故障转移"].Type != "Fallback" {
		t.Fatalf("auto group types mismatch: urltest=%q fallback=%q", byName["A-自动测速"].Type, byName["M-故障转移"].Type)
	}

	// Selecting on Z-手动选择 changes only Z-手动选择 and does not overwrite GLOBAL.
	initialGlobal := byName["GLOBAL"].Current
	if err := adapter.Select(ctx, "Z-手动选择", "JP-01"); err != nil {
		t.Fatalf("Select Z-手动选择 -> JP-01: %v", err)
	}
	groups, err = adapter.ProxyGroups(ctx, dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		byName[g.Name] = g
	}
	if byName["Z-手动选择"].Current != "JP-01" {
		t.Fatalf("Z-手动选择 current = %q, want JP-01", byName["Z-手动选择"].Current)
	}
	if byName["GLOBAL"].Current != initialGlobal {
		t.Fatalf("GLOBAL changed unexpectedly from %q to %q", initialGlobal, byName["GLOBAL"].Current)
	}

	// Operating real Mihomo GLOBAL directly leaves Z-手动选择 untouched.
	if err := adapter.Select(ctx, "GLOBAL", "HK-01"); err != nil {
		t.Fatalf("Select GLOBAL -> HK-01: %v", err)
	}
	// Pin and unpin native URLTest group against real Mihomo v1.19.34.
	if err := adapter.Select(ctx, "A-自动测速", "JP-01"); err != nil {
		t.Fatalf("Pin A-自动测速 -> JP-01: %v", err)
	}
	groups, err = adapter.ProxyGroups(ctx, dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		byName[g.Name] = g
	}
	if byName["GLOBAL"].Current != "HK-01" {
		t.Fatalf("GLOBAL current = %q, want HK-01", byName["GLOBAL"].Current)
	}
	if byName["Z-手动选择"].Current != "JP-01" {
		t.Fatalf("Z-手动选择 mutated by GLOBAL switch: %q", byName["Z-手动选择"].Current)
	}
	if byName["A-自动测速"].Fixed != "JP-01" {
		t.Fatalf("A-自动测速 fixed = %q, want JP-01", byName["A-自动测速"].Fixed)
	}
	if err := adapter.UnpinProxy(ctx, dep.ID, "A-自动测速"); err != nil {
		t.Fatalf("UnpinProxy A-自动测速: %v", err)
	}
	groups, err = adapter.ProxyGroups(ctx, dep.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, g := range groups {
		if g.Name == "A-自动测速" && g.Fixed != "" {
			t.Fatalf("A-自动测速 still fixed after UnpinProxy: %q", g.Fixed)
		}
	}
}

func intents(in map[string]compiler.SelectionIntent) map[string]session.SelectionIntent {
	out := map[string]session.SelectionIntent{}
	for group, intent := range in {
		out[group] = session.SelectionIntent{Member: intent.Member, Fixed: intent.Fixed}
	}
	return out
}
