package compiler

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

// reservedPrefix marks the keys MimoX adds to a configuration itself; those a
// source, an override or a script brings are dropped.
const reservedPrefix = "x-mimox-"

var managedKeys = strings.Fields("external-controller external-controller-tls external-controller-unix external-controller-pipe external-controller-cors external-ui external-ui-url external-ui-name external-doh-server secret port socks-port redir-port tproxy-port mixed-port listeners tunnels allow-lan bind-address authentication skip-auth-prefixes lan-allowed-ips lan-disallowed-ips tun profile ipv6 mode")

type generation struct {
	out            *Result
	config, plugin catalog.Config
	xray           []PlanNode
	rewritten      map[int64]bool
	errors         []string
	// fronts are the outbounds expanded from embedded front proxies, in
	// order. They belong to no group and no rule may target them.
	fronts    map[string]bool
	frontList []string
	userRules []string
}

func (g *generation) warn(layer, format string, values ...any) {
	g.out.Warnings = append(g.out.Warnings, catalog.Issue{Layer: layer, Message: fmt.Sprintf(format, values...)})
}

func (g *generation) fail(format string, values ...any) {
	g.errors = append(g.errors, fmt.Sprintf(format, values...))
}

func (g *generation) generate(in input) {
	groups := in.layers.Groups
	names := map[string]bool{}
	for _, row := range groups {
		names[row.Name] = true
	}
	taken := map[string]bool{}
	for n := range names {
		taken[n] = true
	}
	proxies, inbounds, outbounds, routing := []any{}, []any{}, []any{}, []any{}
	var chained []chainedNode
	stale := map[int64]bool{}
	byUpstream := map[string]string{}
	for _, node := range in.nodes {
		if node.stale {
			stale[node.id] = true
		}
		name := strings.TrimSpace(node.name)
		if name == "" {
			name = fmt.Sprintf("节点 %d", node.id)
		}
		if taken[name] || policy.Builtin(name) {
			stem := name
			for i := 2; ; i++ {
				suffix := fmt.Sprintf("(%d)", i)
				if i <= 20 {
					suffix = string(rune(0x2460 + i - 1))
				}
				name = stem + " " + suffix
				if !taken[name] && !policy.Builtin(name) {
					break
				}
			}
		}
		taken[name] = true
		if _, ok := byUpstream[node.upstream]; !ok {
			byUpstream[node.upstream] = name
		}
		g.out.NameByNodeID[node.id] = name
		g.out.NodeIDByName[name] = node.id
		if node.issue != nil {
			g.out.EngineIssues = append(g.out.EngineIssues, *node.issue)
			g.fail("%s", node.issue.Explain(name))
			continue
		}
		if node.xray != nil {
			if strings.TrimSpace(text(node.spec["dialer-proxy"])) != "" {
				g.warn(managedLayerName, "节点「%s」由 Xray 运行，它的链式前置代理不会生效", name)
			}
			// The engine adapter replaces these check-only bindings with a
			// port and password of its own.
			port, user, pass := 20000+len(g.xray), "check", "check"
			n := len(inbounds) + 1
			g.xray = append(g.xray, PlanNode{ID: node.id, Name: name})
			inTag, outTag := fmt.Sprintf("in-%d", n), fmt.Sprintf("out-%d", n)
			udp := node.spec["udp"] != false
			proxies = append(proxies, catalog.Config{"name": name, "type": "socks5", "server": "127.0.0.1", "port": port, "username": user, "password": pass, "udp": udp})
			inbounds = append(inbounds, catalog.Config{"tag": inTag, "listen": "127.0.0.1", "port": port, "protocol": "socks", "settings": catalog.Config{
				"auth": "password", "udp": udp, "ip": "127.0.0.1", "accounts": []any{catalog.Config{"user": user, "pass": pass}},
			}})
			outbound := hopping(copyMap(node.xray))
			outbound["tag"] = outTag
			outbounds = append(outbounds, outbound)
			routing = append(routing, catalog.Config{"type": "field", "inboundTag": []any{inTag}, "outboundTag": outTag})
			continue
		}
		spec := copyMap(node.spec)
		spec["name"] = name
		switch strings.ToLower(text(spec["type"])) {
		case "openvpn":
			cert := strings.TrimSpace(text(spec["cert"])) != "" && strings.TrimSpace(text(spec["key"])) != ""
			if !cert && strings.TrimSpace(text(spec["username"])) == "" {
				g.fail("OpenVPN 节点「%s」缺少用户名或客户端证书，请先编辑节点填写认证信息", name)
			}
		case "wireguard":
			if integer(spec["mtu"]) <= 0 {
				spec["mtu"] = 1280
			}
		}
		if front, ok := spec[catalog.FrontProxyKey].(catalog.Config); ok {
			chained = append(chained, chainedNode{spec, front})
		}
		proxies = append(proxies, spec)
	}
	// Named once every node has its final name, so no front takes a
	// node's or a group's name.
	for _, c := range chained {
		proxies = append(proxies, g.frontProxy(c.spec, c.front, taken))
	}
	dialTargets := map[string]bool{}
	for n := range names {
		dialTargets[n] = true
	}
	for _, name := range objectNames(proxies) {
		dialTargets[name] = true
	}
	// The source names a node as it does itself; a remark or a name taken
	// twice renames the node here.
	finalName := func(name string) string {
		if now, ok := byUpstream[name]; ok && !dialTargets[name] && !policy.Builtin(name) {
			return now
		}
		return name
	}
	for _, p := range proxies {
		spec := asMap(p)
		dp := strings.TrimSpace(text(spec["dialer-proxy"]))
		if now := finalName(dp); now != dp {
			dp, spec["dialer-proxy"] = now, now
		}
		if dp == "" || policy.Builtin(dp) || dialTargets[dp] {
			continue
		}
		msg := fmt.Sprintf("节点「%s」的链式前置代理「%s」不在当前配置里", spec["name"], dp)
		if len(in.layers.ProxyProviders) > 0 {
			g.warn(staticLayer, "%s", msg)
		} else {
			g.fail("%s", msg)
		}
	}
	if len(inbounds) > 0 {
		g.plugin = catalog.Config{"log": catalog.Config{"loglevel": "warning"}, "inbounds": inbounds, "outbounds": outbounds, "routing": catalog.Config{"rules": routing}}
	}
	resolved := g.groups(groups, in.additions, names, stale)
	renamed := func(rules []string) []string {
		out := make([]string, len(rules))
		for i, rule := range rules {
			out[i] = policy.RenameRuleTarget(rule, finalName)
		}
		return out
	}
	prepended, appended := renamed(in.layers.PrependRules), renamed(in.layers.AppendRules)
	rules := policy.AppendRules(slices.Concat(prepended, renamed(in.layers.Rules)), appended)
	g.checkRules(rules, staticLayer)
	g.userRules = slices.Concat(prepended, appended)

	m := in.managed
	cfg := withoutManaged(in.baseExtra)
	if m.DNSForce {
		for k := range cfg {
			if strings.EqualFold(k, "dns") {
				delete(cfg, k)
			}
		}
	}
	if in.baseExtra["dns"] == nil || m.DNSForce {
		cfg["dns"] = m.DNS
		if m.DNS == nil {
			cfg["dns"] = defaultDNS(m.IPv6)
		}
	}
	if m.Sniffer && in.baseExtra["sniffer"] == nil {
		cfg["sniffer"] = defaultSniffer()
	}
	if subRules := asMap(cfg["sub-rules"]); subRules != nil {
		cfg["sub-rules"] = copyMap(subRules)
		for name, list := range subRules {
			if _, ok := list.([]any); ok {
				asMap(cfg["sub-rules"])[name] = renamed(stringsOf(list))
			}
		}
	}
	if len(proxies) > 0 {
		cfg["proxies"] = proxies
	}
	if len(resolved) > 0 {
		cfg["proxy-groups"] = resolved
	}
	if len(rules) > 0 {
		cfg["rules"] = rules
	}
	if len(in.layers.ProxyProviders) > 0 {
		cfg["proxy-providers"] = providers(in.layers.ProxyProviders, finalName)
	}
	if len(in.layers.RuleProviders) > 0 {
		cfg["rule-providers"] = providers(in.layers.RuleProviders, finalName)
	}
	g.config = mergeMaps(cfg, withoutManaged(m.Advanced))
	if m.AllowLan && m.LanUser == nil {
		g.fail("允许局域网连接时必须设置认证")
	}
}

type chainedNode struct{ spec, front catalog.Config }

// frontProxy expands a node's embedded front proxy into its own outbound,
// named after the node's final name ("<节点名> · 前置"), and points the
// node's dialer-proxy at it. Built at every compile, it follows renames
// and also runs for a library's single node; hideFronts keeps it out of
// every group and rule.
func (g *generation) frontProxy(spec, front catalog.Config, taken map[string]bool) catalog.Config {
	stem := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, text(spec["name"])) + " · 前置"
	name := stem
	for i := 2; taken[name] || policy.Builtin(name); i++ {
		name = fmt.Sprintf("%s %d", stem, i)
	}
	taken[name] = true
	if g.fronts == nil {
		g.fronts = map[string]bool{}
	}
	g.fronts[name] = true
	g.frontList = append(g.frontList, name)
	out := copyMap(front)
	out["name"] = name
	if out["type"] == "socks5" {
		out["udp"] = true
	}
	delete(spec, catalog.FrontProxyKey)
	spec["dialer-proxy"] = name
	return out
}

// hideFronts keeps the expanded front proxies out of the final config's
// groups and rules: groups that take every proxy exclude them by exact
// name, and an explicit group member or rule target naming one is an
// error. It runs once, after overrides.
func (g *generation) hideFronts() {
	if len(g.fronts) == 0 {
		return
	}
	quoted := make([]string, len(g.frontList))
	for i, name := range g.frontList {
		// mihomo splits filters at backticks.
		quoted[i] = strings.ReplaceAll(regexp.QuoteMeta(name), "`", `\x60`)
	}
	exclude := "^(?:" + strings.Join(quoted, "|") + ")$"
	for _, raw := range listOf(g.config["proxy-groups"]) {
		group := asMap(raw)
		if group == nil {
			continue
		}
		for _, member := range stringsOf(group["proxies"]) {
			if g.fronts[member] {
				g.fail("策略组「%s」不能直接使用内部前置代理「%s」", valueText(group["name"]), member)
			}
		}
		if group["include-all"] != true && group["include-all-proxies"] != true && group["include-all-providers"] != true {
			continue
		}
		switch existing := text(group["exclude-filter"]); {
		case existing == "":
			group["exclude-filter"] = exclude
		case strings.Contains(existing, "`"):
			group["exclude-filter"] = existing + "`" + exclude
		default:
			group["exclude-filter"] = "(?:" + existing + ")|" + exclude
		}
	}
	for i, rule := range stringsOf(g.config["rules"]) {
		if target := policy.RuleTarget(rule); target != nil && g.fronts[*target] {
			g.fail("规则 #%d 不能以内部前置代理「%s」为目标", i+1, *target)
		}
	}
}

func providers(in map[string]catalog.Config, finalName func(string) string) catalog.Config {
	out := make(catalog.Config, len(in))
	for k, v := range in {
		if via := text(v["proxy"]); finalName(via) != via {
			v = copyMap(v)
			v["proxy"] = finalName(via)
		}
		out[k] = v
	}
	return out
}

// integer reads a whole number from YAML, JSON or text.
func integer(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	case json.Number:
		f, _ := n.Float64()
		return int64(f)
	}
	n, _ := strconv.ParseInt(text(v), 10, 64)
	return n
}

func (g *generation) groups(groups []catalog.Group, additions []catalog.Addition, names map[string]bool, stale map[int64]bool) []any {
	byGroup := map[string][]catalog.Addition{}
	orphaned := []catalog.Addition{}
	for _, a := range additions {
		if names[a.GroupName] {
			byGroup[a.GroupName] = append(byGroup[a.GroupName], a)
		} else {
			orphaned = append(orphaned, a)
		}
	}
	if len(orphaned) > 0 {
		i := slices.IndexFunc(groups, func(row catalog.Group) bool { return row.Spec["type"] == "select" })
		if i < 0 {
			g.warn(userLayer, "%d 个加入的节点所在的策略组已不存在，且没有可用的手选组", len(orphaned))
		} else {
			name := groups[i].Name
			byGroup[name] = append(byGroup[name], orphaned...)
			g.warn(userLayer, "%d 个加入的节点所在的策略组已不存在，暂时放进「%s」，请重新选择目标组", len(orphaned), name)
		}
	}
	// Whether a member exists, a group is empty or groups form a cycle is
	// mihomo's to decide when it checks the config (-t / bridge.Validate).
	out := []any{}
	for _, row := range groups {
		name := row.Name
		members := []string{}
		kind := text(row.Spec["type"])
		automatic := kind == "url-test" || kind == "fallback" || kind == "load-balance"
		// The group's own members go to mihomo as the source lists them,
		// repeats and a reference to itself included: mihomo accepts the
		// first and refuses the second in its check. Only what MimoX adds
		// is merged: an added member the group already holds is moved to
		// the head or left where it is, and the group itself is never
		// added to it.
		added, own := map[string]bool{}, map[string]bool{}
		// resolve reports false for a node the group leaves out; any other
		// member keeps its name, an empty one included.
		resolve := func(ref catalog.Member) (string, bool) {
			if ref.Node != nil {
				if automatic && stale[*ref.Node] {
					return "", false
				}
				if _, ok := g.out.NameByNodeID[*ref.Node]; !ok {
					g.warn(sourceLayer, "策略组「%s」引用的节点 #%d 已不存在，已跳过", name, *ref.Node)
					return "", false
				}
			}
			member, _ := g.memberName(ref)
			return member, true
		}
		addition := func(member string, ok bool) {
			switch {
			case !ok:
			case member == name:
				g.warn(userLayer, "加入「%s」的成员就是这个组本身，已跳过", name)
			case added[member] || own[member]:
			default:
				added[member] = true
				members = append(members, member)
			}
		}
		adds := byGroup[name]
		for _, a := range adds {
			if a.Head {
				addition(resolve(a.Member))
			}
		}
		for _, ref := range row.Members {
			if member, ok := resolve(ref); ok && !added[member] {
				own[member] = true
				members = append(members, member)
			}
		}
		for _, a := range adds {
			if !a.Head {
				addition(resolve(a.Member))
			}
		}
		spec := copyMap(row.Spec)
		delete(spec, "proxies")
		spec["name"], spec["type"] = name, row.Spec["type"]
		if len(members) > 0 {
			spec["proxies"] = members
		}
		out = append(out, spec)
	}
	return out
}

// memberName returns the runtime name of m, or "" for a deleted node, and
// a label that names m either way.
func (g *generation) memberName(m catalog.Member) (name, label string) {
	switch {
	case m.Node != nil:
		if n, ok := g.out.NameByNodeID[*m.Node]; ok {
			return n, n
		}
		return "", fmt.Sprintf("node #%d", *m.Node)
	case m.Group != nil:
		return *m.Group, *m.Group
	case m.Builtin != nil:
		return *m.Builtin, *m.Builtin
	default:
		return m.RuntimeProxy.Name, m.RuntimeProxy.Name
	}
}

func dynamicMembers(spec catalog.Config) bool {
	return len(listOf(spec["use"])) > 0 || spec["include-all"] == true || spec["include-all-proxies"] == true || spec["include-all-providers"] == true
}

// dropLostRules leaves out the user's own rules that name a group, node or
// rule set the final configuration does not have, with a warning: a rule for
// all profiles outlives a switch to one without its group, and a refresh can
// take a group away. The source's own rules are mihomo's to reject.
func (g *generation) dropLostRules() {
	if len(g.userRules) == 0 {
		return
	}
	targets := map[string]bool{"GLOBAL": true}
	for _, name := range slices.Concat(objectNames(g.config["proxies"]), objectNames(g.config["proxy-groups"])) {
		targets[name] = true
	}
	ruleSets := asMap(g.config["rule-providers"])
	rules := listOf(g.config["rules"])
	kept := []any{}
	for _, raw := range rules {
		if rule := text(raw); slices.Contains(g.userRules, rule) {
			if target := policy.RuleTarget(rule); target != nil && !targets[*target] && !policy.Builtin(*target) {
				g.warn(userLayer, "规则「%s」没有生效：这个配置里没有「%s」", rule, *target)
				continue
			}
			kind, rest, _ := strings.Cut(rule, ",")
			name, _, _ := strings.Cut(rest, ",")
			if name = strings.TrimSpace(name); strings.EqualFold(strings.TrimSpace(kind), "RULE-SET") && ruleSets[name] == nil {
				g.warn(userLayer, "规则「%s」没有生效：这个配置里没有规则集「%s」", rule, name)
				continue
			}
		}
		kept = append(kept, raw)
	}
	if len(kept) < len(rules) {
		g.config["rules"] = kept
	}
}

// checkRules warns of rules after MATCH.
func (g *generation) checkRules(rules []string, layer string) {
	if n := policy.Unreachable(rules); n > 0 {
		g.warn(layer, "MATCH 之后还有 %d 条规则，它们永远不会命中", n)
	}
}

// SelectorOptions returns the static member list for every select group in the
// compiled configuration. It never guesses a primary group or falls back to
// implicit groups or nodes.
func (r Result) SelectorOptions() map[string][]string { return r.groupOptions("select") }

func (r Result) groupOptions(types ...string) map[string][]string {
	options := map[string][]string{}
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		group := asMap(raw)
		name := text(group["name"])
		if name == "" || !slices.ContainsFunc(types, func(t string) bool { return strings.EqualFold(text(group["type"]), t) }) {
			continue
		}
		options[name] = stringsOf(group["proxies"])
	}
	return options
}

// PolicyGroup contains only names and group topology, never outbound specs.
// Offline, Current is only what is known before the engine runs, and
// CurrentSource says where it comes from:
//   - "saved": a saved Selector choice the engine will restore;
//   - "fixed": a saved pin on a URLTest or Fallback group;
//   - "native_default": no saved choice; a Selector starts on its first member;
//   - "auto_unknown": URLTest and Fallback pick by testing, so nothing is known;
//   - "provider_pending": a Selector whose members a provider loads at start;
//   - "none": LoadBalance spreads connections and has no single current member.
type PolicyGroup struct {
	Name          string   `json:"name"`
	Type          string   `json:"type"`
	Current       string   `json:"current"`
	CurrentSource string   `json:"currentSource"`
	Options       []string `json:"options"`
}

// Mihomo adds GLOBAL at startup unless the profile defines it: a Selector
// over DIRECT, REJECT, the profile's proxies and its groups. Provider
// proxies are never members (config.parseProxies), and mihomo refuses to
// select one there, so its saved choices are static members. Being no
// proxy-groups entry, it can never be the primary group.
func (r Result) globalMembers() []string {
	members := append([]string{"DIRECT", "REJECT"}, r.Nodes...)
	return append(members, r.Groups...)
}

// defaultGlobal makes the GLOBAL mihomo adds lead where the rules' own
// traffic goes while the user has chosen nothing there: to the primary
// group, or without one to the target of MATCH. Mihomo's default is its first
// member, DIRECT, so global mode would connect and proxy nothing.
func (r Result) defaultGlobal() {
	if _, chosen := r.Selections["GLOBAL"]; chosen || slices.Contains(r.Groups, "GLOBAL") {
		return
	}
	exit := r.ControlGroup()
	if exit == "" {
		exit = matchTarget(r.Rules)
	}
	if slices.Contains(r.Groups, exit) || slices.Contains(r.Nodes, exit) {
		r.Selections["GLOBAL"] = SelectionIntent{Member: exit}
	}
}

// PolicyGroups projects the compiled groups, including templates and borrowed
// groups. Dynamic providers may add members once the engine starts.
func (r Result) PolicyGroups() []PolicyGroup {
	var groups []PolicyGroup
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		group := asMap(raw)
		name, kind := text(group["name"]), text(group["type"])
		if name == "" {
			continue
		}
		switch strings.ToLower(kind) {
		case "select":
			kind = "Selector"
		case "url-test":
			kind = "URLTest"
		case "fallback":
			kind = "Fallback"
		case "load-balance":
			kind = "LoadBalance"
		}
		members := stringsOf(group["proxies"])
		saved, hasSaved := r.Selections[name]
		g := PolicyGroup{Name: name, Type: kind, Options: members, CurrentSource: "auto_unknown"}
		switch {
		case kind == "LoadBalance":
			g.CurrentSource = "none"
		case kind == "Selector" && hasSaved:
			g.Current, g.CurrentSource = saved.Member, "saved"
		case kind == "Selector" && len(members) > 0:
			g.Current, g.CurrentSource = members[0], "native_default"
		case kind == "Selector":
			g.CurrentSource = "provider_pending"
		case hasSaved && saved.Fixed:
			g.Current, g.CurrentSource = saved.Member, "fixed"
		}
		groups = append(groups, g)
	}
	return groups
}

// ProxySpec returns an individual compiled outbound for a local probe.
func (r Result) ProxySpec(name string) catalog.Config {
	for _, raw := range listOf(r.Config["proxies"]) {
		if m := asMap(raw); text(m["name"]) == name {
			return m
		}
	}
	return nil
}

func (g *generation) resolveSelections(selections map[string]catalog.Selection) {
	type groupMembers struct {
		static    []string
		dynamic   bool
		providers []string
	}
	groups := map[string]groupMembers{}
	all := slices.Sorted(maps.Keys(asMap(g.config["proxy-providers"])))
	for _, raw := range listOf(g.config["proxy-groups"]) {
		if group := asMap(raw); group != nil {
			groups[valueText(group["name"])] = groupMembers{stringsOf(group["proxies"]), dynamicMembers(group), groupProviders(group, all)}
		}
	}
	if _, custom := groups["GLOBAL"]; !custom {
		groups["GLOBAL"] = groupMembers{static: g.out.globalMembers()}
	}
	for _, group := range slices.Sorted(maps.Keys(selections)) {
		sel := selections[group]
		name, label := g.memberName(sel.Member)
		members, ok := groups[group]
		reason := ""
		switch {
		case !ok:
			reason = "group_missing"
		case name == "":
			reason = "node_deleted"
		case sel.Member.RuntimeProxy != nil && sel.Member.RuntimeProxy.Group != group:
			reason = "member_missing"
		case sel.Member.RuntimeProxy != nil && sel.Member.RuntimeProxy.Provider != "" &&
			!slices.Contains(members.providers, sel.Member.RuntimeProxy.Provider):
			// A proxy of the same name from another provider is another node.
			reason = "provider_changed"
		case !members.dynamic && !slices.Contains(members.static, name):
			reason = "member_missing"
		}
		if reason != "" {
			g.out.StaleSelections = append(g.out.StaleSelections, StaleSelection{Group: group, Member: label, Fixed: sel.Fixed, Reason: reason})
			continue
		}
		intent := SelectionIntent{Member: name, Fixed: sel.Fixed}
		if ref := sel.Member.RuntimeProxy; ref != nil {
			intent.Runtime, intent.Provider = true, ref.Provider
		}
		g.out.Selections[group] = intent
	}
}

func applyManaged(cfg catalog.Config, m ManagedSettings, plugin catalog.Config) catalog.Config {
	out := withoutManaged(cfg)
	out["mixed-port"], out["allow-lan"], out["ipv6"], out["mode"] = m.MixedPort, m.AllowLan, m.IPv6, m.Mode
	if m.AllowLan {
		out["bind-address"] = "*"
		if m.LanUser != nil {
			out["authentication"] = []any{*m.LanUser + ":" + deref(m.LanPassword)}
		}
	}
	for _, key := range []string{"port", "socks-port"} {
		switch v := m.Advanced[key].(type) {
		case int, int64:
			out[key] = v
		case json.Number:
			if _, err := v.Int64(); err == nil {
				out[key] = v
			}
		}
	}
	profile := catalog.Config{"store-fake-ip": true}
	for k, v := range asMap(m.Advanced["profile"]) {
		if !strings.EqualFold(k, "store-selected") {
			profile[k] = v
		}
	}
	profile["store-selected"] = false
	out["profile"] = profile
	prev := asMap(cfg["tun"])
	tun := copyMap(asMap(m.Advanced["tun"]))
	tun["enable"] = false
	for key, v := range (catalog.Config{"stack": m.TunStack, "mtu": m.TunMtu, "dns-hijack": []any{"any:53", "tcp://any:53"}}) {
		if prev[key] != nil {
			v = prev[key]
		}
		tun[key] = v
	}
	out["tun"] = tun
	if plugin != nil {
		out[xrayKey] = plugin
	}
	return out
}

func withoutManaged(cfg catalog.Config) catalog.Config {
	out := make(catalog.Config, len(cfg))
	for k, v := range cfg {
		if name := strings.ToLower(k); !slices.Contains(managedKeys, name) && !strings.HasPrefix(name, reservedPrefix) {
			out[k] = v
		}
	}
	return out
}

// hopping names how often a Hysteria2 outbound changes port: without it Xray
// exits on the first connection. 30 seconds is mihomo's default.
func hopping(outbound catalog.Config) catalog.Config {
	stream := asMap(outbound["streamSettings"])
	hop := asMap(asMap(asMap(stream["finalmask"])["quicParams"])["udpHop"])
	if hop == nil || hop["interval"] != nil {
		return outbound
	}
	return mergeMaps(outbound, catalog.Config{"streamSettings": catalog.Config{"finalmask": catalog.Config{"quicParams": catalog.Config{"udpHop": catalog.Config{"interval": 30}}}}})
}

func copyMap(cfg catalog.Config) catalog.Config {
	out := make(catalog.Config, len(cfg))
	for k, v := range cfg {
		out[k] = v
	}
	return out
}

func mergeMaps(base, over catalog.Config) catalog.Config {
	out := copyMap(base)
	for k, v := range over {
		before, after := asMap(out[k]), asMap(v)
		if before != nil && after != nil {
			v = mergeMaps(before, after)
		}
		out[k] = v
	}
	return out
}

func asMap(v any) catalog.Config { m, _ := v.(catalog.Config); return m }

func listOf(v any) []any {
	switch l := v.(type) {
	case []any:
		return l
	case []string:
		if l == nil {
			return nil
		}
		out := make([]any, len(l))
		for i, v := range l {
			out[i] = v
		}
		return out
	case []catalog.Config:
		if l == nil {
			return nil
		}
		out := make([]any, len(l))
		for i, v := range l {
			out[i] = v
		}
		return out
	}
	return nil
}

func objectNames(v any) []string {
	out := []string{}
	for _, raw := range listOf(v) {
		if m := asMap(raw); m != nil {
			out = append(out, valueText(m["name"]))
		}
	}
	return out
}

func stringsOf(v any) []string {
	out := []string{}
	for _, x := range listOf(v) {
		out = append(out, valueText(x))
	}
	return out
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return valueText(v)
}

// valueText is a config value as the name or rule it stands for.
func valueText(v any) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(v)
}
