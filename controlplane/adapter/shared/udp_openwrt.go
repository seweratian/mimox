//go:build mimox_openwrt

package shared

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// UDPPolicy comes only from an explicit, profile-scoped product override.
// Inbound addresses, ports and credentials are never taken from the profile.
const FlowBase = 19880

const MaxHealthGroups = 4

type UDPPolicy struct {
	Additional         []UDPPolicy `json:",omitempty"`
	Flow, IPv6         bool
	Group              string
	Members            []string
	Resolver, Strategy string
	Interval, Margin   int
	Endpoints          []SOCKSEndpoint
}

const binding = "managed.router-udp-probes"

func DecodePolicy(d session.Deployment) (p UDPPolicy) {
	raw, _ := d.Bindings[binding].(string)
	if raw == "" || json.Unmarshal([]byte(raw), &p) != nil || len(p.Endpoints) != len(p.Members) {
		return UDPPolicy{}
	}
	if len(p.Additional) >= MaxHealthGroups {
		return UDPPolicy{}
	}
	for _, q := range p.Additional {
		if q.Flow || q.Strategy == "flow" || len(q.Additional) > 0 || len(q.Endpoints) != len(q.Members) {
			return UDPPolicy{}
		}
	}
	return p
}

func RenderProbes(ctx context.Context, c session.Candidate, g *Gateway, priv bool, p UDPPolicy) (*Rendered, error) {
	return render(ctx, c, g, false, priv, func(r *Rendered, cfg catalog.Config) error {
		// A missing or modified group must not authorize a probe through DIRECT.
		var out struct {
			Groups []struct {
				Name, Type string
				Proxies    []string
			} `json:"proxy-groups"`
			Proxies []struct{ Name string }
		}
		data, err := json.Marshal(cfg)
		if err != nil {
			return err
		}
		if err = json.Unmarshal(data, &out); err != nil {
			return err
		}
		listeners, _ := cfg["listeners"].([]any)
		var routes []any
		groups := append([]UDPPolicy{p}, p.Additional...)
		if len(groups) > MaxHealthGroups {
			return errors.New("too many health groups")
		}
		for i := range groups {
			p := &groups[i]
			if i > 0 && p.Strategy == "flow" {
				return errors.New("duplicate gateway scheduler")
			}
			valid := false
			for _, group := range out.Groups {
				if group.Name == p.Group && group.Type == "select" && slices.Equal(group.Proxies, p.Members) {
					valid = true
				}
			}
			if !valid {
				return errors.New("UDP probe group no longer matches local override")
			}
			p.IPv6 = g != nil && g.IPv6
			p.Flow = p.Strategy == "flow" && g != nil && g.FlowUpdate != nil
			if p.Flow {
				for i := range p.Members {
					port := FlowBase + i
					if slices.Contains(r.excluded, port) {
						return errors.New("flow listener port conflict")
					}
					r.excluded = append(r.excluded, port)
				}
			}
			for idx, member := range p.Members {
				if p.Flow {
					if strings.ContainsAny(member, ",\r\n") || strings.TrimSpace(member) != member {
						return errors.New("invalid flow target name")
					}
					hosts := []string{Loopback}
					if g.IPv6 {
						hosts = append(hosts, "::1")
					}
					for j, host := range hosts {
						name := "mimox-flow-" + strconv.Itoa(idx) + "-" + strconv.Itoa(j)
						listeners = append(listeners, catalog.Config{"name": name, "type": "tproxy", "listen": host, "port": FlowBase + idx, "udp": true})
						routes = append(routes, "IN-NAME,"+name+","+member)
					}
				}
				ok := false
				for _, proxy := range out.Proxies {
					if proxy.Name == member {
						ok = true
						break
					}
				}
				if !ok {
					return errors.New("UDP probe requires a concrete profile node")
				}
				port, err := r.reserve(ctx, true)
				if err != nil {
					return err
				}
				user, err := RandomToken(12)
				if err != nil {
					return err
				}
				pass, err := RandomToken(18)
				if err != nil {
					return err
				}
				p.Endpoints = append(p.Endpoints, SOCKSEndpoint{Port: port, User: user, Password: pass})
				listeners = append(listeners, catalog.Config{"name": "mimox-udp-" + strconv.Itoa(port), "type": "socks", "listen": Loopback, "port": port, "udp": true, "proxy": member, "users": []any{catalog.Config{"username": user, "password": pass}}})
			}
		}
		p = groups[0]
		p.Additional = groups[1:]
		if p.Flow {
			rules, ok := cfg["rules"].([]any)
			if !ok {
				return errors.New("flow requires rules")
			}
			cfg["rules"] = append(routes, rules...)
		}
		cfg["listeners"] = listeners
		private, err := json.Marshal(p)
		if err != nil {
			return err
		}
		r.Bindings[binding] = string(private)
		return nil
	})
}
