package compiler

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

var managedKeys = strings.Fields("external-controller external-controller-tls external-controller-unix external-controller-pipe external-controller-cors external-ui external-ui-url external-ui-name external-doh-server secret port socks-port redir-port tproxy-port mixed-port listeners tunnels allow-lan bind-address authentication skip-auth-prefixes lan-allowed-ips lan-disallowed-ips tun profile ipv6 mode " + xrayKey + " " + selectKey)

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
}

func (g *generation) warn(layer, format string, values ...any) {
	g.out.Warnings = append(g.out.Warnings, catalog.Issue{Layer: layer, Message: fmt.Sprintf(format, values...)})
}

func (g *generation) fail(format string, values ...any) {
	g.errors = append(g.errors, fmt.Sprintf(format, values...))
}

func (g *generation) generate(in input, endpoints map[int64]XrayEndpoint) {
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
			ep := XrayEndpoint{20000 + len(g.xray), "check", "check"}
			if endpoints != nil {
				var ok bool
				ep, ok = endpoints[node.id]
				if !ok {
					g.fail("Xray 节点「%s」没有分配本地端口", name)
					continue
				}
			}
			n := len(inbounds) + 1
			g.xray = append(g.xray, PlanNode{ID: node.id, Name: name})
			inTag, outTag := fmt.Sprintf("in-%d", n), fmt.Sprintf("out-%d", n)
			udp := node.spec["udp"] != false
			proxies = append(proxies, catalog.Config{"name": name, "type": "socks5", "server": "127.0.0.1", "port": ep.Port, "username": ep.User, "password": ep.Pass, "udp": udp})
			inbounds = append(inbounds, catalog.Config{"tag": inTag, "listen": "127.0.0.1", "port": ep.Port, "protocol": "socks", "settings": catalog.Config{
				"auth": "password", "udp": udp, "ip": "127.0.0.1", "accounts": []any{catalog.Config{"user": ep.User, "pass": ep.Pass}},
			}})
			outbound := copyMap(node.xray)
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
			if mtu(spec["mtu"]) <= 0 {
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
	for _, p := range proxies {
		spec := asMap(p)
		dp := strings.TrimSpace(text(spec["dialer-proxy"]))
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
	rules := policy.AppendRules(append(append([]string{}, in.layers.PrependRules...), in.layers.Rules...), in.layers.AppendRules)
	targets := map[string]bool{}
	for n := range names {
		targets[n] = true
	}
	for _, n := range g.out.NameByNodeID {
		targets[n] = true
	}
	g.checkRules(rules, targets, staticLayer)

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
		cfg["proxy-providers"] = providers(in.layers.ProxyProviders)
	}
	if len(in.layers.RuleProviders) > 0 {
		cfg["rule-providers"] = providers(in.layers.RuleProviders)
	}
	g.config = mergeMaps(cfg, withoutManaged(m.Advanced))
	injectChainedDNS(g.config, proxies, resolved)
	hardenRespectRulesDNS(g.config)
	if m.AllowLan && m.LanUser == nil {
		g.fail("允许局域网连接时必须设置认证（SPEC F-SET-1）")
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
				g.fail("策略组「%s」不能直接使用内部前置代理「%s」", dartString(group["name"]), member)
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

func providers(in map[string]catalog.Config) catalog.Config {
	out := make(catalog.Config, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func mtu(v any) int64 {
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
			g.out.OrphanedAdditionIDs = append(g.out.OrphanedAdditionIDs, a.ID)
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
	out := []any{}
	order := []string{}
	edges := map[string][]string{}
	for _, row := range groups {
		name := row.Name
		order = append(order, name)
		edges[name] = nil
		members := []string{}
		for _, m := range row.Members {
			if m.Group != nil {
				edges[name] = append(edges[name], *m.Group)
			}
		}
		kind := text(row.Spec["type"])
		automatic := kind == "url-test" || kind == "fallback" || kind == "load-balance"
		seen := map[string]bool{}
		add := func(ref catalog.Member) {
			if ref.Node != nil {
				if automatic && stale[*ref.Node] {
					return
				}
				if _, ok := g.out.NameByNodeID[*ref.Node]; !ok {
					g.warn(sourceLayer, "策略组「%s」引用的节点 #%d 已不存在，已跳过", name, *ref.Node)
					return
				}
			}
			member := g.memberName(ref)
			if member == nil {
				return
			}
			if ref.Group != nil && !names[*member] {
				g.fail("策略组「%s」引用了不存在的策略组「%s」", name, *member)
				return
			}
			if *member != name && !seen[*member] {
				seen[*member] = true
				members = append(members, *member)
			}
		}
		adds := byGroup[name]
		for _, a := range adds {
			if a.Head {
				add(a.Member)
			}
		}
		for _, ref := range row.Members {
			add(ref)
		}
		for _, a := range adds {
			if !a.Head {
				add(a.Member)
			}
		}
		if len(members) == 0 && !dynamicMembers(row.Spec) {
			g.fail("策略组「%s」为空", name)
		}
		spec := copyMap(row.Spec)
		delete(spec, "proxies")
		spec["name"], spec["type"] = name, row.Spec["type"]
		if len(members) > 0 {
			spec["proxies"] = members
		}
		out = append(out, spec)
	}
	g.checkCycles(order, edges)
	return out
}

func (g *generation) memberName(m catalog.Member) *string {
	if m.Node != nil {
		if n, ok := g.out.NameByNodeID[*m.Node]; ok {
			return &n
		}
		return nil
	}
	if m.Group != nil {
		return m.Group
	}
	return m.Builtin
}

func dynamicMembers(spec catalog.Config) bool {
	return len(listOf(spec["use"])) > 0 || spec["include-all"] == true || spec["include-all-proxies"] == true || spec["include-all-providers"] == true
}

func (g *generation) checkCycles(order []string, edges map[string][]string) {
	state := map[string]int{}
	var visit func(string, []string) bool
	visit = func(n string, path []string) bool {
		switch state[n] {
		case 2:
			return false
		case 1:
			g.fail("策略组循环引用：%s", strings.Join(append(path, n), " → "))
			return true
		}
		state[n] = 1
		for _, next := range edges[n] {
			if visit(next, append(path, n)) {
				return true
			}
		}
		state[n] = 2
		return false
	}
	for _, n := range order {
		if visit(n, nil) {
			return
		}
	}
}

func (g *generation) checkRules(rules []string, targets map[string]bool, layer string) {
	terminal := -1
	for i, rule := range rules {
		target := policy.RuleTarget(rule)
		if target != nil && !policy.Builtin(*target) && !targets[*target] {
			g.fail("规则 #%d「%s」的目标「%s」不存在", i+1, rule, *target)
		}
		if terminal < 0 && policy.Terminal(rule) {
			terminal = i
			g.out.MatchTarget = target
		}
	}
	if terminal >= 0 && terminal < len(rules)-1 {
		g.warn(layer, "MATCH 之后还有 %d 条规则，它们永远不会命中", len(rules)-terminal-1)
	}
}

// Selectors preserves configuration order for the default exit. The
// synthetic GLOBAL selector starts on DIRECT unless explicitly directed.
func (r Result) Selectors() (map[string][]string, string) {
	options := map[string][]string{}
	target := ""
	customGlobal := false
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		group := asMap(raw)
		name := text(group["name"])
		if name == "GLOBAL" {
			customGlobal = true
		}
		if !strings.EqualFold(text(group["type"]), "select") {
			continue
		}
		options[name] = stringsOf(group["proxies"])
		if target == "" || r.MatchTarget != nil && *r.MatchTarget == name {
			target = name
		}
	}
	if customGlobal {
		return options, ""
	}
	// If the MATCH group (e.g. "🐟 漏网之鱼") delegates by default to a shared
	// master selector (e.g. "♻️ 手动切换" / "🚀 节点选择") referenced by other
	// groups, treat that master selector as the primary exit group so switching
	// nodes on the home page updates all service groups together.
	if target != "" {
		inDegree := map[string]int{}
		for name, members := range options {
			for _, m := range members {
				if m != name {
					if _, isSelect := options[m]; isSelect {
						inDegree[m]++
					}
				}
			}
		}
		seen := map[string]bool{target: true}
		for {
			next := ""
			for _, m := range options[target] {
				if policy.Builtin(m) {
					continue
				}
				if _, isSelect := options[m]; isSelect && inDegree[m] >= 2 && !seen[m] {
					next = m
				}
				break
			}
			if next == "" {
				break
			}
			seen[next] = true
			target = next
		}
	}
	if target == "" && len(r.Groups) > 0 {
		target = r.Groups[0]
	}
	if target == "" && len(r.Nodes) > 0 {
		target = r.Nodes[0]
	}
	return options, target
}

// PolicyGroup contains only names and group topology, never outbound specs.
type PolicyGroup struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Current string   `json:"current"`
	Options []string `json:"options"`
}

// Mihomo adds GLOBAL at startup unless the profile defines it.
func (r Result) globalMembers() []string {
	members := append([]string{"DIRECT", "REJECT"}, r.Nodes...)
	return append(members, r.Groups...)
}

// PolicyGroups projects the compiled groups, including templates and borrowed
// groups. Dynamic providers may add members once the engine starts.
func (r Result) PolicyGroups(choices map[string]string) []PolicyGroup {
	var groups []PolicyGroup
	for _, raw := range listOf(r.Config["proxy-groups"]) {
		group := asMap(raw)
		name, kind := text(group["name"]), text(group["type"])
		if name == "" {
			continue
		}
		if kind == "select" {
			kind = "Selector"
		}
		members := stringsOf(group["proxies"])
		current := choices[name]
		if len(members) > 0 && !slices.Contains(members, current) {
			current = members[0]
		}
		groups = append(groups, PolicyGroup{name, kind, current, members})
	}
	if _, target := r.Selectors(); target != "" {
		if saved := choices["GLOBAL"]; saved != "" {
			target = saved
		}
		groups = append(groups, PolicyGroup{"GLOBAL", "Selector", target, r.globalMembers()})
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
	members := map[string][]string{}
	for _, raw := range listOf(g.config["proxy-groups"]) {
		if group := asMap(raw); group != nil {
			if values := listOf(group["proxies"]); values != nil {
				members[dartString(group["name"])] = stringsOf(values)
			} else {
				members[dartString(group["name"])] = nil
			}
		}
	}
	if _, custom := members["GLOBAL"]; !custom {
		members["GLOBAL"] = g.out.globalMembers()
	}
	for group, sel := range selections {
		names, ok := members[group]
		if !ok {
			continue
		}
		if name := g.memberName(sel.Member); name != nil && (names == nil || slices.Contains(names, *name)) {
			g.out.Selections[group] = *name
			if sel.Fixed {
				g.out.FixedSelections[group] = *name
			}
		}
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
	profile := catalog.Config{"store-selected": true, "store-fake-ip": true}
	for k, v := range asMap(m.Advanced["profile"]) {
		profile[k] = v
	}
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
		if !slices.Contains(managedKeys, strings.ToLower(k)) {
			out[k] = v
		}
	}
	return out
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
			out = append(out, dartString(m["name"]))
		}
	}
	return out
}

func stringsOf(v any) []string {
	out := []string{}
	for _, x := range listOf(v) {
		out = append(out, dartString(x))
	}
	return out
}

func text(v any) string {
	if v == nil {
		return ""
	}
	return dartString(v)
}
func dartString(v any) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprint(v)
}
