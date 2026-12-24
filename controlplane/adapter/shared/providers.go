package shared

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

// ProviderMembers lists the proxy names each proxy provider holds.
func ProviderMembers(ctx context.Context, c interface {
	Providers(ctx context.Context, kind string) (map[string]ProviderStatus, error)
}) (map[string][]string, error) {
	loaded, err := c.Providers(ctx, "proxy")
	if err != nil {
		return nil, err
	}
	out := make(map[string][]string, len(loaded))
	for name, status := range loaded {
		if status.VehicleType != "compatible" { // the engine's own list of a group
			out[name] = status.Members
		}
	}
	return out, nil
}

// ProviderSource is the proxy provider name as d runs it and what it last
// loaded, nil when its nodes are written into the provider itself.
func ProviderSource(d session.Deployment, name string) (catalog.Config, []byte, error) {
	data, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		return nil, nil, err
	}
	var config struct {
		Providers map[string]catalog.Config `yaml:"proxy-providers"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, nil, err
	}
	provider := config.Providers[name]
	if provider == nil {
		return nil, nil, session.ErrProviderNotFound
	}
	file, _ := provider["path"].(string)
	if file == "" {
		return provider, nil, nil
	}
	if !filepath.IsAbs(file) {
		file = filepath.Join(d.WorkDir, file)
	}
	source, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return provider, nil, nil // the engine runs its payload
	}
	return provider, source, err
}

// ProviderStatus is one provider as the engine reports it.
type ProviderStatus struct {
	// VehicleType is lowercase here, and only here: "http", "file",
	// "inline" or "compatible".
	VehicleType string
	Members     []string  // proxy names of a proxy provider
	RuleCount   int       // rules of a rule provider
	UpdatedAt   time.Time // of a rule provider; zero when it never loaded
}

// Providers reads the proxy or rule providers of the engine.
func (c Controller) Providers(ctx context.Context, kind string) (map[string]ProviderStatus, error) {
	var raw struct {
		Providers map[string]struct {
			VehicleType string    `json:"vehicleType"`
			RuleCount   int       `json:"ruleCount"`
			UpdatedAt   time.Time `json:"updatedAt"`
			Proxies     []struct {
				Name string `json:"name"`
			} `json:"proxies"`
		} `json:"providers"`
	}
	if err := c.request(ctx, http.MethodGet, providerRoute(kind), nil, &raw); err != nil {
		return nil, err
	}
	out := make(map[string]ProviderStatus, len(raw.Providers))
	for name, p := range raw.Providers {
		status := ProviderStatus{VehicleType: strings.ToLower(p.VehicleType), RuleCount: p.RuleCount, UpdatedAt: p.UpdatedAt}
		for _, proxy := range p.Proxies {
			status.Members = append(status.Members, proxy.Name)
		}
		out[name] = status
	}
	return out, nil
}

// RuleProviders lists the rule providers of the engine by name.
func RuleProviders(ctx context.Context, c interface {
	Providers(ctx context.Context, kind string) (map[string]ProviderStatus, error)
}) ([]session.RuleProvider, error) {
	loaded, err := c.Providers(ctx, "rule")
	if err != nil {
		return nil, err
	}
	out := make([]session.RuleProvider, 0, len(loaded))
	for _, name := range slices.Sorted(maps.Keys(loaded)) {
		p := loaded[name]
		out = append(out, session.RuleProvider{Name: name, VehicleType: p.VehicleType, RuleCount: p.RuleCount, UpdatedAt: p.UpdatedAt})
	}
	return out, nil
}

// UpdateProvider asks the engine to fetch one provider now. It sets no
// deadline: a fetch is over only when the controller answers.
func (c Controller) UpdateProvider(ctx context.Context, kind, name string) error {
	return c.call(ctx, 0, http.MethodPut, providerRoute(kind)+"/"+url.PathEscape(name), nil, nil)
}

func providerRoute(kind string) string {
	if kind == "rule" {
		return "/providers/rules"
	}
	return "/providers/proxies"
}

// ProviderController is the part of a controller that updates providers.
type ProviderController interface {
	SelectionController
	Providers(ctx context.Context, kind string) (map[string]ProviderStatus, error)
	UpdateProvider(ctx context.Context, kind, name string) error
}

// providerWait is how long a user waits on a manual provider update.
const providerWait = 25 * time.Second

type flightKey struct{ deployment, kind, name string }

type flight struct {
	done chan struct{}
	err  error
}

// Flights runs at most one manual update per deployment, kind and name.
// A flight ends only on a real controller answer: a dropped connection or
// a caller giving up proves nothing about the engine, so that flight stays
// and its deployment never sends the same update twice.
type Flights struct {
	mu      sync.Mutex
	running map[flightKey]*flight
}

// Update starts or joins the flight and waits for it up to providerWait.
func (f *Flights) Update(ctx context.Context, c ProviderController, deployment, kind, name string) error {
	key := flightKey{deployment, kind, name}
	f.mu.Lock()
	fl := f.running[key]
	if fl == nil {
		if f.running == nil {
			f.running = map[flightKey]*flight{}
		}
		fl = &flight{done: make(chan struct{})}
		f.running[key] = fl
		go func() {
			fl.err = c.UpdateProvider(context.WithoutCancel(ctx), kind, name)
			var status StatusError
			if fl.err == nil || errors.As(fl.err, &status) {
				f.mu.Lock()
				delete(f.running, key)
				f.mu.Unlock()
			}
			close(fl.done)
		}()
	}
	f.mu.Unlock()
	wait := time.NewTimer(providerWait)
	defer wait.Stop()
	select {
	case <-fl.done:
		return fl.err
	case <-wait.C:
	case <-ctx.Done():
	}
	return session.ErrUpdateInFlight
}

// UpdateRuleProvider fetches one rule provider of deployment now.
func UpdateRuleProvider(ctx context.Context, c ProviderController, flights *Flights, deployment, name string) error {
	err := flights.Update(ctx, c, deployment, "rule", name)
	if status := StatusError(0); errors.As(err, &status) && status == http.StatusNotFound {
		return session.ErrProviderNotFound
	}
	return err
}

// ReconcileProviders updates the providers a waiting choice needs, where
// MimoX may (HTTP providers the engine never refreshes itself), and the
// rule providers of that kind that never loaded; then it replays the
// choices that waited. Every other warning of d is kept, and a choice the
// user changed since has no warning left, so a late provider never
// overrides it.
func ReconcileProviders(ctx context.Context, c ProviderController, flights *Flights, d session.Deployment) (session.ActivateResult, error) {
	retry := session.Deployment{Identity: d.Identity, Selections: map[string]session.SelectionIntent{}}
	var kept []session.SelectionWarning
	wanted := map[string]bool{}
	for _, w := range d.SelectionWarnings {
		if w.Code != "ProviderFailed" {
			kept = append(kept, w)
			continue
		}
		if w.Group != "" {
			retry.Selections[w.Group] = session.SelectionIntent{Member: w.Member, Fixed: w.Fixed, Runtime: w.Runtime, Provider: w.Provider}
		}
		for _, key := range w.PendingProviders {
			wanted[key] = true
		}
	}
	rules, err := c.Providers(ctx, "rule")
	if err != nil {
		return session.ActivateResult{}, err
	}
	for name, p := range rules {
		if p.RuleCount == 0 {
			wanted[session.ProviderKey("rule", name)] = true
		}
	}
	failed := map[string]string{}
	for _, key := range slices.Sorted(maps.Keys(wanted)) {
		meta, ok := d.Identity.Providers[key]
		if !ok || meta.VehicleType != "http" || meta.Interval > 0 {
			continue // the engine refreshes it, watches its file, or has it inline
		}
		switch err := flights.Update(ctx, c, d.ID, meta.Kind, meta.Name); {
		case errors.Is(err, session.ErrUpdateInFlight):
			failed[key] = "provider_update_in_flight"
		case err != nil:
			failed[key] = "provider_update_failed"
		}
	}
	res, err := Replay(ctx, c, retry)
	if err != nil {
		return res, err
	}
	for i, w := range res.Warnings {
		for _, key := range w.PendingProviders {
			if reason := failed[key]; reason != "" {
				res.Warnings[i].Reason = reason
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(failed)) {
		if strings.HasPrefix(key, "rule:") {
			res.Warnings = append(res.Warnings, session.SelectionWarning{Code: "ProviderFailed", Reason: failed[key], PendingProviders: []string{key}})
		}
	}
	res.Warnings = append(kept, res.Warnings...)
	return res, nil
}
