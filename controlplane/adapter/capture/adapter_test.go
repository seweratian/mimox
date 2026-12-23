package capture

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

type memoryStore struct {
	mu         sync.Mutex
	values     Snapshot
	failWrite  string
	readCount  int
	beforeRead func(int, *memoryStore)
	writes     []string
}

func newMemoryStore() *memoryStore {
	return &memoryStore{values: Snapshot{
		"ProxyEnable":   DWORD(0),
		"ProxyServer":   SZ(""),
		"ProxyOverride": SZ("custom-bypass"),
		"AutoConfigURL": SZ("https://pac.example/config.pac"),
	}}
}

func (s *memoryStore) Read(ctx context.Context) (Snapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readCount++
	if s.beforeRead != nil {
		s.beforeRead(s.readCount, s)
	}
	return cloneSnapshot(s.values), nil
}
func (s *memoryStore) Write(ctx context.Context, field string, value Value) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failWrite == field {
		return errors.New("injected write failure")
	}
	value.Data = append([]byte(nil), value.Data...)
	s.values[field] = value
	s.writes = append(s.writes, field)
	return nil
}
func (s *memoryStore) Notify(context.Context) {}
func (s *memoryStore) set(field string, value Value) {
	s.mu.Lock()
	defer s.mu.Unlock()
	value.Data = append([]byte(nil), value.Data...)
	s.values[field] = value
}
func (s *memoryStore) snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneSnapshot(s.values)
}
func (s *memoryStore) writeLog() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.writes...)
}

func testAdapter(t *testing.T, store Store) *Adapter {
	t.Helper()
	a, err := NewWithStore(t.TempDir(), store, WindowsSchema)
	if err != nil {
		t.Fatal(err)
	}
	return a
}
func testDeployment(port int) session.Deployment {
	return session.Deployment{ID: "test", MixedPort: port}
}

func TestCapturePreservesOriginalPACAndBypassAcrossPortChanges(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	a := testAdapter(t, store)
	first, err := a.Apply(t.Context(), testDeployment(7890))
	if err != nil || !activeEndpoint(first) || first.Target != "127.0.0.1:7890" {
		t.Fatalf("first apply = %+v, %v", first, err)
	}
	saved, err := receiptOriginal(a.receiptPath)
	if err != nil || !WindowsSchema.snapshotsEqual(saved, original) {
		t.Fatalf("original receipt = %+v, %v", saved, err)
	}
	second, err := a.Apply(t.Context(), testDeployment(7891))
	if err != nil || !activeEndpoint(second) || second.Target != "127.0.0.1:7891" {
		t.Fatalf("port update = %+v, %v", second, err)
	}
	saved, err = receiptOriginal(a.receiptPath)
	if err != nil || !WindowsSchema.snapshotsEqual(saved, original) {
		t.Fatalf("port update replaced earliest original: %+v, %v", saved, err)
	}
	released, err := a.Release(t.Context())
	if err != nil || released.Owner != session.OwnerExternal || released.Observed != session.ResourceOn {
		t.Fatalf("release = %+v, %v", released, err)
	}
	if current := store.snapshot(); !WindowsSchema.snapshotsEqual(current, original) {
		t.Fatalf("original PAC and bypass not restored: %+v", current)
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("receipt remains after verified release")
	}
}

func TestApplyWriteFailureRollsBackOnlyValuesWrittenByMimoX(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	store.failWrite = "ProxyOverride"
	a := testAdapter(t, store)
	_, err := a.Apply(t.Context(), testDeployment(7890))
	if err == nil {
		t.Fatal("expected injected write failure")
	}
	if current := store.snapshot(); !WindowsSchema.snapshotsEqual(current, original) {
		t.Fatalf("partial apply was not rolled back: %+v", current)
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("settled failed apply left a receipt")
	}
}

func TestApplyDetectsExternalWriteBeforeFieldAndPreservesIt(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	store.beforeRead = func(n int, s *memoryStore) {
		if n == 4 {
			s.values["ProxyOverride"] = SZ("external-bypass")
		}
	}
	a := testAdapter(t, store)
	_, err := a.Apply(t.Context(), testDeployment(7890))
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("apply error = %v, want conflict", err)
	}
	current := store.snapshot()
	if current["ProxyOverride"].stringValue() != "external-bypass" {
		t.Fatal("external value was overwritten")
	}
	if !current["ProxyEnable"].Equal(original["ProxyEnable"]) || !current["ProxyServer"].Equal(original["ProxyServer"]) {
		t.Fatal("previously written MimoX fields were not rolled back")
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("receipt remains after complete rollback")
	}
}

func TestCompleteExternalTakeoverDropsReceiptWithoutWriting(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	for _, field := range Fields {
		store.set(field, SZ("external-"+field))
	}
	before := store.snapshot()
	beforeWrites := len(store.writeLog())
	fact, err := a.Release(t.Context())
	if err != nil || fact.Owner != session.OwnerExternal {
		t.Fatalf("release = %+v, %v", fact, err)
	}
	if !WindowsSchema.snapshotsEqual(before, store.snapshot()) || len(store.writeLog()) != beforeWrites {
		t.Fatal("complete external takeover was overwritten")
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("receipt was not cleared after external takeover")
	}
}

func TestMixedOwnershipRefusesReleaseAndExplicitRepairWorks(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	a := testAdapter(t, store)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	store.set("ProxyOverride", SZ("external-bypass"))
	before := store.snapshot()
	beforeWrites := len(store.writeLog())
	fact, err := a.Release(t.Context())
	if !errors.Is(err, ErrConflict) || fact.Owner != session.OwnerMixed {
		t.Fatalf("mixed release = %+v, %v", fact, err)
	}
	if !WindowsSchema.snapshotsEqual(before, store.snapshot()) || len(store.writeLog()) != beforeWrites {
		t.Fatal("mixed ownership release wrote registry values")
	}
	restored, err := a.Repair(t.Context(), "restoreOriginal")
	if err != nil || restored.Owner != session.OwnerExternal || !WindowsSchema.snapshotsEqual(store.snapshot(), original) {
		t.Fatalf("restoreOriginal = %+v, %v", restored, err)
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("restoreOriginal left receipt")
	}
}

func TestKeepCurrentDropsReceiptAndLeavesExternalValues(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	store.set("ProxyOverride", SZ("managed-by-other-app"))
	before := store.snapshot()
	fact, err := a.Repair(t.Context(), "keepCurrent")
	if err != nil || fact.Owner != session.OwnerExternal || !WindowsSchema.snapshotsEqual(before, store.snapshot()) {
		t.Fatalf("keepCurrent = %+v, %v", fact, err)
	}
	if receiptExists(a.receiptPath) {
		t.Fatal("keepCurrent left receipt")
	}
}

func TestInvalidReceiptIsNeverDeletedOrActedOn(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if err := osWriteFile(a.receiptPath, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	before := store.snapshot()
	beforeWrites := len(store.writeLog())
	_, err := a.Release(t.Context())
	if !errors.Is(err, ErrInvalidReceipt) {
		t.Fatalf("release error = %v", err)
	}
	if !WindowsSchema.snapshotsEqual(before, store.snapshot()) || len(store.writeLog()) != beforeWrites || !receiptExists(a.receiptPath) {
		t.Fatal("invalid receipt was modified or registry was written")
	}
}

func TestObserveReportsTargetMismatch(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	fact, err := a.Observe(t.Context(), &session.Deployment{MixedPort: 7891}, true)
	if err != nil || fact.Reason == nil || fact.Reason.Code != "TargetMismatch" {
		t.Fatalf("observe = %+v, %v", fact, err)
	}
}

func TestUnsupportedPlatformIsExplicit(t *testing.T) {
	a, err := Unavailable(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	if a.Capabilities().SystemProxySupported {
		t.Fatal("unsupported platform advertises capture")
	}
	fact, err := a.Apply(t.Context(), testDeployment(7890))
	if !errors.Is(err, ErrUnsupported) || fact.Observed != session.ResourceUnavailable {
		t.Fatalf("unsupported apply = %+v, %v", fact, err)
	}
}

func TestReceiptLockSerializesConcurrentWriters(t *testing.T) {
	path := t.TempDir() + "/session/sysproxy-receipt.json"
	unlock, err := lock(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if _, err := lock(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("second lock error = %v", err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	unlock2, err := lock(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if err := unlock2(); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotEqualityIncludesRawTypeAndPresence(t *testing.T) {
	left := Snapshot{"ProxyEnable": DWORD(1), "ProxyServer": SZ("x"), "ProxyOverride": {}, "AutoConfigURL": {}}
	right := cloneSnapshot(left)
	if !WindowsSchema.snapshotsEqual(left, right) {
		t.Fatal("equal snapshots differ")
	}
	right["ProxyOverride"] = Value{Present: true, Type: TypeSZ, Data: []byte{}}
	if WindowsSchema.snapshotsEqual(left, right) {
		t.Fatal("value presence was ignored")
	}
	if reflect.DeepEqual(left, right) {
		t.Fatal("test fixture did not differ")
	}
}

func osWriteFile(path string, data []byte, mode uint32) error {
	return os.WriteFile(path, data, os.FileMode(mode))
}

func activeEndpoint(f session.ResourceFact) bool {
	return f.Observed == session.ResourceOn && f.Owner == session.OwnerMimoX && f.Target != "" && f.Reason == nil
}

func receiptExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func receiptOriginal(path string) (Snapshot, error) {
	r, err := loadReceipt(path, WindowsSchema)
	if err != nil || r == nil {
		return nil, err
	}
	return r.Original, nil
}

func TestInterruptedApplyIsAttributedAndReleasedAfterRestart(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	a := testAdapter(t, store)
	// A crash after the first two fields were written leaves a pending receipt.
	pending := &receipt{Version: receiptVersion, Stage: stagePending, Original: cloneSnapshot(original), Desired: desired(7890)}
	if err := saveReceipt(a.receiptPath, WindowsSchema, pending); err != nil {
		t.Fatal(err)
	}
	store.set("ProxyEnable", pending.Desired["ProxyEnable"])
	store.set("ProxyServer", pending.Desired["ProxyServer"])
	fact, err := a.Observe(t.Context(), nil, false)
	if err != nil || fact.Owner != session.OwnerMimoX {
		t.Fatalf("interrupted apply was not attributed: %+v, %v", fact, err)
	}
	released, err := a.Release(t.Context())
	if err != nil || released.Owner != session.OwnerExternal || !WindowsSchema.snapshotsEqual(store.snapshot(), original) || receiptExists(a.receiptPath) {
		t.Fatalf("interrupted apply was not released: %+v, %v, %+v", released, err, store.snapshot())
	}
}

func TestUnresolvedReceiptNeedsExplicitRepair(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	a := testAdapter(t, store)
	stuck := &receipt{Version: receiptVersion, Stage: stageUnresolved, Original: cloneSnapshot(original), Desired: desired(7890), Reason: "restore failed"}
	if err := saveReceipt(a.receiptPath, WindowsSchema, stuck); err != nil {
		t.Fatal(err)
	}
	store.set("ProxyEnable", DWORD(1))
	writes := len(store.writeLog())
	if fact, err := a.Release(t.Context()); !errors.Is(err, ErrOwnershipUnresolved) || fact.Owner != session.OwnerUnknown || len(store.writeLog()) != writes {
		t.Fatalf("unresolved release = %+v, %v", fact, err)
	}
	if fact, err := a.Apply(t.Context(), testDeployment(7890)); !errors.Is(err, ErrOwnershipUnresolved) || len(store.writeLog()) != writes {
		t.Fatalf("unresolved apply = %+v, %v", fact, err)
	}
	if fact, err := a.Repair(t.Context(), "restoreOriginal"); err != nil || !WindowsSchema.snapshotsEqual(store.snapshot(), original) || receiptExists(a.receiptPath) {
		t.Fatalf("restoreOriginal = %+v, %v", fact, err)
	}
}

func TestApplyRefusesMixedOwnershipWithoutWriting(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	store.set("ProxyOverride", SZ("external-bypass"))
	before, writes := store.snapshot(), len(store.writeLog())
	fact, err := a.Apply(t.Context(), testDeployment(7891))
	if !errors.Is(err, ErrConflict) || fact.Owner != session.OwnerMixed || fact.Reason == nil || fact.Reason.Code != "ExternalConflict" {
		t.Fatalf("mixed apply = %+v, %v", fact, err)
	}
	if !WindowsSchema.snapshotsEqual(before, store.snapshot()) || len(store.writeLog()) != writes || !receiptExists(a.receiptPath) {
		t.Fatal("mixed apply wrote registry values or dropped its receipt")
	}
}

func TestInvalidReceiptBlocksApplyAndRepair(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if err := osWriteFile(a.receiptPath, []byte(`{"v":1,"stage":"applied","original":{},"desired":{}}`), 0600); err != nil {
		t.Fatal(err)
	}
	writes := len(store.writeLog())
	if _, err := a.Apply(t.Context(), testDeployment(7890)); !errors.Is(err, ErrInvalidReceipt) {
		t.Fatalf("apply error = %v", err)
	}
	if _, err := a.Repair(t.Context(), "keepCurrent"); !errors.Is(err, ErrInvalidReceipt) {
		t.Fatalf("repair error = %v", err)
	}
	if len(store.writeLog()) != writes || !receiptExists(a.receiptPath) {
		t.Fatal("invalid receipt was acted on")
	}
}

func TestExternalProxyWithoutReceiptIsNotOwned(t *testing.T) {
	store := newMemoryStore()
	store.set("ProxyEnable", DWORD(1))
	store.set("ProxyServer", SZ("127.0.0.1:7890"))
	a := testAdapter(t, store)
	for name, call := range map[string]func() (session.ResourceFact, error){
		"observe": func() (session.ResourceFact, error) { return a.Observe(t.Context(), nil, false) },
		"release": func() (session.ResourceFact, error) { return a.Release(t.Context()) },
	} {
		fact, err := call()
		if err != nil || fact.Owner != session.OwnerExternal || fact.Observed != session.ResourceOn || fact.Target != "127.0.0.1:7890" || fact.Reason != nil {
			t.Fatalf("%s external proxy = %+v, %v", name, fact, err)
		}
	}
	if len(store.writeLog()) != 0 {
		t.Fatal("external proxy was written")
	}
}

func TestWindowsProxySwitchIsWrittenLastAndRestoredFirst(t *testing.T) {
	store := newMemoryStore()
	a := testAdapter(t, store)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	if got, want := store.writeLog(), []string{"ProxyServer", "ProxyOverride", "AutoConfigURL", "ProxyEnable"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("apply write order = %v, want %v", got, want)
	}
	mark := len(store.writeLog())
	if _, err := a.Release(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, want := store.writeLog()[mark:], []string{"ProxyEnable", "AutoConfigURL", "ProxyOverride", "ProxyServer"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("release order = %v, want %v", got, want)
	}

	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	store.set("ProxyOverride", SZ("external-bypass"))
	mark = len(store.writeLog())
	if _, err := a.Repair(t.Context(), "restoreOriginal"); err != nil {
		t.Fatal(err)
	}
	if got := store.writeLog()[mark:]; len(got) == 0 || got[0] != "ProxyEnable" {
		t.Fatalf("restoreOriginal order = %v, want ProxyEnable first", got)
	}
}

// failingReadStore is a store whose every read fails.
type failingReadStore struct{ *memoryStore }

func (failingReadStore) Read(ctx context.Context) (Snapshot, error) {
	return nil, errors.New("injected read failure")
}

// The codes and messages are shared by Windows, Linux and macOS, so none
// may name the Windows registry.
func TestReasonsArePlatformNeutral(t *testing.T) {
	neutral := func(t *testing.T, fact session.ResourceFact, code string) {
		t.Helper()
		if fact.Reason == nil || fact.Reason.Code != code {
			t.Fatalf("reason = %+v, want %s", fact.Reason, code)
		}
		for _, word := range []string{"Registry", "registry", "Internet Settings"} {
			if strings.Contains(fact.Reason.Code+" "+fact.Reason.Message, word) {
				t.Fatalf("reason names %q: %+v", word, fact.Reason)
			}
		}
	}
	unreadable := testAdapter(t, failingReadStore{newMemoryStore()})
	fact, _ := unreadable.Observe(t.Context(), nil, true)
	neutral(t, fact, "SystemProxyReadFailed")
	fact, _ = unreadable.Apply(t.Context(), testDeployment(7890))
	neutral(t, fact, "SystemProxyReadFailed")

	invalid := newMemoryStore()
	invalid.set("ProxyEnable", Value{Data: []byte{1}}) // absent, yet with data
	fact, _ = testAdapter(t, invalid).Apply(t.Context(), testDeployment(7890))
	neutral(t, fact, "SystemProxyValueInvalid")

	mixed := newMemoryStore()
	a := testAdapter(t, mixed)
	if _, err := a.Apply(t.Context(), testDeployment(7890)); err != nil {
		t.Fatal(err)
	}
	mixed.set("ProxyOverride", SZ("external-bypass"))
	fact, _ = a.Apply(t.Context(), testDeployment(7891))
	neutral(t, fact, "ExternalConflict")
}

// crashStore ends the process, as a panic, at its nth read or write.
type crashStore struct {
	*memoryStore
	left int
}

var errCrash = errors.New("crash")

func (s *crashStore) step() {
	if s.left--; s.left < 0 {
		panic(errCrash)
	}
}
func (s *crashStore) Read(ctx context.Context) (Snapshot, error) {
	s.step()
	return s.memoryStore.Read(ctx)
}
func (s *crashStore) Write(ctx context.Context, field string, value Value) error {
	s.step()
	return s.memoryStore.Write(ctx, field, value)
}

// crashAfter runs action over store until its nth store call and reports
// whether it was cut off there.
func crashAfter(t *testing.T, a *Adapter, store *memoryStore, n int, action func(*Adapter) error) (crashed bool) {
	t.Helper()
	cut := *a
	cut.store = &crashStore{store, n}
	defer func() {
		if e := recover(); e != nil {
			if e != errCrash {
				panic(e)
			}
			crashed = true
		}
	}()
	if err := action(&cut); err != nil {
		t.Fatal(err)
	}
	return false
}

func apply(port int) func(t *testing.T, a *Adapter) error {
	return func(t *testing.T, a *Adapter) error {
		_, err := a.Apply(t.Context(), testDeployment(port))
		return err
	}
}

// A process that ends anywhere in a port change leaves settings that hold
// the old port, the new one or both. All of them are MimoX's: the next
// start releases them, or takes them over, and the original comes back.
func TestPortChangeInterruptedAnywhereIsRecovered(t *testing.T) {
	for _, platform := range []struct {
		name     string
		schema   Schema
		original Snapshot
	}{
		{"windows", WindowsSchema, newMemoryStore().values},
		{"kde", KDESchema, Snapshot{"NoProxyFor": Text("custom"), "Proxy Config Script": Text("https://pac.example/p.pac"),
			"httpProxy": {}, "httpsProxy": {}, "socksProxy": {}, "ProxyType": Text("2")}},
	} {
		release := func(a *Adapter) error { _, err := a.Release(t.Context()); return err }
		next := map[string]func(*Adapter) error{
			"release": release,
			"move on": func(a *Adapter) error { return errors.Join(apply(7892)(t, a), release(a)) },
			"interrupted release": func(a *Adapter) error {
				for n := 0; crashAfter(t, a, a.store.(*memoryStore), n, release); n++ {
				}
				return nil
			},
		}
		for name, recovery := range next {
			for n, crashed := 0, true; crashed; n++ {
				store := &memoryStore{values: cloneSnapshot(platform.original)}
				a, err := NewWithStore(t.TempDir(), store, platform.schema)
				if err != nil {
					t.Fatal(err)
				}
				if err := apply(7890)(t, a); err != nil {
					t.Fatal(err)
				}
				crashed = crashAfter(t, a, store, n, func(a *Adapter) error { return apply(7891)(t, a) })
				if err := recovery(a); err != nil {
					t.Errorf("%s, crash at call %d, %s: %v", platform.name, n, name, err)
				}
				if !platform.schema.snapshotsEqual(store.snapshot(), platform.original) || receiptExists(a.receiptPath) {
					t.Errorf("%s, crash at call %d, %s: left %v", platform.name, n, name, store.snapshot())
				}
			}
		}
	}
}

// What another program set during the interruption is never written over.
func TestInterruptedPortChangeLeavesExternalValues(t *testing.T) {
	for n, crashed := 0, true; crashed; n++ {
		store := newMemoryStore()
		a := testAdapter(t, store)
		if err := apply(7890)(t, a); err != nil {
			t.Fatal(err)
		}
		crashed = crashAfter(t, a, store, n, func(a *Adapter) error { return apply(7891)(t, a) })
		store.set("ProxyServer", SZ("other.example:8080"))
		before := store.snapshot()
		if fact, err := a.Release(t.Context()); !errors.Is(err, ErrConflict) || fact.Owner != session.OwnerMixed {
			t.Errorf("crash at call %d: release = %+v, %v", n, fact, err)
		}
		if !WindowsSchema.snapshotsEqual(store.snapshot(), before) {
			t.Errorf("crash at call %d: external settings were changed", n)
		}
	}
}

// failOnce fails the first write of field.
type failOnce struct {
	*memoryStore
	field string
}

func (s *failOnce) Write(ctx context.Context, field string, value Value) error {
	if s.field == field {
		s.field = ""
		return errors.New("injected write failure")
	}
	return s.memoryStore.Write(ctx, field, value)
}

// A port change that fails without a crash does not leave the fields it
// had not reached with the old port's values.
func TestFailedPortChangeRestoresTheOriginal(t *testing.T) {
	store := newMemoryStore()
	original := store.snapshot()
	a := testAdapter(t, store)
	if err := apply(7890)(t, a); err != nil {
		t.Fatal(err)
	}
	a.store = &failOnce{store, "ProxyServer"}
	if err := apply(7891)(t, a); err == nil {
		t.Fatal("expected the injected failure")
	}
	if !WindowsSchema.snapshotsEqual(store.snapshot(), original) || receiptExists(a.receiptPath) {
		t.Errorf("left %v", store.snapshot())
	}
}
