package shared

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

// replayController holds groups; a Fallback in unhealthy drops its pin.
type replayController struct {
	groups    map[string]session.ObservedGroup
	unhealthy map[string]bool
	readErr   error
	selects   []string
}

func (c *replayController) Groups(context.Context) (map[string]session.ObservedGroup, error) {
	return c.groups, c.readErr
}

func (c *replayController) Select(_ context.Context, group, member string) error {
	c.selects = append(c.selects, group)
	g := c.groups[group]
	if g.Type == "Selector" {
		g.Now = member
	} else if !c.unhealthy[group] {
		g.Fixed = member
	}
	c.groups[group] = g
	if g.Type != "Selector" && g.Fixed != member {
		return errors.New("mihomo selection did not match the requested member")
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
	}, unhealthy: map[string]bool{"Backup": true}}
	d := session.Deployment{
		Selections: map[string]session.SelectionIntent{
			"Main": {Member: "JP"}, "Auto": {Member: "JP", Fixed: true}, "Soft": {Member: "JP"},
			"Backup": {Member: "JP", Fixed: true}, "Balance": {Member: "JP"}, "Gone": {Member: "JP"},
			"Sub": {Member: "Remote"},
		},
		Identity: session.DeploymentIdentity{GroupProviders: map[string][]string{"Sub": {"sub-a"}}},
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
		{Group: "Sub", Member: "Remote", Code: "ProviderFailed", Reason: "provider_initial_failed", PendingProviders: []string{"proxy:sub-a"}},
	}
	if !reflect.DeepEqual(res.Warnings, wantWarnings) {
		t.Fatalf("warnings = %+v", res.Warnings)
	}
	if !reflect.DeepEqual(c.selects, []string{"Auto", "Backup", "Main"}) {
		t.Fatalf("selects = %v: a LoadBalance or an unpinned group was set", c.selects)
	}

	// A late provider replays only its waiting choice and keeps the rest.
	d.SelectionWarnings = res.Warnings
	g := c.groups["Sub"]
	g.All = append(g.All, "Remote")
	c.groups["Sub"] = g
	res, err = ReconcileProviders(t.Context(), c, d)
	if err != nil || !reflect.DeepEqual(res.AppliedSelections, map[string]session.SelectionIntent{"Sub": {Member: "Remote"}}) || len(res.Warnings) != 3 {
		t.Fatalf("reconcile = %+v, %v", res, err)
	}

	// A failed read is an error, never a missing member.
	c.readErr = errors.New("connection refused")
	if _, err := Replay(t.Context(), c, d); err == nil {
		t.Fatal("a failed read was reported as stale selections")
	}
}
