package openwrt

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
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

// TestRealHelperOverUnixSocket drives the real nft through the helper on a
// real Unix socket, with the SO_PEERCRED check, as mimoxd does on a router.
func TestRealHelperOverUnixSocket(t *testing.T) {
	namespace := os.Getenv("MIMOX_NFT_NETNS")
	if namespace == "" {
		t.Skip("set MIMOX_NFT_NETNS to an existing network namespace (needs sudo and nft)")
	}
	runner := netnsRunner{namespace}
	serve := func(allow uint32) (*HelperServer, string) {
		server, err := NewHelperServer(t.TempDir(), runner, allow)
		if err != nil {
			t.Fatal(err)
		}
		socket := filepath.Join(t.TempDir(), "gateway.sock")
		listener, err := net.Listen("unix", socket)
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
			_, _ = server.Release(context.Background())
		})
		return server, socket
	}
	uid := uint32(os.Getuid())
	server, socket := serve(uid)
	spec := GatewaySpec{LanSubnets: []string{"192.168.1.0/24"}, IPv4: true, RedirectPort: 7892, RoutingMark: 1}
	client, err := NewHelperClient(socket, spec)
	if err != nil {
		t.Fatal(err)
	}
	if !client.Capabilities().SystemProxySupported {
		t.Fatal("helper with nft is not supported")
	}
	fact, err := client.Apply(t.Context(), deployment)
	if err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if fact, err = client.Observe(t.Context(), &deployment, true); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMimoX, "")
	if _, err := runner.Run(t.Context(), "nft", []string{"add", "rule", TableFamily, TableName,
		firstChain(render(normalized(t, spec))), "meta", "l4proto", "udp", "return"}, nil); err != nil {
		t.Fatal(err)
	}
	if fact, err = client.Observe(t.Context(), &deployment, true); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOn, session.OwnerMixed, "ExternalConflict")
	if fact, err = client.Repair(t.Context(), "restoreOriginal"); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")
	if _, err := client.Apply(t.Context(), deployment); err != nil {
		t.Fatal(err)
	}
	if fact, err = client.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")
	// The helper's own shutdown release finds nothing left to remove.
	if fact, err = server.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	requireFact(t, fact, session.ResourceOff, session.OwnerNone, "")

	if uid == 0 {
		t.Log("running as root: the refused-user case needs a non-root test user")
		return
	}
	_, refusedSocket := serve(uid + 1)
	refused, err := NewHelperClient(refusedSocket, spec)
	if err != nil {
		t.Fatal(err)
	}
	if refused.Capabilities().SystemProxySupported {
		t.Fatal("helper answered a user it does not allow")
	}
	// Rejected peers get no protocol reply. Only an authenticated
	// helper can report nftables as unsupported.
	fact, err = refused.Apply(t.Context(), deployment)
	if !errors.Is(err, errHelperDown) || errors.Is(err, ErrUnsupported) || fact.Reason == nil || fact.Reason.Code != "HelperUnavailable" {
		t.Fatalf("apply by a refused user: %v", err)
	}
}

func normalized(t *testing.T, spec GatewaySpec) GatewaySpec {
	t.Helper()
	normal, err := spec.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	return normal
}

func firstChain(ruleset string) string {
	for _, line := range strings.Split(ruleset, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "chain "); ok {
			return strings.TrimSuffix(name, " {")
		}
	}
	return ""
}
