package shared

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/seweratian/mimox/controlplane/session"
)

// SelectionController is the part of a controller that replays choices.
type SelectionController interface {
	Groups(context.Context) (map[string]session.ObservedGroup, error)
	Select(ctx context.Context, group, member string) error
}

// Groups reads every proxy group as the engine reports it. Only groups
// carry a member list; single proxies do not.
func (c Controller) Groups(ctx context.Context) (map[string]session.ObservedGroup, error) {
	proxies, err := c.proxies(ctx)
	if err != nil {
		return nil, fmt.Errorf("read back mihomo proxies: %w", err)
	}
	groups := make(map[string]session.ObservedGroup)
	for name, p := range proxies {
		if p.All != nil {
			groups[name] = session.ObservedGroup{Type: p.Type, Now: p.Now, Fixed: p.Fixed, All: p.All}
		}
	}
	return groups, nil
}

// Replay applies the selections of d on its running engine and reports the
// choices it could not apply. A Selector is set; a URLTest or Fallback is
// pinned only for a fixed choice; a LoadBalance is never set. A member is
// missing only when the engine says so: a failed read or write is an error.
func Replay(ctx context.Context, c SelectionController, d session.Deployment) (session.ActivateResult, error) {
	res := session.ActivateResult{AppliedSelections: map[string]session.SelectionIntent{}}
	if len(d.Selections) == 0 {
		return res, nil
	}
	groups, err := c.Groups(ctx)
	if err != nil {
		return res, err
	}
	for _, name := range slices.Sorted(maps.Keys(d.Selections)) {
		intent, g := d.Selections[name], groups[name]
		warn := func(code, reason string, providers []string) {
			res.Warnings = append(res.Warnings, session.SelectionWarning{Group: name, Member: intent.Member, Fixed: intent.Fixed,
				Code: code, Reason: reason, PendingProviders: providers})
		}
		switch {
		case g.Type == "":
			warn("SelectionStale", "group_missing", nil)
			continue
		case g.Type != "Selector" && g.Type != "URLTest" && g.Type != "Fallback":
			warn("SelectionStale", "not_selectable", nil)
			continue
		case g.Type != "Selector" && !intent.Fixed:
			continue // automatic selection is the engine's own
		case !slices.Contains(g.All, intent.Member):
			if names := d.Identity.GroupProviders[name]; len(names) > 0 {
				keys := make([]string, len(names))
				for i, provider := range names {
					keys[i] = session.ProviderKey("proxy", provider)
				}
				warn("ProviderFailed", "provider_initial_failed", keys)
			} else {
				warn("SelectionStale", "member_missing", nil)
			}
			continue
		}
		applied := session.SelectionIntent{Member: intent.Member, Fixed: g.Type != "Selector"}
		if err := c.Select(ctx, name, intent.Member); err != nil {
			// A Fallback drops a pin on a member that fails its health check.
			after, readErr := c.Groups(ctx)
			if readErr != nil || g.Type != "Fallback" || after[name].Fixed != "" {
				return res, fmt.Errorf("restore selection of %q: %w", name, err)
			}
			applied.Fixed = false
			warn("SelectionStale", "fixed_unhealthy", nil)
		}
		res.AppliedSelections[name] = applied
	}
	return res, nil
}

// ReconcileProviders replays the choices that waited for a provider and
// keeps every other warning of d. A choice the user changed since has no
// warning left, so a late provider never overrides it.
func ReconcileProviders(ctx context.Context, c SelectionController, d session.Deployment) (session.ActivateResult, error) {
	retry := session.Deployment{Identity: d.Identity, Selections: map[string]session.SelectionIntent{}}
	var kept []session.SelectionWarning
	for _, w := range d.SelectionWarnings {
		if w.Code == "ProviderFailed" {
			retry.Selections[w.Group] = session.SelectionIntent{Member: w.Member, Fixed: w.Fixed}
		} else {
			kept = append(kept, w)
		}
	}
	res, err := Replay(ctx, c, retry)
	res.Warnings = append(kept, res.Warnings...)
	return res, err
}
