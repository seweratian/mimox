package stockengine

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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

func resolveStockMihomo(t *testing.T) string {
	t.Helper()
	if bin := strings.TrimSpace(os.Getenv("MIMOX_MIHOMO_BIN")); bin != "" {
		if _, err := os.Stat(bin); err != nil {
			t.Fatalf("MIMOX_MIHOMO_BIN=%q unavailable: %v", bin, err)
		}
		return bin
	}
	// Local Windows build output pinned by controlplane/upstream-manifest.json.
	candidate := filepath.Join("..", "..", "..", "build", "windows", "x64", "runner", "Release", "mihomo.exe")
	if _, err := os.Stat(candidate); err == nil {
		abs, err := filepath.Abs(candidate)
		if err == nil {
			return abs
		}
	}
	if os.Getenv("MIMOX_REQUIRE_STOCK") != "" {
		t.Fatal("MIMOX_REQUIRE_STOCK is set but MIMOX_MIHOMO_BIN is empty")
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
		// Baseline observation B6b: stockengine.checkOutput.category() currently
		// collapses the relay-unsupported error to generic "group[0]", losing the
		// actionable relay removal / dialer-proxy hint.
		cat := checkOutput(out).category()
		if cat != "group[0]" {
			t.Fatalf("expected baseline checkOutput.category() == \"group[0]\", got %q", cat)
		}
		t.Logf("baseline checkOutput.category() for relay error = %q (raw=%q)", cat, strings.TrimSpace(out))
	})
}

// TestPhase0FixturesCatalogImportCompileAndRender verifies that all valid
// fixtures round-trip through Catalog import, Compiler, and StockEngine render,
// and that the rendered configs pass real `mihomo -t`.
func TestPhase0FixturesCatalogImportCompileAndRender(t *testing.T) {
	fixtures := []string{
		"01_yukihasu_sanitized.yaml",
		"02_nested_groups_all_types.yaml",
		"03_dynamic_providers.yaml",
		"04_custom_global.yaml",
		"05_sub_dns_and_chained.yaml",
		"06b_legacy_relay_migrated.yaml",
	}
	mihomoBin := ""
	if bin := strings.TrimSpace(os.Getenv("MIMOX_MIHOMO_BIN")); bin != "" {
		mihomoBin = bin
	} else {
		candidate := filepath.Join("..", "..", "..", "build", "windows", "x64", "runner", "Release", "mihomo.exe")
		if _, err := os.Stat(candidate); err == nil {
			mihomoBin, _ = filepath.Abs(candidate)
		}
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
			opts, target := compiled.Selectors()
			cand := session.Candidate{
				PreferredNode:   compiled.PreferredNode,
				SelectorOptions: opts,
				GlobalTarget:    target,
				Inbounds:        session.Inbounds{Mixed: 0},
				PlanID:          *compiled.PlanID,
				Plan:            compiled.Plan,
				Bindings:        compiled.Bindings,
				Unbound:         compiled.Unbound,
				Selections:      compiled.Selections,
			}
			rendered, err := render(t.Context(), cand, nil)
			if err != nil {
				t.Fatalf("render(%s): %v", name, err)
			}
			defer func() { _ = rendered.close() }()

			if mihomoBin == "" {
				return
			}
			workDir := t.TempDir()
			for _, companion := range []string{"03_provider_nodes.yaml", "03_provider_rules.yaml"} {
				if err := os.WriteFile(filepath.Join(workDir, companion), readFixture(t, companion), 0o600); err != nil {
					t.Fatalf("stage companion %s: %v", companion, err)
				}
			}
			cfgPath := filepath.Join(workDir, "rendered.yaml")
			if err := os.WriteFile(cfgPath, rendered.mihomo, 0o600); err != nil {
				t.Fatalf("write rendered yaml: %v", err)
			}
			out, err := runMihomoTestCheck(t, mihomoBin, workDir, cfgPath)
			if err != nil {
				t.Fatalf("rendered %s failed mihomo -t: %v\noutput:\n%s\nyaml:\n%s", name, err, out, string(rendered.mihomo))
			}
		})
	}
}

// TestPhase0BaselineDefectSnapshots records the exact pre-refactoring defects
// present on main@dd32e178 so subsequent Phases 1-4 can replace these baseline
// snapshots with Native-First assertions.
func TestPhase0BaselineDefectSnapshots(t *testing.T) {
	t.Run("B1_hardenRespectRulesDNS_mutates_yukihasu_dns", func(t *testing.T) {
		var rawDoc map[string]any
		if err := yaml.Unmarshal(readFixture(t, "01_yukihasu_sanitized.yaml"), &rawDoc); err != nil {
			t.Fatal(err)
		}
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		origDNS := rawDoc["dns"]
		compiledDNS := compiled.Config["dns"]
		if reflect.DeepEqual(origDNS, compiledDNS) {
			t.Fatal("expected baseline dd32e178 hardenRespectRulesDNS to mutate subscription dns")
		}
		dnsMap, _ := compiledDNS.(map[string]any)
		fb, _ := dnsMap["fallback"].([]any)
		if len(fb) <= 2 {
			t.Fatalf("expected baseline hardenRespectRulesDNS to append DoH to fallback, got %v", fb)
		}
	})

	t.Run("B2_injectChainedDNS_mutates_airport_native_dialer_proxy_dns", func(t *testing.T) {
		_, _, _, compiled := importAndCompileFixture(t, "05_sub_dns_and_chained.yaml")
		dnsMap, _ := compiled.Config["dns"].(map[string]any)
		policyMap, _ := dnsMap["proxy-server-nameserver-policy"].(map[string]any)
		if _, injected := policyMap["airport-exit.example.invalid"]; !injected {
			t.Fatalf("expected baseline dd32e178 injectChainedDNS to inject airport-native dialer-proxy host, got %v", policyMap)
		}
	})

	t.Run("B3_B4_B5_selectors_guess_preferExit_skips_direct_and_synthetic_global", func(t *testing.T) {
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		opts, guessed := compiled.Selectors()
		if guessed != "♻️ 手动切换" {
			t.Fatalf("expected baseline Selectors() to guess ♻️ 手动切换, got %q", guessed)
		}
		cand := session.Candidate{
			SelectorOptions: opts,
			GlobalTarget:    guessed,
			Selections:      map[string]string{},
		}
		cand.PreferExit()
		if cand.Selections["♻️ 手动切换"] != "HK-01" {
			t.Fatalf("expected baseline PreferExit() to skip leading DIRECT to HK-01, got %q", cand.Selections["♻️ 手动切换"])
		}
		groups := compiled.PolicyGroups(cand.Selections)
		hasSyntheticGlobal := false
		for _, g := range groups {
			if g.Name == "GLOBAL" {
				hasSyntheticGlobal = true
			}
		}
		if !hasSyntheticGlobal {
			t.Fatal("expected baseline PolicyGroups() to synthesize GLOBAL when profile omits it")
		}
	})

	t.Run("B6_legacy_relay_silently_rewritten_at_catalog_import_time", func(t *testing.T) {
		// Baseline defect discovered on dd32e178: catalog/subscription.go:195
		// silently rewrites `type: relay` into `type: select` + synthetic
		// `"Relay-Chain » Hop-2"` dialer-proxy node at import time (in addition
		// to compiler/finalize.go:160 after overrides), preventing native Mihomo
		// validation from ever seeing `type: relay`.
		_, _, _, compiled := importAndCompileFixture(t, "06_legacy_relay.yaml")
		groups, _ := compiled.Config["proxy-groups"].([]any)
		foundRewrittenSelect := false
		for _, raw := range groups {
			if m, ok := raw.(map[string]any); ok && m["name"] == "Relay-Chain" && m["type"] == "select" {
				foundRewrittenSelect = true
			}
		}
		if !foundRewrittenSelect {
			t.Fatalf("expected baseline catalog/subscription.go to rewrite Relay-Chain to select, got %v", groups)
		}
	})

	t.Run("B7_compiler_emits_store_selected_true_while_render_flips_false", func(t *testing.T) {
		_, _, _, compiled := importAndCompileFixture(t, "01_yukihasu_sanitized.yaml")
		prof, _ := compiled.Config["profile"].(map[string]any)
		if prof["store-selected"] != true {
			t.Fatalf("expected baseline compiler to emit store-selected=true, got %v", prof["store-selected"])
		}
		cand := session.Candidate{
			PlanID:   *compiled.PlanID,
			Plan:     compiled.Plan,
			Bindings: compiled.Bindings,
			Unbound:  compiled.Unbound,
		}
		rendered, err := render(t.Context(), cand, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = rendered.close() }()
		var doc map[string]any
		if err := yaml.Unmarshal(rendered.mihomo, &doc); err != nil {
			t.Fatal(err)
		}
		rprof, _ := doc["profile"].(map[string]any)
		if rprof["store-selected"] != false {
			t.Fatalf("expected baseline render to flip store-selected=false, got %v", rprof["store-selected"])
		}
	})
}
