package shared

import (
	"context"
	"errors"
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

// runtimeSource decides whether a runtime proxy choice can be replayed by
// name: only once every provider of its group has loaded, and only when the
// name comes from exactly one of them, the one recorded if any. mihomo
// selects by name, so a name two providers hold cannot be told apart.
func runtimeSource(loaded map[string]ProviderStatus, providers []string, intent session.SelectionIntent) (code, reason string, waiting []string) {
	var sources []string
	for _, provider := range providers {
		members := loaded[provider].Members
		if len(members) == 0 {
			waiting = append(waiting, session.ProviderKey("proxy", provider))
		} else if slices.Contains(members, intent.Member) {
			sources = append(sources, provider)
		}
	}
	switch {
	case len(waiting) > 0:
		return "ProviderFailed", "provider_initial_failed", waiting
	case intent.Provider != "" && !slices.Contains(sources, intent.Provider):
		return "SelectionStale", "member_missing", nil
	case len(sources) > 1:
		return "SelectionStale", "ambiguous", nil
	}
	return "", "", nil
}

// innerFirst orders the chosen groups so a group comes after every chosen
// group it holds, as selectpath.Shortest sets them: a Fallback pinned on an
// inner group keeps the pin only if that group already runs its choice.
// The walk starts from the chosen groups in name order, so the order is
// the same on every replay; groups that do not hold each other may still
// come out of name order.
func innerFirst(groups map[string]session.ObservedGroup, chosen map[string]session.SelectionIntent) []string {
	out := make([]string, 0, len(chosen))
	seen := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if seen[name] {
			return
		}
		seen[name] = true
		for _, member := range groups[name].All {
			if _, isGroup := groups[member]; isGroup {
				visit(member)
			}
		}
		if _, ok := chosen[name]; ok {
			out = append(out, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(chosen)) {
		visit(name)
	}
	return out
}

// Replay applies the selections of d on its running engine and reports the
// choices it could not apply. A Selector is set; a URLTest or Fallback is
// pinned only for a fixed choice; a LoadBalance is never set. A member is
// missing only when the engine says so: a failed read or write is an error.
// A missing member of a group whose provider delivered nothing waits for
// that provider instead.
func Replay(ctx context.Context, c ProviderController, d session.Deployment) (session.ActivateResult, error) {
	res := session.ActivateResult{AppliedSelections: map[string]session.SelectionIntent{}}
	if len(d.Selections) == 0 {
		return res, nil
	}
	groups, err := c.Groups(ctx)
	if err != nil {
		return res, err
	}
	var loaded map[string]ProviderStatus
	for _, name := range innerFirst(groups, d.Selections) {
		intent, g := d.Selections[name], groups[name]
		warn := func(code, reason string, providers []string) {
			res.Warnings = append(res.Warnings, session.SelectionWarning{Group: name, Member: intent.Member, Fixed: intent.Fixed,
				Runtime: intent.Runtime, Provider: intent.Provider, Code: code, Reason: reason, PendingProviders: providers})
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
			var empty []string
			if names := d.Identity.GroupProviders[name]; len(names) > 0 {
				if loaded == nil {
					if loaded, err = c.Providers(ctx, "proxy"); err != nil {
						return res, err
					}
				}
				for _, provider := range names {
					if len(loaded[provider].Members) == 0 {
						empty = append(empty, session.ProviderKey("proxy", provider))
					}
				}
			}
			if len(empty) > 0 {
				warn("ProviderFailed", "provider_initial_failed", empty)
			} else {
				warn("SelectionStale", "member_missing", nil)
			}
			continue
		}
		if names := d.Identity.GroupProviders[name]; intent.Runtime && len(names) > 0 {
			if loaded == nil {
				if loaded, err = c.Providers(ctx, "proxy"); err != nil {
					return res, err
				}
			}
			if code, reason, waiting := runtimeSource(loaded, names, intent); code != "" {
				warn(code, reason, waiting)
				continue
			}
		}
		applied := session.SelectionIntent{Member: intent.Member, Fixed: g.Type != "Selector", Runtime: intent.Runtime, Provider: intent.Provider}
		if err := c.Select(ctx, name, intent.Member); err != nil {
			// What the engine runs decides, not the request: a request that
			// timed out may have been applied.
			after, readErr := c.Groups(ctx)
			if readErr != nil {
				return res, fmt.Errorf("restore selection of %q: %w", name, errors.Join(err, readErr))
			}
			now, shown := after[name], after[name].Fixed
			if now.Type == "Selector" {
				shown = now.Now
			}
			switch {
			case now.Type == "":
				warn("SelectionStale", "group_missing", nil)
				continue
			case !slices.Contains(now.All, intent.Member):
				warn("SelectionStale", "member_missing", nil)
				continue
			case shown == intent.Member:
				// Applied although the request failed.
			case now.Type == "Fallback" && now.Fixed == "" && errors.Is(err, ErrSelectionNotApplied):
				// mihomo accepted the pin (204) and dropped it at once: a
				// Fallback pin on a member that fails its health check.
				applied.Fixed = false
				warn("SelectionStale", "fixed_unhealthy", nil)
			default:
				return res, fmt.Errorf("restore selection of %q: %w", name, err)
			}
		}
		res.AppliedSelections[name] = applied
	}
	return res, nil
}
