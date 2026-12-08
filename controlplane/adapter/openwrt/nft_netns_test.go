package openwrt

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

// netnsRunner runs the real nft inside a throwaway network namespace, so the
// rules never reach the host's own traffic or firewall.
type netnsRunner struct{ namespace string }

func (netnsRunner) LookPath(string) (string, error) { return "nft", nil }

func (r netnsRunner) Run(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	return ExecRunner{}.Run(ctx, "sudo", append([]string{"-n", "ip", "netns", "exec", r.namespace, name}, args...), stdin)
}

// TestRealNftablesInNamespace loads, reads back, re-checks and removes the
// rendered ruleset with the real nft. CI sets MIMOX_NFT_NETNS to a namespace
// it created; everywhere else the test is skipped.
func TestRealNftablesInNamespace(t *testing.T) {
	namespace := os.Getenv("MIMOX_NFT_NETNS")
	if namespace == "" {
		t.Skip("set MIMOX_NFT_NETNS to an existing network namespace (needs sudo and nft)")
	}
	runner := netnsRunner{namespace}
	for name, spec := range map[string]GatewaySpec{
		"dual stack with router and DNS": testSpec(),
		"IPv4 LAN only":                  {LanSubnets: []string{"192.168.1.0/24"}, IPv4: true, RedirectPort: 7892, RoutingMark: 1},
		"IPv6 router only": {RouterSelf: true, IPv6: true, RedirectPort: 7892, RoutingMark: 7,
			ManagementPorts: []int{8443}, ExcludeSubnets: []string{"2001:db8::/32"}},
	} {
		t.Run(name, func(t *testing.T) {
			adapter, err := New(t.TempDir(), spec, runner)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _, _ = adapter.Release(context.Background()) })
			fact, err := adapter.Apply(t.Context(), deployment)
			if err != nil {
				t.Fatalf("apply: %v\n%s", err, adapter.Ruleset())
			}
			requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
			// A second listing must give the same digest despite new handles.
			if fact, err = adapter.Observe(t.Context(), &deployment, true); err != nil {
				t.Fatal(err)
			}
			requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
			// Replacing our own table is atomic and keeps ownership.
			if fact, err = adapter.Apply(t.Context(), deployment); err != nil {
				t.Fatal(err)
			}
			requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")

			// An outside edit changes the digest.
			if _, err := runner.Run(t.Context(), "nft", []string{"add", "rule", TableFamily, TableName,
				firstChain(adapter.Ruleset()), "meta", "l4proto", "udp", "return"}, nil); err != nil {
				t.Fatal(err)
			}
			if fact, err = adapter.Observe(t.Context(), &deployment, true); err != nil {
				t.Fatal(err)
			}
			requireFact(t, fact, session.ResourceOn, session.OwnerMixed, "ExternalConflict")
			if fact, err = adapter.Repair(t.Context(), "restoreOriginal"); err != nil {
				t.Fatal(err)
			}
			requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")
		})
	}
}

func firstChain(ruleset string) string {
	for _, line := range strings.Split(ruleset, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "chain "); ok {
			return strings.TrimSuffix(name, " {")
		}
	}
	return ""
}
