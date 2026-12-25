package stockengine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// The topology questions the compiler no longer
// answers (a missing member, an empty group, a cycle, a missing rule
// target) are refused by the engine itself, as a structured check error.
func TestStockEngineRejectsWhatTheCompilerLeavesToIt(t *testing.T) {
	for _, c := range []struct{ name, yaml, category string }{
		{"missing member", "proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT, Missing]}\nrules: [\"MATCH,G\"]\n", "group[0]"},
		{"empty group", "proxy-groups:\n  - {name: G, type: select, proxies: []}\nrules: [\"MATCH,G\"]\n", "group[0]"},
		{"cycle", "proxy-groups:\n  - {name: A, type: select, proxies: [B]}\n  - {name: B, type: select, proxies: [A]}\nrules: [\"MATCH,A\"]\n", "group"},
		{"missing rule target", "proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\nrules: [\"DOMAIN,example.com,Nowhere\", \"MATCH,G\"]\n", "rule["},
		{"group lists itself", "proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT, G]}\nrules: [\"MATCH,G\"]\n", "group"},
		{"empty member", "proxy-groups:\n  - {name: G, type: select, proxies: [\"\", DIRECT]}\nrules: [\"MATCH,G\"]\n", "group"},
	} {
		t.Run(c.name, func(t *testing.T) {
			adapter, cand := liveCandidate(t, "proxies: []\n"+c.yaml, nil)
			_, err := adapter.Prepare(t.Context(), cand)
			var check *session.EngineCheckError
			var exited *exec.ExitError
			if !errors.As(err, &check) || !errors.As(err, &exited) {
				t.Fatalf("prepare = %v", err)
			}
			if !strings.HasPrefix(check.Category, c.category) || check.Engine != "mihomo" || check.Stage != "preflight" ||
				check.ExitCode != 1 || check.EngineVersion == "" || check.SanitizedMessage == "" {
				t.Fatalf("%+v", check)
			}
		})
	}
}

// A member the source repeats reaches mihomo repeated, and mihomo accepts
// it: the check refuses only what mihomo refuses.
func TestStockEngineAcceptsARepeatedMember(t *testing.T) {
	adapter, cand := liveCandidate(t, "proxies: []\nproxy-groups:\n  - {name: G, type: select, proxies: [DIRECT, REJECT, DIRECT]}\nrules: [\"MATCH,G\"]\n", nil)
	if _, err := adapter.Prepare(t.Context(), cand); err != nil {
		t.Fatalf("prepare = %v", err)
	}
}

// Redaction end to end on real mihomo: the engine echoes a rule line as it was
// written; whichever of the six credential kinds it holds is gone from the
// check error, the receipt, the session snapshot and the journal on disk,
// while the category and the engine's reason stay.
func TestStockEngineCheckErrorRedactsEndToEnd(t *testing.T) {
	for _, c := range []struct{ kind, payload, secret string }{
		{"uuid", "1b671a64-40d5-491e-99b0-da01ff1f3341", "1b671a64-40d5-491e-99b0-da01ff1f3341"},
		{"password field", "password=hunter2-secret", "hunter2-secret"},
		{"bearer", "Bearer eyJhbGciOiJIUzI1NiJ9.e30.c2ln", "eyJhbGciOiJIUzI1NiJ9.e30.c2ln"},
		{"url credentials", "https://alice:wonder1and@sub.example.com/list", "alice:wonder1and"},
		{"private key", "-----BEGIN PRIVATE KEY-----MIIBVQIBADANBgkqhkiG-----END PRIVATE KEY-----", "MIIBVQIBADANBgkqhkiG"},
		{"query auth", "sub.example.com/api?token=9f8e7d6c5b4a", "9f8e7d6c5b4a"},
	} {
		t.Run(c.kind, func(t *testing.T) {
			raw := "proxies: []\nproxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\nrules:\n  - 'DOMAIN-KEYWORD," + c.payload + ",Nowhere'\n  - MATCH,G\n"
			store, profileID := liveProfile(t, raw)
			adapter, err := New(t.TempDir(), resolveStockMihomo(t), "", Options{})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
			journal := filepath.Join(t.TempDir(), "state.json")
			coord, err := session.Open(t.Context(), statefile.New(journal), adapter, store.Epoch,
				func(ctx context.Context, id int64) (session.Candidate, error) {
					cand, _ := liveCompile(t, store, id)
					return cand, nil
				}, api.NewSelectionPersister(store), nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = coord.Shutdown(context.Background()) })

			req := session.Request{ClientID: "check", RequestID: c.kind, Command: "start", Payload: session.Payload{ProfileID: session.Counter(profileID)}}
			if _, err := coord.Submit(t.Context(), req); err != nil {
				t.Fatal(err)
			}
			receipt := waitReceipt(t, coord, req)
			if receipt.Status != session.Failed || receipt.Failure == nil {
				t.Fatalf("receipt = %+v", receipt)
			}
			snap, err := coord.Inspect(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			disk, err := os.ReadFile(journal)
			if err != nil {
				t.Fatal(err)
			}
			for where, text := range map[string]string{"receipt": receipt.Failure.Message, "snapshot": faultText(snap.Fault), "journal": string(disk)} {
				if strings.Contains(text, c.secret) {
					t.Errorf("%s kept %q: %s", where, c.secret, text)
				}
			}
			if !strings.Contains(receipt.Failure.Message, "mihomo configuration check: rule[") || !strings.Contains(receipt.Failure.Message, "proxy [Nowhere] not found") {
				t.Errorf("lost the category or the reason: %s", receipt.Failure.Message)
			}
		})
	}
}

func waitReceipt(t *testing.T, coord *session.Coordinator, req session.Request) session.Receipt {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		receipt, err := coord.Result(t.Context(), req.ClientID, req.RequestID, req.CatalogEpoch)
		if err != nil {
			t.Fatal(err)
		}
		if receipt.Status != session.Accepted {
			return receipt
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no terminal receipt")
	return session.Receipt{}
}

func faultText(f *session.Fault) string {
	if f == nil {
		return ""
	}
	return f.Message
}

// Relay migration on real mihomo: the legacy profile fails the engine's
// own check as relay-unsupported; the migrated one is saved through the
// product API only after mihomo -t passes on what it renders to, nothing
// of the check is left behind, and a migration mihomo refuses for another
// reason is not kept.
func TestStockEngineRelayMigrationSavesARunningProfile(t *testing.T) {
	root := t.TempDir()
	adapter, err := New(root, resolveStockMihomo(t), "", Options{SeedGeo: seedBundledGeo})
	if err != nil {
		t.Fatal(err)
	}
	// As the daemon does before serving: the bundled geodata, so the
	// default DNS template checks offline.
	store, err := catalog.OpenStore(t.Context(), filepath.Join(root, "catalog.db"), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	settings, err := api.OpenSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	srv := api.New(store, nil, settings, "check", adapter)
	post := func(path string, body any, status int, out any) string {
		t.Helper()
		data, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer check")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("POST %s: HTTP %d, want %d: %s", path, rec.Code, status, rec.Body)
		}
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatal(err)
			}
		}
		return rec.Body.String()
	}
	var legacy, migrated struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	post("/v1/profiles/import", api.ImportRequest{Name: "legacy", Content: readFixture(t, "06_legacy_relay.yaml")}, http.StatusCreated, &legacy)
	before, err := store.ReadSource(t.Context(), mustID(t, legacy.ID))
	if err != nil {
		t.Fatal(err)
	}
	cand, err := settings.Plan(t.Context(), store, mustID(t, legacy.ID))
	if err != nil {
		t.Fatal(err)
	}
	var check *session.EngineCheckError
	if err := adapter.Check(t.Context(), cand); !errors.As(err, &check) || check.Category != "relay-unsupported" {
		t.Fatalf("the legacy profile: %v", err)
	}

	post("/v1/profiles/migrate-relay/save", api.RelayMigrationRequest{ProfileID: api.ID(mustID(t, legacy.ID)), Name: "migrated"}, http.StatusCreated, &migrated)
	if migrated.ID == legacy.ID || migrated.Name != "migrated" {
		t.Fatalf("saved %+v", migrated)
	}
	cand, err = settings.Plan(t.Context(), store, mustID(t, migrated.ID))
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Check(t.Context(), cand); err != nil {
		t.Fatalf("the saved migration does not pass mihomo -t: %v", err)
	}
	if after, err := store.ReadSource(t.Context(), mustID(t, legacy.ID)); err != nil || !bytes.Equal(after.Text, before.Text) {
		t.Fatal("the original source changed")
	}

	// Migratable, but mihomo refuses it for another reason: not kept.
	var broken struct{ ID string }
	post("/v1/profiles/import", api.ImportRequest{Name: "broken", Content: []byte(strings.Replace(string(readFixture(t, "06_legacy_relay.yaml")), "MATCH,Main", "MATCH,Nowhere", 1))}, http.StatusCreated, &broken)
	body := post("/v1/profiles/migrate-relay/save", api.RelayMigrationRequest{ProfileID: api.ID(mustID(t, broken.ID))}, http.StatusUnprocessableEntity, nil)
	if !strings.Contains(body, "EngineCheckFailed") || !strings.Contains(body, "rule[") {
		t.Fatalf("refused migration: %s", body)
	}
	profiles, err := store.Profiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range profiles {
		if p.Name == "broken (dialer-proxy)" {
			t.Fatal("a migration mihomo refused was kept")
		}
	}
	if entries, err := os.ReadDir(filepath.Join(root, "session", "deployments")); err != nil || len(entries) != 0 {
		t.Fatalf("checks left deployments behind: %v %v", entries, err)
	}
}

func mustID(t *testing.T, id string) int64 {
	t.Helper()
	var n api.ID
	if err := json.Unmarshal([]byte(`"`+id+`"`), &n); err != nil {
		t.Fatal(err)
	}
	return int64(n)
}

// Numbers of the product's settings pass mihomo's own check, which refuses
// them as text.
func TestStockEngineTakesTheSettingNumbers(t *testing.T) {
	store, id := liveProfile(t, "proxies: []\nproxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\nrules: [\"MATCH,G\"]\n")
	root := t.TempDir()
	document := `{"version":2,"managed":{"mixedPort":0,"advanced":{"keep-alive-interval":45,"keep-alive-idle":600,"routing-mark":6666,"geo-update-interval":24,"tun":{"udp-timeout":300}},
		"dns":{"enable":true,"enhanced-mode":"fake-ip","nameserver":["223.5.5.5"],"cache-max-size":4096,"fake-ip-ttl":1}}}`
	if err := os.WriteFile(filepath.Join(root, "settings.json"), []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := api.OpenSettings(root)
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := New(root, resolveStockMihomo(t), "", Options{})
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := settings.Plan(t.Context(), store, id)
	if err != nil {
		t.Fatal(err)
	}
	if err := adapter.Check(t.Context(), candidate); err != nil {
		t.Fatal(err)
	}
}
