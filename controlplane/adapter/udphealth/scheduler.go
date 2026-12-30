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
		if strategy != "" && strategy != "moving" && strategy != "latest" && strategy != "priority" && strategy != "flow" {
			return p, errors.New("unknown UDP selection strategy")
		}
		switch resolver {
		case "dns://1.1.1.1", "dns://8.8.8.8", "dns://223.5.5.5", "dns://119.29.29.29":
		default:
			return p, errors.New("unsupported UDP health resolver")
		}
		if len(g.Proxies) < 2 || len(g.Proxies) > 8 || g.Interval < 10 || g.Interval > 3600 || strategy == "flow" && g.Interval > 60 || g.Tolerance < 0 || g.Tolerance > 1000 {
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
	TCP6, UDP6, TCP6Share, UDP6Share  int
	TCP, TCPShare, UDPShare           int
	RTT, Average, Failures, Successes int
}
type Report struct {
	InspectMS, ProbeMS, PublishMS                  int64
	LeaseSeconds                                   int
	ValidUntil                                     int64
	Forward                                        string
	Flow                                           string
	Group, Resolver, Resolver6, Current, Preferred string
	Time                                           int64
	Samples                                        []Sample
}
type Monitor struct {
	Publish func(context.Context, string, [128]uint8, [128]uint8, int) (string, error)
	mu      sync.Mutex
	id      string
	report  Report
	expires time.Time
}

func (m *Monitor) Read(id string) any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if id == "" || id != m.id {
		return Report{}
	}
	r := m.report // published slices are immutable
	if r.Flow == "active" && !time.Now().Before(m.expires) {
		r.Flow = "expired"
		r.Forward = ""
	}
	return r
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

// budget apportions 64 hash buckets independently per transport. Guarantee
// every responsive member a bucket, then smooth the inverse latency weights.
func budget(a []Sample, tcp bool) (out [64]uint8) {
	var weights, credit [8]int
	sum, n := 0, 0
	for i, s := range a {
		ms := s.RTT
		if tcp {
			ms = s.TCP
			a[i].TCPShare = 0
		} else {
			a[i].UDPShare = 0
		}
		if ms <= 0 {
			continue
		}
		weights[i] = max(1, 10000/(20+ms))
		sum += weights[i]
		out[n] = uint8(i + 1)
		n++
	}
	if sum == 0 {
		return
	}
	for ; n < len(out); n++ {
		best := -1
		for i, w := range weights {
			if w == 0 {
				continue
			}
			credit[i] += w
			if best < 0 || credit[i] > credit[best] {
				best = i
			}
		}
		out[n] = uint8(best + 1)
		credit[best] -= sum
	}
	for _, slot := range out {
		if tcp {
			a[slot-1].TCPShare++
		} else {
			a[slot-1].UDPShare++
		}
	}
	return
}

// Probe the same provider over a literal IPv6 destination, never via
// DNS64 or the system resolver. Each family owns 64 independent buckets.
func resolver6(p shared.UDPPolicy) string {
	if !p.IPv6 || !p.Flow {
		return ""
	}
	switch p.Resolver {
	case "1.1.1.1":
		return "2606:4700:4700::1111"
	case "8.8.8.8":
		return "2001:4860:4860::8888"
	case "223.5.5.5":
		return "2400:3200::1"
	case "119.29.29.29":
		return "2402:4e00::"
	}
	return ""
}
func families(a []Sample, tcp bool) (out [128]uint8) {
	v6 := make([]Sample, len(a))
	for i, s := range a {
		v6[i] = Sample{TCP: s.TCP6, RTT: s.UDP6}
	}
	x, y := budget(a, tcp), budget(v6, tcp)
	copy(out[:64], x[:])
	copy(out[64:], y[:])
	for i, s := range v6 {
		if tcp {
			a[i].TCP6Share = s.TCPShare
		} else {
			a[i].UDP6Share = s.UDPShare
		}
	}
	return
}

func measure(ctx context.Context, p shared.UDPPolicy, last []Sample) []Sample {
	a := make([]Sample, len(p.Members))
	copy(a, last)
	var tasks sync.WaitGroup
	for i, node := range p.Members {
		if p.Strategy == "flow" {
			if target := resolver6(p); target != "" {
				tasks.Go(func() { a[i].TCP6, _ = probe(ctx, p.Endpoints[i], target, true) })
				tasks.Go(func() { a[i].UDP6, _ = probe(ctx, p.Endpoints[i], target, false) })
			}
			tasks.Go(func() { a[i].TCP, _ = probe(ctx, p.Endpoints[i], p.Resolver, true) })
		}
		tasks.Go(func() {
			s := &a[i]
			s.Node = node
			ms, err := probe(ctx, p.Endpoints[i], p.Resolver, false)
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
		roundStart := time.Now()
		snap, err := c.Inspect(ctx)
		if err != nil || snap.Status != session.Active || snap.Active == nil || snap.Active.ID != id {
			continue
		}
		current := snap.Active.Selections[p.Group]
		// Bound the refresh period from the start of measurement. Long
		// resolver round trips should not accumulate across renewals.
		due = roundStart.Add(time.Duration(p.Interval) * time.Second)
		probeStart := time.Now()
		samples = measure(ctx, p, samples)
		if ctx.Err() != nil {
			return
		}
		probeEnd := time.Now()
		var publishMS int64
		best := choose(samples, current, p.Margin, p.Strategy)
		forward, state := "", ""
		var expires time.Time
		lease := 0
		if p.Strategy == "flow" {
			state = "fallback"
			best = current
			// Inspect verified the coordinator and child sockets immediately
			// before probing. Reject a replaced run. The helper still checks
			// deployment, receipt, live nft digest and devices under its lock
			// on every publication. Never issue another reconcile from here.
			currentID, _ := active()
			if currentID != id {
				continue
			}
			if p.Flow && m.Publish != nil && snap.Resources.Capture.Observed == session.ResourceOn && snap.Resources.Capture.Owner == session.OwnerMimoX {
				udp, tcp := families(samples, false), families(samples, true)
				// Two missed rounds plus a bounded inspection/probe budget.
				// The conservative local deadline begins before RPC, never after it.
				lease = min(120, 3*p.Interval+10)
				start := time.Now()
				if mode, e := m.Publish(ctx, id, udp, tcp, lease); e == nil {
					expires = start.Add(time.Duration(lease) * time.Second)
					forward = mode
					state = "active"
				} else {
					state = "unavailable"
				}
				publishMS = time.Since(start).Milliseconds()
			}
		}
		m.mu.Lock()
		m.id = id
		m.expires = expires
		m.report = Report{InspectMS: probeStart.Sub(roundStart).Milliseconds(), ProbeMS: probeEnd.Sub(probeStart).Milliseconds(), PublishMS: publishMS, Forward: forward, Flow: state, Group: p.Group, Resolver: p.Resolver, Resolver6: resolver6(p), Current: current, Preferred: best, Time: time.Now().Unix(), Samples: samples}
		if !expires.IsZero() {
			m.report.LeaseSeconds = lease
			m.report.ValidUntil = expires.Unix()
		}
		if state == "unavailable" {
			due = time.Now().Add(3 * time.Second)
		}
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
