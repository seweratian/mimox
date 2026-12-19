package api

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/seweratian/mimox/controlplane/compiler"
)

// xrayProbe answers for a node only when the plan runs it on Xray.
type xrayProbe struct {
	probeStub
	reach  bool
	during func()
	calls  int
}

func (p *xrayProbe) OfflineDelay(_ context.Context, r compiler.Result, name, _ string, _ int) (int, error) {
	p.calls++
	if p.during != nil {
		p.during()
	}
	if !p.reach || len(r.XrayRunIDs) != 1 || r.NodeIDByName[name] != r.XrayRunIDs[0] {
		return 0, errors.New("no answer")
	}
	return 42, nil
}

func TestTryXrayMovesOnlyAnAutomaticNodeThatXrayReaches(t *testing.T) {
	s, _ := testAPI(t)
	probe := &xrayProbe{}
	s.runtime = probe
	create := func(name string) createdNode {
		t.Helper()
		return ownNode(t, s, name, true)
	}
	var answer struct {
		Switched bool `json:"switched"`
		DelayMS  int  `json:"delayMs"`
	}
	try := func(n createdNode, calls int, switched bool) {
		t.Helper()
		probe.calls = 0
		call(t, s, http.MethodPost, "/v1/nodes/try-xray", map[string]any{"profileId": n.LibraryID, "nodeId": n.NodeID}, http.StatusOK, &answer)
		if probe.calls != calls || answer.Switched != switched || answer.Switched != (answer.DelayMS == 42) {
			t.Fatalf("%d tests, %+v; want %d, %v", probe.calls, answer, calls, switched)
		}
	}
	set := func(n createdNode, fields map[string]any) {
		t.Helper()
		fields["nodeId"] = n.NodeID
		call(t, s, http.MethodPost, "/v1/nodes/update", fields, http.StatusOK, nil)
	}

	first := create("First")
	// Xray does not reach it either: nothing changes, and it is left alone
	// until it is edited.
	try(first, 1, false)
	try(first, 0, false)
	set(first, map[string]any{"userPatch": map[string]any{"port": 8443}})
	probe.reach = true
	try(first, 1, true)
	if got := nodeOf(t, s, first.NodeID).Engine; got != "auto:xray" {
		t.Fatalf("engine = %s", got)
	}
	try(first, 0, false) // on Xray already

	// The user's own choice stays.
	pinned := create("Pinned")
	set(pinned, map[string]any{"engine": "mihomo"})
	try(pinned, 0, false)

	// Nor does a node edited while it is tested move.
	edited := create("Edited")
	probe.during = func() { set(edited, map[string]any{"engine": "mihomo"}) }
	try(edited, 1, false)
	if got := nodeOf(t, s, edited.NodeID).Engine; got != "mihomo" {
		t.Fatalf("engine = %s", got)
	}

	// Only mihomo dials through a front, so no test says anything about a
	// front: a node behind one is not tried, nor moved when it gets one.
	fronted := create("Fronted")
	set(fronted, map[string]any{"userPatch": map[string]any{"dialer-proxy": "Pinned"}})
	try(fronted, 0, false)
	late := create("Late")
	probe.during = func() { set(late, map[string]any{"userPatch": map[string]any{"dialer-proxy": "Pinned"}}) }
	try(late, 1, false)
	if got := nodeOf(t, s, late.NodeID).Engine; got != "auto" {
		t.Fatalf("engine = %s", got)
	}
}
