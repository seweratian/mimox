package compiler

import (
	"bytes"
	"errors"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/seweratian/mimox/controlplane/policy"
)

// RelayMigration is what MigrateRelays makes of a Clash YAML source.
type RelayMigration struct {
	Migrated []MigratedRelay `json:"migrated"`
	Refused  []RefusedRelay  `json:"refused"`
	// YAML is the migrated document, set only when every relay group in
	// the source was migrated.
	YAML []byte `json:"-"`
}

// MigratedRelay is a relay group turned into a dialer-proxy chain: Exit,
// the last hop dialed through the ones before it, is the group's only
// member.
type MigratedRelay struct {
	Group string   `json:"group"`
	Hops  []string `json:"hops"`
	Exit  string   `json:"exit"`
}

// RefusedRelay is a relay group with no exact dialer-proxy equivalent.
// Reason is one of dynamic-members, shared-member-list, empty,
// group-member, builtin-member, missing-member, repeated-hop,
// has-dialer-proxy, name-conflict.
type RefusedRelay struct {
	Group  string `json:"group"`
	Reason string `json:"reason"`
	Member string `json:"member,omitempty"`
}

// MigrateRelays rewrites the relay groups mihomo removed into the
// dialer-proxy chains it runs instead, in a copy of source: a relay
// R: [h1 … hn] gains the proxies "R » h2" … "R » hn", each a copy of its
// hop dialed through the one before, and becomes a select group whose only
// member is the last. Only a chain of static proxies has an exact
// equivalent: a group, provider, built-in, missing or repeated member, a
// hop with its own dialer-proxy or a taken name refuses the group.
// Everything else in the document stays as written. It never changes the
// source it reads; nothing calls it implicitly.
func MigrateRelays(source []byte) (RelayMigration, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(source, &doc); err != nil {
		return RelayMigration{}, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return RelayMigration{}, errors.New("source is not a Clash YAML mapping")
	}
	root := doc.Content[0]
	proxies, groups := sequence(root, "proxies"), sequence(root, "proxy-groups")
	proxyByName, taken := map[string]*yaml.Node{}, map[string]bool{}
	for _, p := range items(proxies) {
		if name := scalar(p, "name"); name != "" {
			proxyByName[name], taken[name] = p, true
		}
	}
	for _, g := range items(groups) {
		taken[scalar(g, "name")] = true
	}
	var out RelayMigration
	var plans []MigratedRelay
	for _, g := range items(groups) {
		if !strings.EqualFold(scalar(g, "type"), "relay") {
			continue
		}
		name := scalar(g, "name")
		plan, refusal := planRelay(g, name, proxyByName, taken)
		if refusal != nil {
			out.Refused = append(out.Refused, *refusal)
			continue
		}
		for _, hop := range plan.Hops[1:] {
			taken[name+" » "+hop] = true
		}
		out.Migrated = append(out.Migrated, plan)
		plans = append(plans, plan)
	}
	if len(plans) == 0 || len(out.Refused) > 0 {
		return out, nil
	}
	for _, g := range items(groups) {
		i := slices.IndexFunc(plans, func(p MigratedRelay) bool { return p.Group == scalar(g, "name") })
		if i < 0 || !strings.EqualFold(scalar(g, "type"), "relay") {
			continue
		}
		plan := plans[i]
		previous := plan.Hops[0]
		for _, hop := range plan.Hops[1:] {
			copied := clone(proxyByName[hop])
			setScalar(copied, "name", plan.Group+" » "+hop)
			setScalar(copied, "dialer-proxy", previous)
			proxies.Content = append(proxies.Content, copied)
			previous = plan.Group + " » " + hop
		}
		setScalar(g, "type", "select")
		value(g, "proxies").Content = []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: plan.Exit}}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(&doc), enc.Close()); err != nil {
		return RelayMigration{}, err
	}
	out.YAML = buf.Bytes()
	return out, nil
}

func planRelay(g *yaml.Node, name string, proxyByName map[string]*yaml.Node, taken map[string]bool) (MigratedRelay, *RefusedRelay) {
	refuse := func(reason, member string) (MigratedRelay, *RefusedRelay) {
		return MigratedRelay{}, &RefusedRelay{Group: name, Reason: reason, Member: member}
	}
	for _, key := range []string{"use", "include-all", "include-all-proxies", "include-all-providers", "filter", "exclude-filter", "exclude-type"} {
		if value(g, key) != nil {
			return refuse("dynamic-members", key)
		}
	}
	for i := 0; i+1 < len(g.Content); i += 2 {
		if g.Content[i].Value == "proxies" && g.Content[i+1].Kind == yaml.AliasNode {
			return refuse("shared-member-list", "") // rewriting it would change the other groups too
		}
	}
	var hops []string
	for _, m := range items(value(g, "proxies")) {
		hops = append(hops, m.Value)
	}
	if len(hops) == 0 {
		return refuse("empty", "")
	}
	for i, hop := range hops {
		switch p := proxyByName[hop]; {
		case policy.Builtin(hop):
			return refuse("builtin-member", hop)
		case p == nil && taken[hop]:
			return refuse("group-member", hop)
		case p == nil:
			return refuse("missing-member", hop)
		case slices.Contains(hops[:i], hop):
			return refuse("repeated-hop", hop)
		case value(p, "dialer-proxy") != nil:
			return refuse("has-dialer-proxy", hop)
		case i > 0 && taken[name+" » "+hop]:
			return refuse("name-conflict", name+" » "+hop)
		}
	}
	exit := hops[0]
	if len(hops) > 1 {
		exit = name + " » " + hops[len(hops)-1]
	}
	return MigratedRelay{Group: name, Hops: hops, Exit: exit}, nil
}

// value returns the value under key in mapping m, following an alias.
func value(m *yaml.Node, key string) *yaml.Node {
	m = resolve(m)
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return resolve(m.Content[i+1])
		}
	}
	return nil
}

func resolve(n *yaml.Node) *yaml.Node {
	for n != nil && n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	return n
}

func sequence(m *yaml.Node, key string) *yaml.Node {
	if s := value(m, key); s != nil && s.Kind == yaml.SequenceNode {
		return s
	}
	return nil
}

func items(seq *yaml.Node) []*yaml.Node {
	if seq == nil {
		return nil
	}
	out := make([]*yaml.Node, 0, len(seq.Content))
	for _, n := range seq.Content {
		out = append(out, resolve(n))
	}
	return out
}

func scalar(m *yaml.Node, key string) string {
	if v := value(m, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

// setScalar sets key in mapping m to a plain string, adding the key when
// m has none.
func setScalar(m *yaml.Node, key, text string) {
	v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: text}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			m.Content[i+1] = v
			return
		}
	}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, v)
}

// clone copies a proxy mapping for a new proxy. The copy defines no anchor
// of its own; aliases inside it still name the original's anchors, which
// the document defines earlier.
func clone(n *yaml.Node) *yaml.Node {
	c := *n
	c.Anchor = ""
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, child := range n.Content {
		if child.Kind == yaml.AliasNode {
			c.Content[i] = child
			continue
		}
		c.Content[i] = clone(child)
	}
	return &c
}
