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

		resolver, strategy, _ := strings.Cut(g.URL, "#")
		if strategy != "" && strategy != "moving" && strategy != "latest" && strategy != "priority" && strategy != "flow" && !(shared.UDPPolicy{Strategy: strategy}).Lane() {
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
		q := shared.UDPPolicy{Group: g.Name, Members: g.Proxies, Strategy: strategy, Resolver: strings.TrimPrefix(resolver, "dns://"), Interval: g.Interval, Margin: g.Tolerance}
		if err := addGroup(&p, q); err != nil {
			return shared.UDPPolicy{}, err
		}
	}
	_, err = p.FlowNodes()
	return p, err
}

// One TCX attachment owns the gateway. Independent selection groups have
// their own credentials, histories, intervals and coordinator commands.
func addGroup(p *shared.UDPPolicy, q shared.UDPPolicy) error {
	if p.Group == "" {
		*p = q
		return nil
	}
	if len(p.Additional) >= shared.MaxHealthGroups-1 {
		return errors.New("too many UDP health groups")
	}
	if p.Group == q.Group || slices.ContainsFunc(p.Additional, func(g shared.UDPPolicy) bool { return g.Group == q.Group }) {
		return errors.New("duplicate UDP health group")
	}
	if q.Strategy == "flow" {
		if p.Strategy == "flow" {
			return errors.New("only one gateway flow owner is permitted")
		}
		rest := p.Additional
		p.Additional = nil
		q.Additional = append([]shared.UDPPolicy{*p}, rest...)
		*p = q
	} else {
		p.Additional = append(p.Additional, q)
	}
	return nil
}

type Sample struct {
	Node                              string
	TCP6, UDP6, TCP6Share, UDP6Share  int
	TCP, TCPShare, UDPShare           int
	RTT, Average, Failures, Successes int
}
type Report struct {
	Additional                                     []Report `json:",omitempty"`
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
		r.Additional = slices.Clone(r.Additional)
		for i := range r.Additional {
			if r.Additional[i].Flow == "active" {
				r.Additional[i].Flow = "expired"
				r.Additional[i].Forward = ""
			}
		}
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

// Compose lane-local member numbers into the one validated listener map.
// Empty buckets remain empty, so failed lanes use normal policy fallback.
func mergeLane(p shared.UDPPolicy, a []Sample, nodes []string, udp, tcp *[128]uint8) {
	table := udp
	isTCP := strings.HasPrefix(p.Strategy, "flow-tcp")
	if isTCP {
		table = tcp
	}
	start := 0
	if strings.HasSuffix(p.Strategy, "6") {
		start = 64
	}
	own := families(a, isTCP)
	for i := start; i < start+64; i++ {
		table[i] = 0
		if slot := own[i]; slot != 0 {
			table[i] = uint8(1 + slices.Index(nodes, a[slot-1].Node))
		}
	}
}

func measure(ctx context.Context, p shared.UDPPolicy, last []Sample) []Sample {
	a := make([]Sample, len(p.Members))
	copy(a, last)
	var tasks sync.WaitGroup
	for i, node := range p.Members {
		if p.Lane() {
			tasks.Go(func() {
				x := Sample{Node: node}
				target := p.Resolver
				if strings.HasSuffix(p.Strategy, "6") {
					target = resolver6(p)
				}
				ms, e := probe(ctx, p.Endpoints[i], target, strings.HasPrefix(p.Strategy, "flow-tcp"))
				if e != nil {
					x.Failures = a[i].Failures + 1
				} else {
					x.Successes = a[i].Successes + 1
				}
				switch p.Strategy {
				case "flow-tcp4":
					x.TCP = ms
				case "flow-tcp6":
					x.TCP6 = ms
				case "flow-udp4":
					x.RTT = ms
				case "flow-udp6":
					x.UDP6 = ms
				}
				a[i] = x
			})
			continue
		}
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
	timer := time.NewTimer(0)
	defer timer.Stop()
	var id string
	type history struct {
		due     time.Time
		samples []Sample
		report  Report
	}
	var histories [shared.MaxHealthGroups]history
	client, err := shared.RandomToken(16)
	if err != nil {
		return
	}
rounds:
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		next, root := active()
		if next != id {
			id = next
			clear(histories[:])
		}
		if root.Group == "" || len(root.Additional) >= len(histories) {
			timer.Reset(time.Second)
			continue
		}
		groups := append([]shared.UDPPolicy{root}, root.Additional...)
		roundStart := time.Now()
		var snap session.Snapshot
		inspected := false
		var inspectMS int64
		for i, p := range groups {
			h := &histories[i]
			if p.Lane() || roundStart.Before(h.due) {
				continue
			}
			if !inspected {
				snap, err = c.Inspect(ctx)
				if err != nil || snap.Status != session.Active || snap.Active == nil || snap.Active.ID != id {
					timer.Reset(time.Second)
					continue rounds
				}
				inspectMS = time.Since(roundStart).Milliseconds()
				inspected = true
			}
			current := snap.Active.Selections[p.Group]
			period := time.Duration(p.Interval) * time.Second
			if h.due.IsZero() || roundStart.Sub(h.due) >= period {
				h.due = roundStart
			}
			h.due = h.due.Add(period)
			samples := h.samples
			probeStart := time.Now()
			var pending sync.WaitGroup
			if i == 0 && p.Flow {
				for j, q := range groups {
					if q.Lane() {
						pending.Go(func() { hist := &histories[j]; hist.samples = measure(ctx, q, hist.samples) })
					}
				}
			}
			samples = measure(ctx, p, samples)
			pending.Wait()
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
					nodes, _ := p.FlowNodes()
					for j, q := range groups {
						if q.Lane() {
							mergeLane(q, histories[j].samples, nodes, &udp, &tcp)
							for n := range samples {
								switch q.Strategy {
								case "flow-udp4":
									samples[n].UDPShare = 0
								case "flow-tcp4":
									samples[n].TCPShare = 0
								case "flow-udp6":
									samples[n].UDP6Share = 0
								case "flow-tcp6":
									samples[n].TCP6Share = 0
								}
							}
						}
					}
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
			if i == 0 {
				m.expires = expires
			}
			h.report = Report{InspectMS: inspectMS, ProbeMS: probeEnd.Sub(probeStart).Milliseconds(), PublishMS: publishMS, Forward: forward, Flow: state, Group: p.Group, Resolver: p.Resolver, Resolver6: resolver6(p), Current: current, Preferred: best, Time: time.Now().Unix(), Samples: samples}
			if !expires.IsZero() {
				h.report.LeaseSeconds = lease
				h.report.ValidUntil = expires.Unix()
			}
			if state == "unavailable" {
				h.due = time.Now().Add(3 * time.Second)
			}
			h.samples = samples
			m.report = histories[0].report
			for j := 1; j < len(groups); j++ {
				if i == 0 && groups[j].Lane() {
					lane := &histories[j]
					lane.due = h.due
					lane.report = h.report
					lane.report.Group = groups[j].Group
					lane.report.Resolver = groups[j].Resolver
					lane.report.Resolver6 = resolver6(groups[j])
					lane.report.Samples = lane.samples
					lane.report.Current = ""
					lane.report.Preferred = groups[j].Strategy
				}
				if histories[j].report.Group != "" {
					m.report.Additional = append(m.report.Additional, histories[j].report)
				}
			}
			m.mu.Unlock()
			if best == current {
				continue
			}
			request, err := shared.RandomToken(16)
			if err != nil {
				continue
			}
			inspected = false
			_, err = c.Submit(ctx, session.Request{Command: "select", ClientID: client, RequestID: request, CatalogEpoch: snap.CatalogEpoch, ExpectedGeneration: snap.Generation, Payload: session.Payload{Group: p.Group, Member: best}})
			if err != nil {
				// A concurrent change wins. Re-evaluate fresh samples next round.
				h.samples = nil
			}
		}
		// Wake exactly at the next deadline instead of rounding every round
		// up to the next one-second tick. Keep checking for deployment changes.
		delay := time.Second
		for i := range groups {
			delay = min(delay, time.Until(histories[i].due))
		}
		timer.Reset(max(100*time.Millisecond, delay))
	}
}
