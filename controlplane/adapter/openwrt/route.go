package openwrt

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"
)

// Use only the reserved mark and table. Never flush the table or
// adopt existing routes unless a saved receipt confirms ownership.
type routePolicy struct{ V4, V6, Tun bool }

func (s GatewaySpec) policy() routePolicy {
	if !s.Tun && s.TProxyPort == 0 {
		return routePolicy{}
	}
	p := routePolicy{Tun: s.Tun}
	for _, src := range s.LanSubnets {
		if strings.Contains(src, ":") {
			p.V6 = true
		} else {
			p.V4 = true
		}
	}
	return p
}
func (a *Adapter) unroute(ctx context.Context, p routePolicy) error {
	return a.syncPolicy(ctx, p, true, true, true)
}
func (a *Adapter) routes(ctx context.Context, p routePolicy, owned, change bool) error {
	w := a.policyWatch
	if _, real := a.runner.(ExecRunner); !real || w == nil || !owned || !change || watchRoutes == nil || !(p.V4 || p.V6) {
		return a.syncPolicy(ctx, p, owned, change, false)
	}
	if w.events != nil && w.policy == p && w.events.quiet() {
		if time.Since(w.checked) < 30*time.Second {
			return ctx.Err()
		}
		if w.digest != "" && routeDigest != nil && routeDigest(ctx, p) == w.digest && w.events.quiet() {
			w.checked = time.Now()
			return ctx.Err()
		}
	}
	w.reset()
	// Subscribe before readback. A concurrent change, including a repair
	// we performed ourselves, prevents reuse until a fresh confirmation.
	events := watchRoutes()
	err := a.syncPolicy(ctx, p, true, true, false)
	if events != nil {
		var digest string
		if err == nil && routeDigest != nil {
			digest = routeDigest(ctx, p)
		}
		if err == nil && events.quiet() {
			*w = policyWatch{events, p, time.Now(), digest}
		} else {
			events.close()
		}
	}
	return err
}
func (a *Adapter) syncPolicy(ctx context.Context, p routePolicy, owned, change, remove bool) error {
	if !p.V4 && !p.V6 {
		return nil
	}
	ip, err := a.runner.LookPath("ip")
	if err != nil {
		return err
	}
	for _, fam := range []string{"-4", "-6"} {
		if fam == "-4" && !p.V4 || fam == "-6" && !p.V6 {
			continue
		}
		list := func(args string) ([]map[string]any, error) {
			raw, err := a.runner.Run(ctx, ip, strings.Fields("-j "+fam+" "+args), nil)
			if err != nil {
				return nil, err
			}
			var rows []map[string]any
			if err = json.Unmarshal(raw, &rows); err != nil {
				return nil, fmt.Errorf("ip-full required: %w", err)
			}
			return rows, nil
		}
		// ip-full accepts multiple read-only operations in one process.
		// Older versions can still use the separate commands.
		var rules, routes []map[string]any
		if _, real := a.runner.(ExecRunner); real && a.snapshot != nil {
			raw, e := a.runner.Run(ctx, ip, []string{fam, "-j", "-batch", "-"}, []byte("rule show\nroute show table all\n"))
			if e == nil {
				rules, routes = policyBatch(raw)
			}
		}
		if rules == nil || routes == nil {
			rules, err = list("rule show")
			if err != nil {
				return err
			}
			routes, err = list("route show table all")
			if err != nil {
				return err
			}
		}
		rule, route := false, false
		for _, r := range rules {
			if fmt.Sprint(r["table"]) != "19876" && r["priority"] != float64(19876) && r["fwmark"] != "0x4d5801" {
				continue
			}
			if !owned || rule || r["priority"] != float64(19876) || r["fwmark"] != "0x4d5801" || r["src"] != "all" || fmt.Sprint(r["table"]) != "19876" || fmt.Sprint(r["protocol"]) != "201" || len(r) != 5 {
				return fmt.Errorf("%w: %s routing rule 19876", ErrConflict, fam)
			}
			rule = true
		}
		for _, r := range routes {
			if fmt.Sprint(r["table"]) != "19876" {
				continue
			}
			match := r["dev"] == "lo" && r["type"] == "local"
			if p.Tun {
				match = r["dev"] == "mx-tun" && (r["type"] == nil || r["type"] == "unicast")
			}
			if !owned || route || !match || r["gateway"] != nil || r["dst"] != "default" || fmt.Sprint(r["protocol"]) != "201" {
				return fmt.Errorf("%w: %s routing table 19876", ErrConflict, fam)
			}
			route = true
		}
		if !change {
			continue
		}
		op := "add"
		if remove {
			op = "del"
		}
		dest := "local default dev lo"
		if p.Tun {
			dest = "default dev mx-tun"
		}
		routeArgs := "route " + op + " " + dest + " table 19876 proto 201"
		ruleArgs := "rule " + op + " pref 19876 fwmark 0x4d5801 lookup 19876 protocol 201"
		run := func(args string) error {
			_, err := a.runner.Run(ctx, ip, strings.Fields(fam+" "+args), nil)
			return err
		}
		if !remove && !route {
			if err = run(routeArgs); err != nil {
				return err
			}
		}
		if rule == remove {
			if err = run(ruleArgs); err != nil {
				return err
			}
		}
		if remove && route {
			if err = run(routeArgs); err != nil {
				return err
			}
		}
	}
	return nil
}

func policyBatch(raw []byte) (rules, routes []map[string]any) {
	d := json.NewDecoder(bytes.NewReader(raw))
	if d.Decode(&rules) != nil || d.Decode(&routes) != nil || d.Decode(new(any)) != io.EOF || rules == nil || routes == nil {
		return nil, nil
	}
	return rules, routes
}

type policyEvents interface {
	quiet() bool
	close()
}

var routeDigest func(context.Context, routePolicy) string
var watchRoutes func() policyEvents

// Owned exclusively by HelperServer under mu. No receipts, mutations or
// negative observations are memoized. All non-observe operations bypass it.
type policyWatch struct {
	events  policyEvents
	policy  routePolicy
	checked time.Time
	digest  string
}

func (w *policyWatch) reset() {
	if w.events != nil {
		w.events.close()
	}
	*w = policyWatch{}
}
