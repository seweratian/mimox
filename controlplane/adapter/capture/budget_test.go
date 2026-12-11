package capture

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// slowRunner wraps a fake settings tool. A command it holds runs until its
// context ends, as a hung gsettings or kreadconfig would; a slow one takes
// delay. Unlike fakeRunner it honors the context it is given.
type slowRunner struct {
	*fakeRunner
	hold  func(name string, args []string) bool
	delay time.Duration
	calls atomic.Int32
}

func (r *slowRunner) Run(ctx context.Context, name string, args []string, in []byte) ([]byte, error) {
	r.calls.Add(1)
	if r.hold != nil && r.hold(name, args) {
		<-ctx.Done()
		return nil, errors.New("signal: killed")
	}
	if r.delay > 0 {
		select {
		case <-time.After(r.delay):
		case <-ctx.Done():
			return nil, errors.New("signal: killed")
		}
	}
	return r.fakeRunner.Run(ctx, name, args, in)
}

func shorten(t *testing.T, budget, command, notify time.Duration) {
	t.Helper()
	b, c, n := operationBudget, desktopCommandTimeout, desktopNotifyTimeout
	operationBudget, desktopCommandTimeout, desktopNotifyTimeout = budget, command, notify
	t.Cleanup(func() { operationBudget, desktopCommandTimeout, desktopNotifyTimeout = b, c, n })
}

func within(t *testing.T, limit time.Duration, what string, f func()) {
	t.Helper()
	start := time.Now()
	f()
	if took := time.Since(start); took > limit {
		t.Fatalf("%s took %s, want under %s", what, took, limit)
	}
}

// Canceling the session's context ends a hung settings tool at once, and
// the operation returns context.Canceled.
func TestDesktopCaptureStopsWhenTheCallerCancels(t *testing.T) {
	shorten(t, time.Minute, time.Minute, time.Second)
	for name, setup := range map[string]func() (*slowRunner, map[string]string){
		"gnome": func() (*slowRunner, map[string]string) {
			return &slowRunner{fakeRunner: gnomeRunner(newFakeGnome())}, gnomeSession
		},
		"kde": func() (*slowRunner, map[string]string) {
			return &slowRunner{fakeRunner: kdeRunner(newFakeKDE(), "6")}, kdeSession
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, env := setup()
			a, err := NewDesktop(t.TempDir(), desktopEnv(env), r)
			if err != nil || !a.Capabilities().SystemProxySupported {
				t.Fatalf("NewDesktop = %v", err)
			}
			if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
				t.Fatal(err)
			}
			var hung atomic.Bool
			hung.Store(true)
			r.hold = func(string, []string) bool { return hung.Load() }
			ops := map[string]func(context.Context) error{
				"observe": func(ctx context.Context) error { _, err := a.Observe(ctx, nil, true); return err },
				"apply":   func(ctx context.Context) error { _, err := a.Apply(ctx, testDeployment(17891)); return err },
				"release": func(ctx context.Context) error { _, err := a.Release(ctx); return err },
				"repair":  func(ctx context.Context) error { _, err := a.Repair(ctx, "restoreOriginal"); return err },
			}
			for op, call := range ops {
				ctx, cancel := context.WithCancel(t.Context())
				time.AfterFunc(20*time.Millisecond, cancel)
				within(t, time.Second, op, func() {
					if err := call(ctx); !errors.Is(err, context.Canceled) {
						t.Fatalf("%s with a hung tool = %v, want context.Canceled", op, err)
					}
				})
			}
			hung.Store(false)
			if _, err := a.Release(t.Context()); err != nil {
				t.Fatalf("release once the tool answers: %v", err)
			}
		})
	}
}

// Every read and write of one operation shares its budget: tools that are
// each quick enough still cannot stretch an Apply past it.
func TestDesktopCaptureSharesOneBudgetPerOperation(t *testing.T) {
	const budget = 150 * time.Millisecond
	shorten(t, budget, 100*time.Millisecond, time.Second)
	k := newFakeGnome()
	original := k.snapshot()
	r := &slowRunner{fakeRunner: gnomeRunner(k)}
	a := desktopAdapter(t, gnomeSession, r.fakeRunner)
	a.store = GnomeStore{Runner: r, Tool: "gsettings"}
	r.delay = 40 * time.Millisecond // each call fits; ten reads alone do not

	var err error
	within(t, budget+200*time.Millisecond, "apply", func() {
		_, err = a.Apply(t.Context(), testDeployment(17890))
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("apply past the budget = %v, want its deadline", err)
	}
	if calls := r.calls.Load(); calls > int32(budget/r.delay)+1 {
		t.Fatalf("%d tool calls ran in a %s budget", calls, budget)
	}
	if !reflect.DeepEqual(k.snapshot(), original) {
		t.Fatal("the operation wrote settings after its budget ran out")
	}
}

// A hung gsettings while the desktop is detected makes capture unavailable
// within one command timeout; it never holds startup.
func TestDesktopDetectionGivesUpOnAHungSchemaProbe(t *testing.T) {
	shorten(t, time.Minute, 50*time.Millisecond, time.Second)
	r := &slowRunner{fakeRunner: gnomeRunner(newFakeGnome()),
		hold: func(_ string, args []string) bool { return args[0] == "list-keys" }}
	var a *Adapter
	within(t, time.Second, "detection", func() {
		var err error
		if a, err = NewDesktop(t.TempDir(), desktopEnv(gnomeSession), r); err != nil {
			t.Fatal(err)
		}
	})
	fact, err := a.Apply(t.Context(), testDeployment(17890))
	if a.Capabilities().SystemProxySupported || !errors.Is(err, ErrUnsupported) ||
		!strings.Contains(fact.Reason.Message, gnomeSchemaID) {
		t.Fatalf("hung probe: supported=%v, %v, %+v", a.Capabilities().SystemProxySupported, err, fact.Reason)
	}
}

// KDE's reload signal is best effort: a hung dbus-send costs at most the
// notify timeout.
func TestKDENotifyIsBounded(t *testing.T) {
	shorten(t, time.Minute, time.Minute, 30*time.Millisecond)
	r := &slowRunner{fakeRunner: kdeRunner(newFakeKDE(), "6"),
		hold: func(name string, _ []string) bool { return name == "dbus-send" }}
	a, err := NewDesktop(t.TempDir(), desktopEnv(kdeSession), r)
	if err != nil {
		t.Fatal(err)
	}
	within(t, time.Second, "apply with a hung dbus-send", func() {
		if _, err := a.Apply(t.Context(), testDeployment(17890)); err != nil {
			t.Fatal(err)
		}
	})
}

// It follows the operation's context as well: once that is canceled, the
// signal gives up at once instead of waiting out its own timeout.
func TestKDENotifyFollowsTheOperationContext(t *testing.T) {
	shorten(t, time.Minute, time.Minute, 5*time.Second)
	r := &slowRunner{fakeRunner: kdeRunner(newFakeKDE(), "6"),
		hold: func(name string, _ []string) bool { return name == "dbus-send" }}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	within(t, time.Second, "notify after the operation was canceled", func() {
		boundStore{KDEStore{Runner: r}, ctx}.Notify()
	})
	if r.calls.Load() != 1 {
		t.Fatalf("%d dbus-send calls, want 1", r.calls.Load())
	}
}

// An authenticated GNOME HTTP proxy is never taken over: MimoX would leave
// its account switched on over the local port and cannot restore it.
func TestGnomeRefusesAnAuthenticatedProxyWithoutWriting(t *testing.T) {
	for _, mode := range []string{"'manual'", "'none'"} {
		t.Run(mode, func(t *testing.T) {
			k := newFakeGnome()
			k.set("org.gnome.system.proxy mode", mode)
			k.set("org.gnome.system.proxy.http use-authentication", "true")
			k.set("org.gnome.system.proxy.http authentication-user", "'alice'")
			k.set("org.gnome.system.proxy.http authentication-password", "'s3cret'")
			original := k.snapshot()
			r := gnomeRunner(k)
			a := desktopAdapter(t, gnomeSession, r)
			fact, err := a.Apply(t.Context(), testDeployment(17890))
			if err == nil || fact.Reason == nil || fact.Reason.Code != "UnsupportedSetting" ||
				!strings.Contains(fact.Reason.Message, "authenticated HTTP proxy") {
				t.Fatalf("apply = %+v, %v", fact.Reason, err)
			}
			if r.writes() != 0 || !reflect.DeepEqual(k.snapshot(), original) || receiptExists(a.receiptPath) {
				t.Fatal("an authenticated proxy was touched")
			}
			for _, call := range r.calls {
				if strings.Contains(call, "authentication-user") || strings.Contains(call, "authentication-password") {
					t.Fatalf("the account was read: %s", call)
				}
			}
		})
	}
}

func TestGnomeTakesOverAndRestoresAProxyWithoutAuthentication(t *testing.T) {
	k := newFakeGnome()
	k.set("org.gnome.system.proxy mode", "'manual'")
	k.set("org.gnome.system.proxy.http host", "'corp-proxy'")
	k.set("org.gnome.system.proxy.http port", "3128")
	original := k.snapshot()
	a := desktopAdapter(t, gnomeSession, gnomeRunner(k))
	fact, err := a.Apply(t.Context(), testDeployment(17890))
	if err != nil || fact.Owner != session.OwnerMimoX {
		t.Fatalf("apply = %+v, %v", fact, err)
	}
	if got := k.snapshot()["org.gnome.system.proxy.http use-authentication"]; got != "false" {
		t.Fatalf("use-authentication = %s during capture", got)
	}
	if _, err := a.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(k.snapshot(), original) || receiptExists(a.receiptPath) {
		t.Fatalf("restored = %v, want %v", k.snapshot(), original)
	}
}
