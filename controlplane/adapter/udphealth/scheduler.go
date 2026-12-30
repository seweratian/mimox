//go:build mimox_openwrt

package udphealth

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// A group name in untrusted subscription YAML alone can never enroll nodes.
func Policy(ctx context.Context, s *catalog.Store, id int64) (shared.UDPPolicy, error) {
	var p shared.UDPPolicy
	if id <= 0 {
		return p, nil
	}
	d, err := s.Detail(ctx, id)
	if err != nil {
		return p, err
	}
	for _, o := range d.Overrides {
		if !o.Enabled || o.ProfileID == nil || *o.ProfileID != id || o.Kind != "yaml_merge" || !strings.HasPrefix(o.Name, "UDP-DNS · ") {
			continue
		}
		raw, err := s.OverrideContent(ctx, o.ID)
		if err != nil {
			return p, err
		}
		var doc struct {
			Groups []struct {
				Name, Type, URL     string
				Proxies             []string
				Interval, Tolerance int
			} `json:"append-proxy-groups"`
		}
		if json.Unmarshal([]byte(raw), &doc) != nil || len(doc.Groups) != 1 {
			continue
		}
		g := doc.Groups[0]
		if g.Type != "select" || g.Name == "" || o.Name != "UDP-DNS · "+g.Name {
			continue
		}
		if p.Group != "" {
			return p, errors.New("only one UDP-DNS policy per profile may be enabled")
		}
		resolver, strategy, _ := strings.Cut(g.URL, "#")
		if strategy != "" && strategy != "moving" && strategy != "latest" && strategy != "priority" {
			return p, errors.New("unknown UDP selection strategy")
		}
		switch resolver {
		case "dns://1.1.1.1", "dns://8.8.8.8", "dns://223.5.5.5", "dns://119.29.29.29":
		default:
			return p, errors.New("unsupported UDP health resolver")
		}
		if len(g.Proxies) < 2 || len(g.Proxies) > 8 || g.Interval < 10 || g.Interval > 3600 || g.Tolerance < 0 || g.Tolerance > 1000 {
			return p, errors.New("invalid UDP health settings")
		}
		for i, n := range g.Proxies {
			if n == "" || n == "DIRECT" || n == "REJECT" || n == g.Name || slices.Contains(g.Proxies[:i], n) {
				return p, errors.New("invalid UDP probe member")
			}
		}
		p = shared.UDPPolicy{Group: g.Name, Members: g.Proxies, Strategy: strategy, Resolver: strings.TrimPrefix(resolver, "dns://"), Interval: g.Interval, Margin: g.Tolerance}
	}
	return p, nil
}

type Sample struct {
	Node                              string
	RTT, Average, Failures, Successes int
}
type Report struct {
	Group, Resolver, Current, Preferred string
	Time                                int64
	Samples                             []Sample
}
type Monitor struct {
	mu     sync.Mutex
	id     string
	report Report
}

func (m *Monitor) Read(id string) any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == "" || id != m.id {
		return Report{}
	}
	return m.report // published slices are immutable
}

// Failed samples are never included in latency. Require two consecutive
// misses for failover and two successful probes for latency switches.
func choose(samples []Sample, current string, margin int, strategy string) string {
	score := func(s *Sample) int {
		if strategy == "latest" {
			return s.RTT
		}
		return s.Average
	}
	var best, old *Sample
	for i := range samples {
		a := &samples[i]
		if a.Node == current {
			old = a
		}
		if a.RTT > 0 && (best == nil || (strategy != "priority" && score(a) < score(best))) {
			best = a
		}
	}
	if best == nil || old == nil || best == old {
		return current
	}
	if old.Failures >= 2 {
		return best.Node
	}
	if old.RTT == 0 || best.Successes < 2 || (strategy != "priority" && score(best)+margin >= score(old)) {
		return current
	}
	return best.Node
}

func measure(ctx context.Context, p shared.UDPPolicy, last []Sample) []Sample {
	a := make([]Sample, len(p.Members))
	copy(a, last)
	var tasks sync.WaitGroup
	for i, node := range p.Members {
		tasks.Go(func() {
			s := &a[i]
			s.Node = node
			ms, err := probe(ctx, p.Endpoints[i], p.Resolver)
			if err != nil {
				s.RTT = 0
				s.Failures++
				s.Successes = 0
				return
			}
			s.RTT = ms
			if s.Average == 0 || s.Failures > 0 {
				s.Average = ms
			} else {
				s.Average = (s.Average*3 + ms) / 4
			}
			s.Successes++
			s.Failures = 0
		})
	}
	tasks.Wait()
	return a
}

// Run follows the active deployment. All writes use the same generation-
// and catalog-checked coordinator command as interactive selection.
func (m *Monitor) Run(ctx context.Context, c *session.Coordinator, active func() (string, shared.UDPPolicy)) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var id string
	var due time.Time
	var samples []Sample
	client, err := shared.RandomToken(16)
	if err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		next, p := active()
		if next != id {
			id = next
			due = time.Time{}
			samples = nil
		}
		if p.Group == "" || time.Now().Before(due) {
			continue
		}
		snap, err := c.Inspect(ctx)
		if err != nil || snap.Status != session.Active || snap.Active == nil || snap.Active.ID != id {
			continue
		}
		current := snap.Active.Selections[p.Group]
		samples = measure(ctx, p, samples)
		due = time.Now().Add(time.Duration(p.Interval) * time.Second)
		if ctx.Err() != nil {
			return
		}
		best := choose(samples, current, p.Margin, p.Strategy)
		m.mu.Lock()
		m.id = id
		m.report = Report{p.Group, p.Resolver, current, best, time.Now().Unix(), samples}
		m.mu.Unlock()
		if best == current {
			continue
		}
		request, err := shared.RandomToken(16)
		if err != nil {
			continue
		}
		_, err = c.Submit(ctx, session.Request{Command: "select", ClientID: client, RequestID: request, CatalogEpoch: snap.CatalogEpoch, ExpectedGeneration: snap.Generation, Payload: session.Payload{Group: p.Group, Member: best}})
		if err != nil {
			// A concurrent change wins. Re-evaluate fresh samples next round.
			samples = nil
		}
	}
}
