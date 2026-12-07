package catalog

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// FormatClashYAML identifies a complete Clash or mihomo document.
	FormatClashYAML = "clash_yaml"
	// FormatBase64Links identifies a node-only subscription assembled from links.
	FormatBase64Links = "base64_links"
)

// Subscription holds source layers in the order in which they will be stored.
type Subscription struct {
	Format                                string
	BaseExtra                             Config
	Nodes                                 []SubscriptionNode
	Groups                                []SubscriptionGroup
	Rules                                 []string
	ProxyProviders, RuleProviders         map[string]Config
	ProxyProviderOrder, RuleProviderOrder []string
	Warnings                              []string
}

// SubscriptionNode is an imported node before matching. Summary represents
// the credentials and endpoint used for matching an Xray-only node.
type SubscriptionNode struct {
	Spec, XrayOutbound, Summary Config
	UpstreamID                  *string
	Name, Type                  string
	SourceRaw                   *string
	Caps                        int64
}

// SubscriptionGroup's members are names to be resolved after assigning node IDs.
type SubscriptionGroup struct {
	Name    string
	Spec    Config
	Members []string
}

// ParseSubscription recognizes one Clash YAML document, or a raw or
// base64-wrapped list of share links. Invalid items in a list do not hide the
// accepted items. Error and warning text omits the raw link and credentials.
func ParseSubscription(data []byte) (Subscription, error) {
	text := strings.TrimSpace(strings.ToValidUTF8(string(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf})), "\uFFFD"))
	if text == "" {
		return Subscription{}, errors.New("subscription content is empty")
	}

	if strings.ContainsAny(text, "\r\n") || strings.HasPrefix(text, "proxies:") || strings.HasPrefix(text, "proxy-providers:") || strings.HasPrefix(text, "{") {
		doc, err := decodeSubscriptionYAML(text)
		if err == nil {
			_, hasProxies := doc.values["proxies"].([]any)
			_, hasProviders := doc.values["proxy-providers"].(subscriptionMap)
			if hasProxies || hasProviders {
				return parseClashSubscription(doc)
			}
		} else if strings.Contains(text, "proxies:") || strings.Contains(text, "proxy-providers:") {
			return Subscription{}, fmt.Errorf("invalid Clash subscription: %w", err)
		}
	}
	if !strings.Contains(text, "://") {
		if decoded, ok := subscriptionBase64(text); ok && strings.Contains(decoded, "://") {
			text = decoded
		}
	}

	result := Subscription{Format: FormatBase64Links, BaseExtra: Config{}}
	for i, line := range strings.Split(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		node, err := parseSubscriptionLink(line)
		if err != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("line %d: %v", i+1, err))
			continue
		}
		result.Nodes = append(result.Nodes, node)
	}

	if len(result.Nodes) == 0 {
		if len(result.Warnings) > 0 {
			return Subscription{}, fmt.Errorf("subscription has no usable nodes: %s", result.Warnings[0])
		}
		return Subscription{}, errors.New("subscription has no usable nodes")
	}
	return result, nil
}

func subscriptionBase64(raw string) (string, bool) {
	stripped := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		if r == '-' {
			return '+'
		}
		if r == '_' {
			return '/'
		}
		return r
	}, raw)
	payload := strings.TrimRight(stripped, "=")
	if payload == "" || len(stripped)-len(payload) > 2 {
		return "", false
	}
	data, err := base64.RawStdEncoding.DecodeString(payload)
	return string(data), err == nil && utf8.Valid(data)
}

const (
	capabilityImported int64 = 1 << iota
	capabilityEditable
	capabilityMihomo
	capabilityXray
	capabilityExport
)

func nativeSubscriptionNode(spec, xray Config) SubscriptionNode {
	name, _ := spec["name"].(string)
	proto, _ := spec["type"].(string)
	node := SubscriptionNode{
		Name: name, Type: proto, Spec: spec, XrayOutbound: xray,
		Caps: capabilityImported | capabilityEditable | capabilityMihomo,
	}
	switch proto {
	case "vless", "vmess", "trojan", "ss", "hysteria2", "tuic", "wireguard", "anytls", "socks5", "http":
		node.Caps |= capabilityExport
	}
	if xray != nil {
		node.Caps |= capabilityXray
	}
	if id, ok := spec["x-id"].(string); ok && strings.TrimSpace(id) != "" {
		// The legacy identity model's explicit upstream key. Preserve the
		// original value in the native spec as an opaque extension as well.
		node.UpstreamID = &id
	}
	return node
}

func parseClashSubscription(doc subscriptionMap) (Subscription, error) {
	sub := Subscription{Format: FormatClashYAML, BaseExtra: Config{}}
	names := map[string]Config{}
	proxies, err := subscriptionYAMLList(doc, "proxies")
	if err != nil {
		return Subscription{}, err
	}
	for i, raw := range proxies {
		obj, ok := raw.(subscriptionMap)
		if !ok {
			return Subscription{}, fmt.Errorf("proxies[%d] is not a mapping", i)
		}
		spec := obj.plain()
		name, validName := spec["name"].(string)
		_, validType := spec["type"].(string)
		if !validName || name == "" || !validType {
			return Subscription{}, fmt.Errorf("proxies[%d] requires a name and type", i)
		}
		if names[name] != nil {
			return Subscription{}, fmt.Errorf("proxies[%d] has a duplicate name", i)
		}
		names[name] = spec
		sub.Nodes = append(sub.Nodes, nativeSubscriptionNode(spec, nil))
	}

	groups, err := subscriptionYAMLList(doc, "proxy-groups")
	if err != nil {
		return Subscription{}, err
	}
	for i, raw := range groups {
		obj, ok := raw.(subscriptionMap)
		if !ok {
			return Subscription{}, fmt.Errorf("proxy-groups[%d] is not a mapping", i)
		}
		name, ok := obj.values["name"].(string)
		if !ok {
			return Subscription{}, fmt.Errorf("proxy-groups[%d] has no name", i)
		}
		rawMembers, err := subscriptionYAMLList(obj, "proxies")
		if err != nil {
			return Subscription{}, fmt.Errorf("proxy-groups[%d]: %w", i, err)
		}
		group := SubscriptionGroup{Name: name, Spec: obj.plain(), Members: []string{}}
		for _, v := range rawMembers {
			group.Members = append(group.Members, subscriptionText(v))
		}
		delete(group.Spec, "name")
		delete(group.Spec, "proxies")
		if group.Spec["type"] == "relay" {
			if len(group.Members) < 2 {
				return Subscription{}, fmt.Errorf("relay group at index %d needs at least two members", i)
			}
			previous := group.Members[0]
			for _, member := range group.Members[1:] {
				if names[member] == nil {
					return Subscription{}, fmt.Errorf("relay group at index %d cannot chain a group or provider", i)
				}
				spec := maps.Clone(names[member])
				alias := name + " » " + member
				spec["name"], spec["dialer-proxy"] = alias, previous
				sub.Nodes = append(sub.Nodes, nativeSubscriptionNode(spec, nil))
				names[alias] = spec
				previous = alias
			}
			group.Spec["type"] = "select"
			group.Members = []string{previous}
			delete(group.Spec, "use")
			sub.Warnings = append(sub.Warnings, fmt.Sprintf("converted relay group at index %d to a dialer-proxy chain", i))
		}
		sub.Groups = append(sub.Groups, group)
	}

	rules, err := subscriptionYAMLList(doc, "rules")
	if err != nil {
		return Subscription{}, err
	}
	for _, v := range rules {
		sub.Rules = append(sub.Rules, subscriptionText(v))
	}
	sub.ProxyProviders, sub.ProxyProviderOrder, err = subscriptionProviders(doc, "proxy-providers")
	if err != nil {
		return Subscription{}, err
	}
	sub.RuleProviders, sub.RuleProviderOrder, err = subscriptionProviders(doc, "rule-providers")
	if err != nil {
		return Subscription{}, err
	}
	for key, value := range doc.values {
		switch key {
		case "proxies", "proxy-groups", "rules", "proxy-providers", "rule-providers":
		default:
			sub.BaseExtra[key] = plainSubscriptionValue(value)
		}
	}
	return sub, nil
}

func subscriptionYAMLList(m subscriptionMap, key string) ([]any, error) {
	raw := m.values[key]
	if raw == nil {
		return nil, nil
	}
	if values, ok := raw.([]any); ok {
		return values, nil
	}
	return nil, fmt.Errorf("%s is not a list", key)
}

func subscriptionProviders(doc subscriptionMap, key string) (map[string]Config, []string, error) {
	providers := map[string]Config{}
	if doc.values[key] == nil {
		return providers, nil, nil
	}
	raw, ok := doc.values[key].(subscriptionMap)
	if !ok {
		return nil, nil, fmt.Errorf("%s is not a mapping", key)
	}
	order := make([]string, 0, len(raw.keys))
	for _, name := range raw.keys {
		if obj, ok := raw.values[name].(subscriptionMap); ok {
			providers[name] = obj.plain()
			order = append(order, name)
		}
	}
	return providers, order, nil
}
