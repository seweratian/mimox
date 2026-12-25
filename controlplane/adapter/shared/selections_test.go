package shared

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// replayController holds groups; a Fallback in unhealthy drops its pin.
// fault, when set, replaces a select: it changes the groups as the engine
// would and returns what the request returned.
type replayController struct {
	groups    map[string]session.ObservedGroup
	unhealthy map[string]bool
	providers map[string]ProviderStatus
	readErr   error
	fault     func(c *replayController, group, member string) error
	selects   []string
	updates   []string
}

func (c *replayController) Providers(_ context.Context, kind string) (map[string]ProviderStatus, error) {
	if kind == "rule" {
		return map[string]ProviderStatus{"rules-a": {VehicleType: "http"}}, nil
	}
	return c.providers, nil
}

func (c *replayController) UpdateProvider(_ context.Context, kind, name string) error {
	c.updates = append(c.updates, kind+":"+name)
	if name == "sub-a" {
		c.providers[name] = ProviderStatus{VehicleType: "http", Members: []string{"Remote"}}
		g := c.groups["Sub"]
		g.All = append(g.All, "Remote")
		c.groups["Sub"] = g
	}
	return nil
}

func (c *replayController) Groups(context.Context) (map[string]session.ObservedGroup, error) {
	return c.groups, c.readErr
}

func (c *replayController) Select(_ context.Context, group, member string) error {
	c.selects = append(c.selects, group)
	if c.fault != nil {
		return c.fault(c, group, member)
	}
	g := c.groups[group]
	if g.Type == "Selector" {
		g.Now = member
	} else if !c.unhealthy[group] {
		g.Fixed = member
	}
	c.groups[group] = g
	if g.Type != "Selector" && g.Fixed != member {
		return ErrSelectionNotApplied // as Controller.Select reads it back
	}
	return nil
}

func TestReplayRules(t *testing.T) {
	all := []string{"HK", "JP"}
	c := &replayController{groups: map[string]session.ObservedGroup{
		"Main":    {Type: "Selector", Now: "HK", All: all},
		"Auto":    {Type: "URLTest", Now: "HK", All: all},
		"Soft":    {Type: "URLTest", Now: "HK", All: all},
		"Backup":  {Type: "Fallback", Now: "HK", All: all},
		"Balance": {Type: "LoadBalance", All: all},
		"Sub":     {Type: "Selector", Now: "HK", All: all},
		"Loaded":  {Type: "Selector", Now: "HK", All: all},
		// T08 ⑤: the provider dropped the pinned node; mihomo still
		// reports the old pin, but the member list decides.
		"Residual": {Type: "Fallback", Now: "HK", Fixed: "JP", All: []string{"HK"}},
	}, unhealthy: map[string]bool{"Backup": true}, providers: map[string]ProviderStatus{"sub-b": {VehicleType: "http", Members: []string{"HK"}}}}
	d := session.Deployment{
		Selections: map[string]session.SelectionIntent{
			"Main": {Member: "JP"}, "Auto": {Member: "JP", Fixed: true}, "Soft": {Member: "JP"},
			"Backup": {Member: "JP", Fixed: true}, "Balance": {Member: "JP"}, "Gone": {Member: "JP"},
			"Sub": {Member: "Remote"}, "Loaded": {Member: "Gone"}, "Residual": {Member: "JP", Fixed: true},
		},
		Identity: session.DeploymentIdentity{GroupProviders: map[string][]string{"Sub": {"sub-a"}, "Loaded": {"sub-b"}},
			Providers: map[string]session.ProviderMeta{
				"proxy:sub-a":  {Kind: "proxy", Name: "sub-a", VehicleType: "http"},
				"proxy:sub-b":  {Kind: "proxy", Name: "sub-b", VehicleType: "http", Interval: 3600},
				"rule:rules-a": {Kind: "rule", Name: "rules-a", VehicleType: "http"},
			}},
	}
	res, err := Replay(t.Context(), c, d)
	if err != nil {
		t.Fatal(err)
	}
	wantApplied := map[string]session.SelectionIntent{"Main": {Member: "JP"}, "Auto": {Member: "JP", Fixed: true}, "Backup": {Member: "JP"}}
	if !reflect.DeepEqual(res.AppliedSelections, wantApplied) {
		t.Fatalf("applied = %+v", res.AppliedSelections)
	}
	wantWarnings := []session.SelectionWarning{
		{Group: "Backup", Member: "JP", Fixed: true, Code: "SelectionStale", Reason: "fixed_unhealthy"},
		{Group: "Balance", Member: "JP", Code: "SelectionStale", Reason: "not_selectable"},
		{Group: "Gone", Member: "JP", Code: "SelectionStale", Reason: "group_missing"},
		{Group: "Loaded", Member: "Gone", Code: "SelectionStale", Reason: "member_missing"},
		{Group: "Residual", Member: "JP", Fixed: true, Code: "SelectionStale", Reason: "member_missing"},
		{Group: "Sub", Member: "Remote", Code: "ProviderFailed", Reason: "provider_initial_failed", PendingProviders: []string{"proxy:sub-a"}},
	}
	if !reflect.DeepEqual(res.Warnings, wantWarnings) {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	if !reflect.DeepEqual(c.selects, []string{"Auto", "Backup", "Main"}) {
		t.Fatalf("selects = %v: a LoadBalance or an unpinned group was set", c.selects)
	}

	// Reconcile updates only HTTP providers the engine never refreshes,
	// then replays only the choice that waited and keeps the rest.
	d.SelectionWarnings = res.Warnings
	res, err = ReconcileProviders(t.Context(), c, &Flights{}, d)
	if err != nil || !reflect.DeepEqual(res.AppliedSelections, map[string]session.SelectionIntent{"Sub": {Member: "Remote"}}) || len(res.Warnings) != 5 {
		t.Fatalf("reconcile = %+v, %v", res, err)
	}
	if !reflect.DeepEqual(c.updates, []string{"proxy:sub-a", "rule:rules-a"}) {
		t.Fatalf("updates = %v", c.updates)
	}

	// A failed read is an error, never a missing member.
	c.readErr = errors.New("connection refused")
	if _, err := Replay(t.Context(), c, d); err == nil {
		t.Fatal("a failed read was reported as stale selections")
	}
}

// A select whose request failed is decided by what the engine runs, read
// once: a pin the engine shows is applied, a group or member that went
// away is stale, a pin mihomo accepted and dropped is fixed_unhealthy, and
// anything else, or a failed read, stays an error.
func TestReplayClassifiesAFailedSelectByTheEngineState(t *testing.T) {
	timeout := fmt.Errorf("set mihomo selection: %w", context.DeadlineExceeded)
	backup := func() map[string]session.ObservedGroup {
		return map[string]session.ObservedGroup{"Backup": {Type: "Fallback", Now: "HK", All: []string{"HK", "JP"}}}
	}
	pin := func(member string) func(*replayController, string, string) {
		return func(c *replayController, group, _ string) {
			g := c.groups[group]
			g.Fixed = member
			c.groups[group] = g
		}
	}
	for _, tc := range []struct {
		name    string
		engine  func(c *replayController, group, member string) // what the engine did
		err     error                                           // what the request returned
		readErr error
		applied map[string]session.SelectionIntent
		warning string
		fails   bool
		fixed   string // the engine's pin afterwards
	}{
		{name: "A timed out but applied", engine: pin("JP"), err: timeout,
			applied: map[string]session.SelectionIntent{"Backup": {Member: "JP", Fixed: true}}, fixed: "JP"},
		{name: "B accepted and dropped by the health check", engine: pin(""), err: ErrSelectionNotApplied,
			applied: map[string]session.SelectionIntent{"Backup": {Member: "JP"}}, warning: "fixed_unhealthy"},
		{name: "B' timed out with no pin is not a health check", engine: pin(""), err: timeout, fails: true},
		{name: "C group gone", engine: func(c *replayController, group, _ string) { delete(c.groups, group) }, err: StatusError(404),
			applied: map[string]session.SelectionIntent{}, warning: "group_missing"},
		{name: "D member gone", engine: func(c *replayController, group, _ string) {
			g := c.groups[group]
			g.All = []string{"HK"}
			c.groups[group] = g
		}, err: StatusError(400), applied: map[string]session.SelectionIntent{}, warning: "member_missing"},
		{name: "D' member gone, the old pin still shown", engine: func(c *replayController, group, _ string) {
			g := c.groups[group]
			g.All, g.Fixed = []string{"HK"}, "JP"
			c.groups[group] = g
		}, err: StatusError(400), applied: map[string]session.SelectionIntent{}, warning: "member_missing", fixed: "JP"},
		{name: "E pinned to another member", engine: pin("HK"), err: ErrSelectionNotApplied, fails: true, fixed: "HK"},
		{name: "F read fails", engine: pin("JP"), err: timeout, readErr: errors.New("connection refused"), fails: true, fixed: "JP"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := &replayController{groups: backup()}
			d := session.Deployment{Selections: map[string]session.SelectionIntent{"Backup": {Member: "JP", Fixed: true}}}
			c.fault = func(c *replayController, group, member string) error {
				tc.engine(c, group, member)
				c.readErr = tc.readErr // the read after the failed request
				return tc.err
			}
			res, err := Replay(t.Context(), c, d)
			if tc.fails {
				if err == nil || !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want one wrapping %v", err, tc.err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if !tc.fails && !reflect.DeepEqual(res.AppliedSelections, tc.applied) {
				t.Fatalf("applied = %+v, want %+v", res.AppliedSelections, tc.applied)
			}
			var want []session.SelectionWarning
			if tc.warning != "" {
				want = []session.SelectionWarning{{Group: "Backup", Member: "JP", Fixed: true, Code: "SelectionStale", Reason: tc.warning}}
			}
			if !reflect.DeepEqual(res.Warnings, want) {
				t.Fatalf("warnings = %+v, want %+v", res.Warnings, want)
			}
			if g, ok := c.groups["Backup"]; ok && g.Fixed != tc.fixed {
				t.Fatalf("engine pin = %q, want %q", g.Fixed, tc.fixed)
			}
		})
	}
}

// blockingProvider answers an update only when told to.
type blockingProvider struct {
	replayController
	answer chan error
	calls  chan string
}

func (c *blockingProvider) UpdateProvider(_ context.Context, kind, name string) error {
	c.calls <- name
	return <-c.answer
}

func TestFlightsReleaseOnlyOnAControllerAnswer(t *testing.T) {
	c := &blockingProvider{answer: make(chan error), calls: make(chan string, 4)}
	var f Flights
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	if err := f.Update(gone, c, "dep", "proxy", "a"); !errors.Is(err, session.ErrUpdateInFlight) {
		t.Fatalf("a caller giving up = %v", err)
	}
	<-c.calls
	if err := f.Update(gone, c, "dep", "proxy", "a"); !errors.Is(err, session.ErrUpdateInFlight) || len(c.calls) != 0 {
		t.Fatalf("a second update did not join the flight: %v", err)
	}
	c.answer <- errors.New("EOF") // the socket closed: no answer
	for f.Update(gone, c, "dep", "proxy", "a") == session.ErrUpdateInFlight {
	}
	if err := f.Update(t.Context(), c, "dep", "proxy", "a"); err == nil || len(c.calls) != 0 {
		t.Fatalf("a dropped connection released the flight: %v", err)
	}
	// Another deployment is never blocked by it, and an HTTP answer releases.
	go func() { c.answer <- StatusError(503) }()
	if err := f.Update(t.Context(), c, "dep-2", "proxy", "a"); !errors.As(err, new(StatusError)) {
		t.Fatalf("update = %v", err)
	}
	<-c.calls
	go func() { c.answer <- nil }()
	if err := f.Update(t.Context(), c, "dep-2", "proxy", "a"); err != nil {
		t.Fatalf("an answered flight was not released: %v", err)
	}
}

func TestReadyBudget(t *testing.T) {
	id := session.DeploymentIdentity{Providers: map[string]session.ProviderMeta{}}
	if got, err := ReadyBudget(id); err != nil || got != 17*time.Second {
		t.Fatalf("empty budget = %v, %v", got, err)
	}
	for i := range 6 {
		id.Providers[session.ProviderKey("proxy", string(rune('a'+i)))] = session.ProviderMeta{Kind: "proxy", VehicleType: "http"}
		id.Providers[session.ProviderKey("rule", string(rune('a'+i)))] = session.ProviderMeta{Kind: "rule", VehicleType: "file"}
	}
	want := 12*time.Second + 20*time.Second + 5*time.Second + 2*time.Second
	if runtime.GOARCH == "arm" {
		want += 20 * time.Second
	}
	if got, err := ReadyBudget(id); err != nil || got != want {
		t.Fatalf("budget = %v, %v; want %v", got, err, want)
	}
	for i := range 1000 {
		id.Providers[session.ProviderKey("rule", "x"+strconv.Itoa(i))] = session.ProviderMeta{Kind: "rule", VehicleType: "inline"}
	}
	if _, err := ReadyBudget(id); err == nil {
		t.Fatal("a budget over 180s was accepted")
	}
}

// T10b/T10c/T10d: a runtime proxy is replayed by name only once every
// provider of its group has loaded and exactly one of them holds the name,
// the recorded one if any; it is never moved to another provider silently.
func TestRuntimeSourceDecidesByTheProvidersThatHoldTheName(t *testing.T) {
	loaded := map[string]ProviderStatus{"a": {Members: []string{"JP01"}}, "b": {Members: []string{"JP01", "HK01"}}, "c": {Members: []string{"US01"}}}
	for _, tc := range []struct {
		name      string
		providers []string
		intent    session.SelectionIntent
		code      string
		reason    string
	}{
		{"one source", []string{"a", "c"}, session.SelectionIntent{Member: "JP01", Provider: "a"}, "", ""},
		{"one source, none recorded", []string{"a", "c"}, session.SelectionIntent{Member: "JP01"}, "", ""},
		{"two sources", []string{"a", "b"}, session.SelectionIntent{Member: "JP01"}, "SelectionStale", "ambiguous"},
		{"the recorded one and another", []string{"a", "b"}, session.SelectionIntent{Member: "JP01", Provider: "a"}, "SelectionStale", "ambiguous"},
		{"recorded provider no longer holds it", []string{"b", "c"}, session.SelectionIntent{Member: "JP01", Provider: "a"}, "SelectionStale", "member_missing"},
		{"a provider still loading", []string{"a", "d"}, session.SelectionIntent{Member: "JP01"}, "ProviderFailed", "provider_initial_failed"},
	} {
		code, reason, _ := runtimeSource(loaded, tc.providers, tc.intent)
		if code != tc.code || reason != tc.reason {
			t.Errorf("%s = %q %q, want %q %q", tc.name, code, reason, tc.code, tc.reason)
		}
	}
	if _, _, waiting := runtimeSource(loaded, []string{"a", "d"}, session.SelectionIntent{Member: "JP01"}); !reflect.DeepEqual(waiting, []string{session.ProviderKey("proxy", "d")}) {
		t.Errorf("waiting = %v", waiting)
	}
}

// A runtime choice keeps its provider through a replay and through
// the wait for a provider, so a late provider that also holds the name
// makes it ambiguous and a provider that lost it makes it missing; it is
// never set by name alone.
func TestRuntimeChoiceKeepsItsProviderThroughTheProviderWait(t *testing.T) {
	intent := session.SelectionIntent{Member: "Remote", Runtime: true, Provider: "sub-a"}
	setup := func() (*replayController, session.Deployment) {
		c := &replayController{groups: map[string]session.ObservedGroup{
			"Sub": {Type: "Selector", Now: "HK", All: []string{"HK", "Remote"}},
		}, providers: map[string]ProviderStatus{
			"sub-a": {VehicleType: "http", Members: []string{"Remote"}},
			"sub-b": {VehicleType: "http"},
		}}
		return c, session.Deployment{
			Selections: map[string]session.SelectionIntent{"Sub": intent},
			Identity: session.DeploymentIdentity{GroupProviders: map[string][]string{"Sub": {"sub-a", "sub-b"}},
				Providers: map[string]session.ProviderMeta{
					"proxy:sub-a": {Kind: "proxy", Name: "sub-a", VehicleType: "http"},
					"proxy:sub-b": {Kind: "proxy", Name: "sub-b", VehicleType: "http"},
				}},
		}
	}
	for name, tc := range map[string]struct {
		loaded map[string][]string
		reason string
	}{
		"a late provider holds the name too": {map[string][]string{"sub-a": {"Remote"}, "sub-b": {"Remote"}}, "ambiguous"},
		"only the other provider holds it":   {map[string][]string{"sub-a": {"HK"}, "sub-b": {"Remote"}}, "member_missing"},
	} {
		t.Run(name, func(t *testing.T) {
			c, d := setup()
			res, err := Replay(t.Context(), c, d)
			want := []session.SelectionWarning{{Group: "Sub", Member: "Remote", Runtime: true, Provider: "sub-a",
				Code: "ProviderFailed", Reason: "provider_initial_failed", PendingProviders: []string{"proxy:sub-b"}}}
			if err != nil || len(res.AppliedSelections) != 0 || !reflect.DeepEqual(res.Warnings, want) {
				t.Fatalf("replay = %+v, %v", res, err)
			}
			for provider, members := range tc.loaded {
				c.providers[provider] = ProviderStatus{VehicleType: "http", Members: members}
			}
			d.SelectionWarnings = res.Warnings
			res, err = ReconcileProviders(t.Context(), c, &Flights{}, d)
			if err != nil || len(res.AppliedSelections) != 0 || len(c.selects) != 0 {
				t.Fatalf("reconcile set the choice by name: %+v, %v, selects %v", res, err, c.selects)
			}
			if len(res.Warnings) != 1 || res.Warnings[0].Code != "SelectionStale" || res.Warnings[0].Reason != tc.reason {
				t.Fatalf("warnings = %+v, want SelectionStale %s", res.Warnings, tc.reason)
			}
		})
	}
	// Once its one provider holds it, it is set and keeps its identity in
	// what the deployment replays next.
	c, d := setup()
	c.providers["sub-b"] = ProviderStatus{VehicleType: "http", Members: []string{"HK"}}
	res, err := Replay(t.Context(), c, d)
	if err != nil || !reflect.DeepEqual(res.AppliedSelections, map[string]session.SelectionIntent{"Sub": intent}) {
		t.Fatalf("replay = %+v, %v", res, err)
	}
}

// A group is set after the chosen groups it holds, so a Fallback
// pinned on an inner group pins it once that group runs its choice.
func TestReplaySetsInnerGroupsFirst(t *testing.T) {
	c := &replayController{groups: map[string]session.ObservedGroup{
		"Main":   {Type: "Selector", Now: "DIRECT", All: []string{"Backup", "DIRECT"}},
		"Backup": {Type: "Fallback", Now: "HK", All: []string{"Fast", "HK"}},
		"Fast":   {Type: "URLTest", Now: "HK", All: []string{"HK", "JP"}},
		"Alone":  {Type: "Selector", Now: "HK", All: []string{"HK", "JP"}},
	}}
	d := session.Deployment{Selections: map[string]session.SelectionIntent{
		"Main": {Member: "Backup"}, "Backup": {Member: "Fast", Fixed: true}, "Fast": {Member: "JP", Fixed: true}, "Alone": {Member: "JP"},
	}}
	if _, err := Replay(t.Context(), c, d); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Alone", "Fast", "Backup", "Main"}; !reflect.DeepEqual(c.selects, want) {
		t.Fatalf("selects = %v, want %v", c.selects, want)
	}
}

// Two choices wait for two providers; both load, then the engine refuses the
// second. The error still comes with the first, its provider included: the
// engine runs it.
func TestAReconcileThatFailsHalfwayReportsWhatItApplied(t *testing.T) {
	loaded := func(member string) ProviderStatus {
		return ProviderStatus{VehicleType: "http", Members: []string{member}}
	}
	refused := errors.New("connection reset")
	c := &replayController{
		groups: map[string]session.ObservedGroup{
			"Asia": {Type: "Selector", Now: "DIRECT", All: []string{"DIRECT", "JP"}},
			"West": {Type: "Selector", Now: "DIRECT", All: []string{"DIRECT", "US"}},
		},
		providers: map[string]ProviderStatus{"a": loaded("JP"), "b": loaded("US")},
		fault: func(c *replayController, group, member string) error {
			if group == "West" {
				return refused
			}
			g := c.groups[group]
			g.Now = member
			c.groups[group] = g
			return nil
		},
	}
	waiting := func(group, member, provider string) session.SelectionWarning {
		return session.SelectionWarning{Group: group, Member: member, Runtime: true, Provider: provider, Code: "ProviderFailed",
			Reason: "provider_initial_failed", PendingProviders: []string{session.ProviderKey("proxy", provider)}}
	}
	d := session.Deployment{
		Identity:          session.DeploymentIdentity{GroupProviders: map[string][]string{"Asia": {"a"}, "West": {"b"}}},
		SelectionWarnings: []session.SelectionWarning{waiting("Asia", "JP", "a"), waiting("West", "US", "b")},
	}
	res, err := ReconcileProviders(t.Context(), c, &Flights{}, d)
	want := map[string]session.SelectionIntent{"Asia": {Member: "JP", Runtime: true, Provider: "a"}}
	if !errors.Is(err, refused) || !reflect.DeepEqual(res.AppliedSelections, want) {
		t.Fatalf("applied = %+v, err = %v", res.AppliedSelections, err)
	}
}
