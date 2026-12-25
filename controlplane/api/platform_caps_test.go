package api

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/androidhost"
	"github.com/seweratian/mimox/controlplane/adapter/statefile"
	"github.com/seweratian/mimox/controlplane/session"
)

type stubCoupledCapture struct {
	supported bool
	coupled   bool
}

func (s stubCoupledCapture) Capabilities() session.Capabilities {
	return session.Capabilities{SystemProxySupported: s.supported}
}
func (s stubCoupledCapture) CaptureCoupledWithEngine() bool { return s.coupled }
func (s stubCoupledCapture) Observe(context.Context, *session.Deployment, bool) (session.ResourceFact, error) {
	return session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}
func (s stubCoupledCapture) Apply(context.Context, session.Deployment) (session.ResourceFact, error) {
	return session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}
func (s stubCoupledCapture) Release(context.Context) (session.ResourceFact, error) {
	return session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}
func (s stubCoupledCapture) Repair(context.Context, string) (session.ResourceFact, error) {
	return session.ResourceFact{Observed: session.ResourceOff, Owner: session.OwnerNone}, nil
}

func TestHelloOperationsMatchPlatformCapabilities(t *testing.T) {
	openCoord := func(t *testing.T, cap session.CaptureAdapter, priv session.PrivilegedAdapter) (*Server, func()) {
		t.Helper()
		srv, store := testAPI(t)
		coord, err := session.OpenWithPrivileged(
			t.Context(),
			statefile.New(filepath.Join(t.TempDir(), "state.json")),
			&testDriver{},
			store.Epoch,
			func(ctx context.Context, id int64) (session.Candidate, error) {
				return srv.settings.Plan(ctx, store, id)
			}, NewSelectionPersister(store),
			cap,
			priv,
			func(ctx context.Context, mode string) (session.PrivilegedIntent, error) {
				return srv.settings.PlanPrivileged(ctx, store, mode)
			},
		)
		if err != nil {
			t.Fatal(err)
		}
		srv.coordinator = coord
		return srv, func() {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			_ = coord.Shutdown(ctx)
		}
	}

	readOps := func(t *testing.T, srv *Server) []string {
		t.Helper()
		var out struct {
			Operations []string `json:"operations"`
		}
		call(t, srv, http.MethodGet, "/v1/hello", nil, http.StatusOK, &out)
		return out.Operations
	}

	t.Run("android coupled capture omits setSystemProxy and privileged ops", func(t *testing.T) {
		srv, cleanup := openCoord(t, stubCoupledCapture{supported: true, coupled: true}, nil)
		defer cleanup()
		ops := readOps(t, srv)
		for _, forbidden := range []string{
			"session.setSystemProxy",
			"session.set_privileged",
			"proxifierRule.list",
			"proxifierRule.upsert",
			"proxifierRule.delete",
			"proxifierRule.reorder",
		} {
			if slices.Contains(ops, forbidden) {
				t.Errorf("android hello unexpectedly advertises %s", forbidden)
			}
		}
		if !slices.Contains(ops, "session.repairSystemProxy") {
			t.Errorf("android hello missing session.repairSystemProxy")
		}
	})

	t.Run("headless host without capture omits systemProxy and privileged ops", func(t *testing.T) {
		srv, cleanup := openCoord(t, stubCoupledCapture{supported: false, coupled: false}, nil)
		defer cleanup()
		ops := readOps(t, srv)
		for _, forbidden := range []string{
			"session.setSystemProxy",
			"session.repairSystemProxy",
			"session.set_privileged",
			"proxifierRule.list",
		} {
			if slices.Contains(ops, forbidden) {
				t.Errorf("headless hello unexpectedly advertises %s", forbidden)
			}
		}
	})

	t.Run("windows desktop with privileged adapter advertises capture and proxifier ops", func(t *testing.T) {
		srv, cleanup := openCoord(t, stubCoupledCapture{supported: true, coupled: false}, &stubPrivAdapter{})
		defer cleanup()
		ops := readOps(t, srv)
		for _, required := range []string{
			"session.setSystemProxy",
			"session.repairSystemProxy",
			"session.set_privileged",
			"proxifierRule.list",
			"proxifierRule.upsert",
		} {
			if !slices.Contains(ops, required) {
				t.Errorf("windows hello missing %s", required)
			}
		}
	})
}

func TestAndroidHostInstalledVersionsReportsEmbedded(t *testing.T) {
	var a *androidhost.Adapter
	got := a.InstalledVersions()
	if got["mihomo"] != "embedded" || got["xray"] != "embedded" {
		b, _ := json.Marshal(got)
		t.Fatalf("androidhost InstalledVersions = %s, want embedded for mihomo and xray", b)
	}
}
