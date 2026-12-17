package compiler

import (
	"fmt"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/policy"
)

// Chain DNS statuses, one per entry of Result.ChainDNS.
const (
	ChainDNSGenerated     = "generated"
	ChainDNSInvalid       = "invalid"
	ChainDNSCovered       = "covered"
	ChainDNSConflict      = "conflict"
	ChainDNSCycle         = "cycle"
	ChainDNSFrontUnlisted = "front_unlisted"
	ChainDNSUnanalyzable  = "unanalyzable"
	ChainDNSDisabled      = "dns_disabled"
	ChainDNSNoProxyServer = "no_proxy_server_nameserver"
	ChainDNSOpaquePolicy  = "opaque_policy"
	ChainDNSNoDomains     = "no_domains"
	ChainDNSFrontNotProxy = "front_not_proxy"
)

var chainDNSLabels = map[string]string{
	ChainDNSInvalid: "设置不合格", ChainDNSCovered: "已有策略覆盖", ChainDNSConflict: "冲突", ChainDNSCycle: "死锁或成环",
	ChainDNSFrontUnlisted: "前置无法列全", ChainDNSUnanalyzable: "依赖无法静态分析", ChainDNSDisabled: "DNS 关闭",
	ChainDNSNoProxyServer: "缺 proxy-server-nameserver", ChainDNSOpaquePolicy: "无法判断已有策略",
	ChainDNSFrontNotProxy: "前置不是代理",
}

// ChainDNSEntry is what the compiler did with one landing domain, or with
// one node whose setting produced no domain. Affected lists the other
// proxies whose servers the policy also resolves, Providers the proxy
// providers whose nodes it may reach, Notes what was left uncovered.
type ChainDNSEntry struct {
	Domain      string   `json:"domain"`
	Front       string   `json:"front"`
	Nameservers []string `json:"nameservers"`
	Nodes       []string `json:"nodes"`
	Affected    []string `json:"affected"`
	Providers   []string `json:"providers"`
	Notes       []string `json:"notes"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason"`
}

// defaultChainDNSNameservers are the upstreams of a setting that lists
// none. Their certificates carry the IP, so they verify as written.
var defaultChainDNSNameservers = []any{
	catalog.Config{"url": "https://1.1.1.1/dns-query"},
	catalog.Config{"url": "https://8.8.8.8/dns-query"},
}

// chainDNSProtocols are the proxy types whose only lookups are the names
// proxyDependencies lists; any other type cannot be analyzed.
var chainDNSProtocols = map[string]bool{
	"ss": true, "ssr": true, "vmess": true, "vless": true, "trojan": true, "hysteria": true, "hysteria2": true, "tuic": true,
	"wireguard": true, "socks5": true, "http": true, "snell": true, "anytls": true, "mieru": true, "ssh": true,
}

// dynamicGroupFields change a group's members at run time.
var dynamicGroupFields = []string{"use", "include-all", "include-all-proxies", "include-all-providers", "filter", "exclude-filter", "exclude-type"}

type dependencies struct {
	domains []string
	// unknown says why some lookups cannot be listed, sorted.
	unknown []string
}

// proxyDependencies lists the names Mihomo resolves for a proxy's own
// connections, or why it cannot: only known protocols and known fields
// count, a nested server or ech-opts anywhere else fails the analysis.
func proxyDependencies(p catalog.Config) dependencies {
	var d dependencies
	proto := text(p["type"])
	switch {
	case proto == "direct" || proto == "reject" || proto == "dns":
		return d
	case !chainDNSProtocols[proto]:
		d.unknown = []string{"协议 " + proto}
		return d
	}
	add := func(raw any) {
		switch h, valid := lookupHost(raw); {
		case h == "" || slices.Contains(d.domains, h):
		case !valid:
			d.unknown = append(d.unknown, "地址「"+h+"」不是可写进策略的域名")
		default:
			d.domains = append(d.domains, h)
		}
	}
	echAt := func(path string, opts any) {
		if dynamicECH(opts) {
			d.unknown = append(d.unknown, "动态 ECH（"+path+"）")
		}
	}
	// used are the paths read here; unused the subtrees Mihomo ignores.
	used := map[string]bool{"server": true, "ech-opts": true}
	var unused []string
	add(p["server"])
	echAt("ech-opts", p["ech-opts"])
	switch proto {
	case "wireguard":
		used["peers.*.server"] = true
		for _, peer := range listOf(p["peers"]) {
			add(asMap(peer)["server"])
		}
	case "ss":
		if plugin := text(p["plugin"]); plugin == "v2ray-plugin" || plugin == "gost-plugin" {
			used["plugin-opts.ech-opts"] = true
			if opts := asMap(p["plugin-opts"]); !off(opts["tls"]) {
				echAt("plugin-opts.ech-opts", opts["ech-opts"])
			}
		}
	case "vless":
		const ds = "xhttp-opts.download-settings"
		if text(p["network"]) != "xhttp" {
			unused = append(unused, ds)
			break
		}
		used[ds+".server"], used[ds+".ech-opts"] = true, true
		download := asMap(asMap(p["xhttp-opts"])["download-settings"])
		add(download["server"])
		tls := p["tls"]
		if v, set := download["tls"]; set && v != nil {
			tls = v
		}
		if !off(tls) {
			echAt(ds+".ech-opts", download["ech-opts"])
		}
	case "hysteria2":
		if realm, set := p["realm-opts"]; set && realm != nil {
			if opts, ok := realm.(catalog.Config); !ok || !off(opts["enable"]) {
				d.unknown = append(d.unknown, "Hysteria2 Realm")
			}
		}
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		for _, prefix := range unused {
			if path == prefix || strings.HasPrefix(path, prefix+".") {
				return
			}
		}
		switch v := v.(type) {
		case catalog.Config:
			for key, item := range v {
				sub := key
				if path != "" {
					sub = path + "." + key
				}
				if (key == "server" || key == "ech-opts") && !used[sub] {
					d.unknown = append(d.unknown, "未列出的嵌套字段 "+sub)
				}
				walk(sub, item)
			}
		case []any:
			for _, item := range v {
				walk(path+".*", item)
			}
		}
	}
	walk("", p)
	sort.Strings(d.unknown)
	return d
}

// dynamicECH is an ech-opts that is on without a static config, so
// Mihomo looks the config up by name; one it cannot read counts too.
func dynamicECH(v any) bool {
	if v == nil {
		return false
	}
	opts, ok := v.(catalog.Config)
	if !ok {
		return true
	}
	if off(opts["enable"]) {
		return false
	}
	config, isText := opts["config"].(string)
	return !isText || strings.TrimSpace(config) == ""
}

// off is a switch that is clearly not on: absent, false, zero or empty.
// Anything else counts as on, so an odd value is never read as off.
func off(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		s := strings.TrimSpace(strings.ToLower(v))
		return s == "" || s == "false" || s == "0"
	case int64:
		return v == 0
	case int:
		return v == 0
	case float64:
		return v == 0
	case []any:
		return len(v) == 0
	}
	return false
}

// lookupHost names the server Mihomo resolves for raw, or "" when it needs
// no lookup here: an IP as netip.ParseAddr reads the server as written
// (Mihomo's own test, so 001.002.003.004 and 1.2.3.4. are names), a single
// label or a local suffix. The name drops a final dot, as Mihomo's query
// does. valid says a policy key is written for it: labels of a-z, 0-9 and
// "-", none empty. Mihomo's domain trie also takes other characters such as
// "_"; MimoX does not generate for those and reports them instead.
func lookupHost(raw any) (host string, valid bool) {
	s, ok := raw.(string)
	if !ok {
		return "", false
	}
	h := strings.ToLower(strings.TrimSpace(s))
	if strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]") {
		h = h[1 : len(h)-1]
	}
	if _, err := netip.ParseAddr(h); err == nil {
		return "", false
	}
	if h = strings.TrimSuffix(h, "."); !strings.Contains(h, ".") {
		return "", false
	}
	for _, suffix := range []string{".local", ".lan", ".localdomain", ".home.arpa"} {
		if strings.HasSuffix(h, suffix) {
			return "", false
		}
	}
	return h, domainChars.MatchString(h) && !slices.Contains(strings.Split(h, "."), "")
}

// blocked is why a domain's policy is not generated.
type blocked struct{ status, reason string }

// dnsVertex is a name to resolve: a proxy server or a DNS upstream host.
type dnsVertex struct {
	upstream bool
	name     string
}

func (v dnsVertex) String() string {
	if v.upstream {
		return "上游 " + v.name
	}
	return v.name
}

type dnsEdge struct {
	to  dnsVertex
	via string
}

// chainDNSScan holds the final configuration as the dependency graph
// reads it.
type chainDNSScan struct {
	proxies, groups map[string]catalog.Config
	deps            map[string]dependencies
	policy          catalog.Config
	serverNS, defNS []string
	// pending are the domains still to be generated, with their upstreams.
	pending map[string][]string
}

func (c *chainDNSScan) dependencies(name string) dependencies {
	d, ok := c.deps[name]
	if !ok {
		d = proxyDependencies(c.proxies[name])
		c.deps[name] = d
	}
	return d
}

// closure lists the proxies a dial through front may use, sorted, or why
// they cannot be listed.
func (c *chainDNSScan) closure(front string) ([]string, *blocked) {
	var out, path []string
	done := map[string]bool{}
	var walk func(name string) *blocked
	walk = func(name string) *blocked {
		if policy.Builtin(name) || done[name] {
			return nil
		}
		if slices.Contains(path, name) {
			return &blocked{ChainDNSCycle, fmt.Sprintf("前置「%s」引用成环：%s → %s", front, strings.Join(path, " → "), name)}
		}
		path = append(path, name)
		defer func() { path, done[name] = path[:len(path)-1], true }()
		if p, ok := c.proxies[name]; ok {
			if !slices.Contains(out, name) {
				out = append(out, name)
			}
			if dp := strings.TrimSpace(text(p["dialer-proxy"])); dp != "" {
				return walk(dp)
			}
			return nil
		}
		group, ok := c.groups[name]
		if !ok {
			return &blocked{ChainDNSUnanalyzable, fmt.Sprintf("前置「%s」引用的「%s」不在配置里", front, name)}
		}
		for _, field := range dynamicGroupFields {
			if !off(group[field]) {
				return &blocked{ChainDNSFrontUnlisted, fmt.Sprintf("前置「%s」的成员无法完整列出（组「%s」带 %s），不能排除解析死锁", front, name, field)}
			}
		}
		for _, member := range stringsOf(group["proxies"]) {
			if b := walk(member); b != nil {
				return b
			}
		}
		return nil
	}
	b := walk(front)
	sort.Strings(out)
	return out, b
}

// proxyEdges are the server names a dial through front needs resolved.
func (c *chainDNSScan) proxyEdges(front string) ([]dnsEdge, *blocked) {
	members, b := c.closure(front)
	if b != nil {
		return nil, b
	}
	var edges []dnsEdge
	for _, member := range members {
		d := c.dependencies(member)
		if len(d.unknown) > 0 {
			return nil, &blocked{ChainDNSUnanalyzable, fmt.Sprintf("前置「%s」经由节点 %s（%s），它要解析的域名无法静态列出", front, member, strings.Join(d.unknown, "、"))}
		}
		for _, domain := range d.domains {
			edges = append(edges, dnsEdge{dnsVertex{name: domain}, "节点 " + member})
		}
	}
	return edges, nil
}

// upstreamEdges are the names querying one DNS upstream needs resolved.
// Only the forms whose path is known are read.
func (c *chainDNSScan) upstreamEdges(server string) ([]dnsEdge, *blocked) {
	s := strings.TrimSpace(server)
	if s == "system" {
		return nil, nil
	}
	if _, err := netip.ParseAddr(s); err == nil || !strings.Contains(s, "://") {
		s = "udp://" + s
	}
	u, err := url.Parse(s)
	unknown := &blocked{ChainDNSUnanalyzable, fmt.Sprintf("DNS 上游「%s」的写法无法静态判断", server)}
	if err != nil {
		return nil, unknown
	}
	switch u.Scheme {
	case "system", "dhcp", "rcode":
		return nil, nil
	case "udp", "tcp", "tls", "https", "quic":
	default:
		return nil, unknown
	}
	var edges []dnsEdge
	if host := u.Hostname(); host != "" {
		if _, err := netip.ParseAddr(host); err != nil {
			edges = append(edges, dnsEdge{dnsVertex{upstream: true, name: strings.ToLower(host)}, "上游 " + server})
		}
	}
	for _, part := range strings.Split(u.Fragment, "&") {
		if part == "" || strings.Contains(part, "=") || policy.Builtin(part) {
			continue
		}
		if part == "RULES" {
			return nil, &blocked{ChainDNSUnanalyzable, fmt.Sprintf("DNS 上游「%s」经 #RULES，走哪个代理由分流规则决定", server)}
		}
		more, b := c.proxyEdges(part)
		if b != nil {
			return nil, b
		}
		edges = append(edges, more...)
	}
	return edges, nil
}

// resolver lists the upstreams that may resolve v: every policy key that
// matches a server name, pending ones included, else
// proxy-server-nameserver; default-nameserver for an upstream host.
func (c *chainDNSScan) resolver(v dnsVertex) []string {
	if v.upstream {
		return c.defNS
	}
	servers := slices.Clone(c.pending[v.name])
	_, _, matching := classifyDNSPolicy(c.policy, v.name)
	for _, key := range matching {
		servers = append(servers, upstreamList(c.policy[key])...)
	}
	if len(servers) == 0 {
		return c.serverNS
	}
	return servers
}

// check walks everything resolving domain may need and reports the first
// path that comes back to a name on the way, or that cannot be followed.
func (c *chainDNSScan) check(domain string) *blocked {
	state := map[dnsVertex]int{}
	var path []string
	var visit func(v dnsVertex, via string) *blocked
	visit = func(v dnsVertex, via string) *blocked {
		step := v.String()
		if via != "" {
			step = "（" + via + "）" + step
		}
		switch state[v] {
		case 1:
			return &blocked{ChainDNSCycle, "解析依赖成环：" + strings.Join(append(path, step), " → ")}
		case 2:
			return nil
		}
		state[v] = 1
		path = append(path, step)
		for _, server := range c.resolver(v) {
			edges, b := c.upstreamEdges(server)
			if b != nil {
				return b
			}
			for _, e := range edges {
				if b := visit(e.to, e.via); b != nil {
					return b
				}
			}
		}
		path = path[:len(path)-1]
		state[v] = 2
		return nil
	}
	return visit(dnsVertex{name: domain}, "")
}

// upstreamList reads a nameserver list as Mihomo does: one string or a
// list of them. Blank entries are dropped.
func upstreamList(v any) []string {
	list := listOf(v)
	if s, ok := v.(string); ok {
		list = []any{s}
	}
	var out []string
	for _, item := range list {
		if s := strings.TrimSpace(text(item)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// chainUpstreams compiles a checked setting's upstreams through front.
func chainUpstreams(setting catalog.Config, front string) []string {
	list := listOf(setting["nameservers"])
	if len(list) == 0 {
		list = defaultChainDNSNameservers
	}
	out := make([]string, 0, len(list))
	for _, raw := range list {
		ns := asMap(raw)
		s := text(ns["url"]) + "#" + uriComponent(front)
		if name := text(ns["tls-name"]); name != "" {
			s += "&name-cert-verify=" + name
		}
		out = append(out, s)
	}
	return out
}

type chainDNSUse struct {
	node, front string
	upstreams   []string
}

// chainDNS turns the chain DNS settings left in the final configuration
// into proxy-server-nameserver-policy entries (design: chain-dns-design.md
// section 4), records every outcome in Result.ChainDNS and then removes
// the setting from every proxy. It adds keys only; a domain is skipped
// whenever its policy could be wrong or unreachable.
func (g *generation) chainDNS() {
	proxies := listOf(g.config["proxies"])
	defer func() {
		if len(proxies) == 0 {
			return
		}
		out := make([]any, len(proxies))
		for i, raw := range proxies {
			if p := asMap(raw); p != nil {
				raw = catalog.WithoutChainDNS(p)
			}
			out[i] = raw
		}
		g.config["proxies"] = out
	}()
	scan := &chainDNSScan{proxies: map[string]catalog.Config{}, groups: map[string]catalog.Config{}, deps: map[string]dependencies{}}
	var order []string
	for _, raw := range proxies {
		if p := asMap(raw); p != nil {
			scan.proxies[text(p["name"])] = p
			order = append(order, text(p["name"]))
		}
	}
	for _, raw := range listOf(g.config["proxy-groups"]) {
		if group := asMap(raw); group != nil {
			scan.groups[text(group["name"])] = group
		}
	}
	entries := []ChainDNSEntry{}
	report := func(e ChainDNSEntry) {
		for _, list := range []*[]string{&e.Nameservers, &e.Nodes, &e.Affected, &e.Providers, &e.Notes} {
			if *list == nil {
				*list = []string{}
			}
		}
		entries = append(entries, e)
		if label, ok := chainDNSLabels[e.Status]; ok {
			subject := e.Domain
			if subject == "" {
				subject = "节点 " + strings.Join(e.Nodes, "、")
			}
			g.warn(managedLayerName, "链式 DNS：%s 未生成（%s）：%s", subject, label, e.Reason)
		}
	}
	defer func() { g.out.ChainDNS = entries }()

	uses := map[string][]chainDNSUse{}
	notes := map[string][]string{}
	for _, name := range order {
		p := scan.proxies[name]
		raw, present := p[catalog.ChainDNSKey]
		if !present {
			continue
		}
		if err := catalog.CheckChainDNS(raw); err != nil {
			report(ChainDNSEntry{Nodes: []string{name}, Status: ChainDNSInvalid, Reason: fmt.Sprintf("节点 %s 的 %s 不合格：%v", name, catalog.ChainDNSKey, err)})
			continue
		}
		setting := asMap(raw)
		front := strings.TrimSpace(text(p["dialer-proxy"]))
		if setting["enabled"] != true {
			continue
		}
		e := ChainDNSEntry{Front: front, Nodes: []string{name}}
		if front == "" || policy.Builtin(front) {
			// On, but nothing to resolve through: say so rather than drop it.
			e.Status, e.Reason = ChainDNSFrontNotProxy, "没有前置代理"
			if front != "" {
				e.Reason = fmt.Sprintf("前置「%s」是内置出口，不是代理", front)
			}
			report(e)
			continue
		}
		_, isProxy := scan.proxies[front]
		_, isGroup := scan.groups[front]
		switch {
		case front == name:
			e.Status, e.Reason = ChainDNSCycle, "前置是节点自己"
		case strings.ContainsAny(front, "&=#\r\n"):
			e.Status, e.Reason = ChainDNSInvalid, fmt.Sprintf("前置名「%s」含 &、=、# 或换行，无法写进 DNS 上游", front)
		case !isProxy && !isGroup:
			e.Status, e.Reason = ChainDNSFrontUnlisted, fmt.Sprintf("前置「%s」不在配置里", front)
		}
		if e.Status != "" {
			report(e)
			continue
		}
		d := scan.dependencies(name)
		var own []string
		for _, why := range d.unknown {
			own = append(own, fmt.Sprintf("节点 %s 的%s查询未覆盖", name, why))
		}
		if len(d.domains) == 0 {
			e.Status, e.Reason, e.Notes = ChainDNSNoDomains, "落地地址都是 IP，无需解析", own
			if len(own) > 0 {
				e.Status, e.Reason, e.Notes = ChainDNSUnanalyzable, strings.Join(own, "；"), nil
			}
			report(e)
			continue
		}
		use := chainDNSUse{name, front, chainUpstreams(setting, front)}
		for _, domain := range d.domains {
			uses[domain] = append(uses[domain], use)
			notes[domain] = append(notes[domain], own...)
		}
	}
	if len(uses) == 0 {
		return
	}

	domains := make([]string, 0, len(uses))
	for domain := range uses {
		domains = append(domains, domain)
	}
	sort.Strings(domains)
	candidates := map[string]*ChainDNSEntry{}
	var candidateOrder []string
	dns := asMap(g.config["dns"])
	policyRaw, hasPolicy := dns["proxy-server-nameserver-policy"]
	existing := asMap(policyRaw)
	for _, domain := range domains {
		list := uses[domain]
		e := &ChainDNSEntry{Domain: domain, Front: list[0].front, Nameservers: list[0].upstreams, Notes: notes[domain]}
		var detail []string
		for _, use := range list {
			e.Nodes = append(e.Nodes, use.node)
			detail = append(detail, fmt.Sprintf("节点 %s：前置 %s，上游 %s", use.node, use.front, strings.Join(use.upstreams, " ")))
			if use.front != e.Front || !slices.Equal(use.upstreams, e.Nameservers) {
				e.Status = ChainDNSConflict
			}
		}
		switch {
		case e.Status == ChainDNSConflict:
			e.Front, e.Nameservers, e.Reason = "", nil, "同一域名的前置或上游不同："+strings.Join(detail, "；")
		case dns == nil || dns["enable"] != true:
			e.Status, e.Reason = ChainDNSDisabled, "DNS 已关闭，开关未生效"
		case len(upstreamList(dns["proxy-server-nameserver"])) == 0:
			e.Status, e.Reason = ChainDNSNoProxyServer, "dns 段没有 proxy-server-nameserver，不会自动补 system"
		case hasPolicy && policyRaw != nil && existing == nil:
			e.Status, e.Reason = ChainDNSOpaquePolicy, "proxy-server-nameserver-policy 不是映射"
		default:
			covered, opaque, matching := classifyDNSPolicy(existing, domain)
			switch {
			case len(opaque) > 0:
				e.Status, e.Reason = ChainDNSOpaquePolicy, "已有策略含无法静态判断的键："+strings.Join(opaque, "、")
			case covered:
				e.Status, e.Reason = ChainDNSCovered, "已有策略覆盖该域名，保留不动："+strings.Join(matching, "、")
			}
		}
		if e.Status != "" {
			report(*e)
			continue
		}
		candidates[domain] = e
		candidateOrder = append(candidateOrder, domain)
	}

	scan.policy = existing
	scan.serverNS = upstreamList(dns["proxy-server-nameserver"])
	scan.defNS = upstreamList(dns["default-nameserver"])
	// Every candidate is pending while the others are checked. One pass is
	// enough: a walk that reaches a rejected candidate meets the same
	// problem there, so no verdict rests on a policy that is not generated.
	scan.pending = map[string][]string{}
	for _, domain := range candidateOrder {
		scan.pending[domain] = candidates[domain].Nameservers
	}
	for _, domain := range candidateOrder {
		if b := scan.check(domain); b != nil {
			candidates[domain].Status, candidates[domain].Reason = b.status, b.reason
		}
	}

	var providers []string
	for name := range asMap(g.config["proxy-providers"]) {
		providers = append(providers, name)
	}
	sort.Strings(providers)
	var partial []string
	for _, name := range order {
		if len(scan.dependencies(name).unknown) > 0 {
			partial = append(partial, name)
		}
	}
	var generated catalog.Config
	for _, domain := range candidateOrder {
		e := candidates[domain]
		if e.Status != "" {
			report(*e)
			continue
		}
		e.Status, e.Providers = ChainDNSGenerated, providers
		for _, name := range order {
			if !slices.Contains(e.Nodes, name) && slices.Contains(scan.dependencies(name).domains, domain) {
				e.Affected = append(e.Affected, name)
			}
		}
		sort.Strings(e.Affected)
		for _, name := range partial {
			if !slices.Contains(e.Nodes, name) {
				e.Notes = append(e.Notes, fmt.Sprintf("节点 %s 的部分解析无法静态列出", name))
			}
		}
		if len(providers) > 0 {
			e.Notes = append(e.Notes, fmt.Sprintf("影响范围可能还包括代理集合「%s」里的节点，无法静态列出", strings.Join(providers, "」「")))
		}
		if generated == nil {
			generated = copyMap(existing)
			if generated == nil {
				generated = catalog.Config{}
			}
		}
		servers := make([]any, len(e.Nameservers))
		for i, s := range e.Nameservers {
			servers[i] = s
		}
		generated[domain] = servers
		report(*e)
	}
	if generated != nil {
		dns = copyMap(dns)
		dns["proxy-server-nameserver-policy"] = generated
		g.config["dns"] = dns
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Domain < entries[j].Domain })
}

// classifyDNSPolicy scans every proxy-server-nameserver-policy key for
// host. Plain keys (exact, +., a leading *., a leading ., comma lists)
// match as Mihomo's domain tree does; any other form (geosite:, rule-set:,
// an inner wildcard) is opaque. It returns whether a plain key covers
// host, every opaque pattern and every matching key, both sorted.
func classifyDNSPolicy(policyMap catalog.Config, host string) (covered bool, opaqueKeys, matching []string) {
	plain := func(s string) bool { return s != "" && domainChars.MatchString(s) && !strings.HasPrefix(s, ".") }
	for rawKey := range policyMap {
		matched := false
		for _, part := range strings.Split(rawKey, ",") {
			pat := strings.ToLower(strings.TrimSpace(part))
			switch {
			case pat == "":
			case plain(pat):
				matched = matched || pat == host
			case strings.HasPrefix(pat, "+.") && plain(pat[2:]):
				matched = matched || host == pat[2:] || strings.HasSuffix(host, pat[1:])
			case strings.HasPrefix(pat, "*.") && plain(pat[2:]):
				matched = matched || strings.HasSuffix(host, pat[1:]) && !strings.Contains(host[:len(host)-len(pat)+1], ".")
			case strings.HasPrefix(pat, ".") && plain(pat[1:]):
				matched = matched || strings.HasSuffix(host, pat)
			default:
				if !slices.Contains(opaqueKeys, pat) {
					opaqueKeys = append(opaqueKeys, pat)
				}
			}
		}
		if matched {
			matching = append(matching, rawKey)
		}
	}
	sort.Strings(opaqueKeys)
	sort.Strings(matching)
	return len(matching) > 0, opaqueKeys, matching
}
