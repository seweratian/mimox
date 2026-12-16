package stockengine

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/api"
	"github.com/seweratian/mimox/controlplane/session"
)

// §5.3 on real mihomo: the topology questions the compiler no longer
// answers (a missing member, an empty group, a cycle, a missing rule
// target) are refused by the engine itself, as a structured check error.
func TestPhase4StockEngineRejectsWhatTheCompilerLeavesToIt(t *testing.T) {
	for _, c := range []struct{ name, yaml, category string }{
		{"missing member", "proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT, Missing]}\nrules: [\"MATCH,G\"]\n", "group[0]"},
		{"empty group", "proxy-groups:\n  - {name: G, type: select, proxies: []}\nrules: [\"MATCH,G\"]\n", "group[0]"},
		{"cycle", "proxy-groups:\n  - {name: A, type: select, proxies: [B]}\n  - {name: B, type: select, proxies: [A]}\nrules: [\"MATCH,A\"]\n", "group"},
		{"missing rule target", "proxy-groups:\n  - {name: G, type: select, proxies: [DIRECT]}\nrules: [\"DOMAIN,example.com,Nowhere\", \"MATCH,G\"]\n", "rule["},
	} {
		t.Run(c.name, func(t *testing.T) {
			adapter, cand := phase3Candidate(t, "proxies: []\n"+c.yaml, nil)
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

// R8 end to end on real mihomo: the engine echoes a rule line as it was
// written; whichever of the six credential kinds it holds is gone from the
// check error, the receipt, the session snapshot and the journal on disk,
// while the category and the engine's reason stay.
func TestPhase4StockEngineCheckErrorRedactsEndToEnd(t *testing.T) {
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
			store, profileID := phase3Profile(t, raw)
			adapter, err := New(t.TempDir(), resolveStockMihomo(t), "")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
			journal := filepath.Join(t.TempDir(), "state.json")
			coord, err := session.Open(t.Context(), statefile.New(journal), adapter, store.Epoch,
				func(ctx context.Context, id int64) (session.Candidate, error) {
					cand, _ := phase3Compile(t, store, id)
					return cand, nil
				}, api.NewSelectionPersister(store))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = coord.Shutdown(context.Background()) })

			req := session.Request{ClientID: "phase4", RequestID: c.kind, Command: "start", Payload: session.Payload{ProfileID: session.Counter(profileID)}}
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

