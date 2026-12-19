package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"

	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

type policyView struct {
	PlanID  string               `json:"planId"`
	Primary string               `json:"primary,omitempty"`
	Groups  []session.ProxyGroup `json:"policyGroups"`
	Nodes   []struct {
		Name    string   `json:"name"`
		ID      wire.ID  `json:"id,omitempty"`
		Country string   `json:"country,omitempty"`
		City    string   `json:"city,omitempty"`
		Lat     *float64 `json:"lat,omitempty"`
		Lon     *float64 `json:"lon,omitempty"`
	} `json:"nodes"`
}

func (c cli) policy(ctx context.Context, id wire.ID) (policyView, error) {
	var view policyView
	data, err := c.request(ctx, http.MethodPost, "/v1/compile/preview", map[string]any{"profileId": id}, maxResponse)
	if err != nil {
		return view, err
	}
	err = json.Unmarshal(data, &view)
	return view, err
}

func (v policyView) reference(group, member string) map[string]any {
	selectable := slices.ContainsFunc(v.Groups, func(g session.ProxyGroup) bool {
		return g.Name == group && g.Type == "Selector" && slices.Contains(g.Options, member)
	})
	if !selectable {
		return nil
	}
	for _, n := range v.Nodes {
		if n.Name == member && n.ID > 0 {
			return map[string]any{"node": n.ID}
		}
	}
	for _, g := range v.Groups {
		if g.Name == member {
			return map[string]any{"group": member}
		}
	}
	switch member {
	case "DIRECT", "REJECT", "REJECT-DROP", "COMPATIBLE", "PASS", "PASS-RULE":
		return map[string]any{"builtin": member}
	}
	return nil
}

// Resolve the profile and fence the live command with the same snapshot.
// Provider-only members can be switched live but have no stable catalog ID.
func (c cli) choose(ctx context.Context, id wire.ID, group, member string) error {
	data, err := c.request(ctx, http.MethodGet, "/v1/session/inspect", nil, maxResponse)
	if err != nil {
		return err
	}
	var snap session.Snapshot
	if err = json.Unmarshal(data, &snap); err != nil {
		return err
	}
	if snap.Active != nil {
		if id != 0 && id != snap.Active.ProfileID {
			return errors.New("switch to this profile first")
		}
		id = snap.Active.ProfileID
	}
	if id <= 0 {
		return errors.New("select a profile first")
	}
	view, err := c.policy(ctx, id)
	if err != nil {
		return err
	}
	ref := view.reference(group, member)
	if snap.Active != nil {
		if err = c.submitSnapshot(ctx, "select", session.Payload{Group: group, Member: member}, snap); err != nil {
			return err
		}
		if ref == nil {
			return nil
		}
	} else if snap.Status != session.Idle || ref == nil {
		return errors.New("profile member unavailable")
	}
	data, err = c.request(ctx, http.MethodPost, "/v1/selections/set", map[string]any{"profileId": id, "group": group, "member": ref}, maxResponse)
	if err != nil {
		return err
	}
	if snap.Active != nil {
		return nil
	}
	return c.print(data)
}
