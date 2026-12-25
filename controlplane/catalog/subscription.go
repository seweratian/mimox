package catalog

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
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
	// NeedsReview stores the node flagged: it lacks what it needs to run
	// until the user edits it.
	NeedsReview bool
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
		read, err := DecodeYAML(text)
		if err == nil {
			doc, _ := read.(YAMLMap)
			_, hasProxies := doc.Get("proxies").([]any)
			_, hasProviders := doc.Get("proxy-providers").(YAMLMap)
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
	result.Nodes, result.Warnings = parseLinkLines(text, parseSubscriptionLink)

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

// NativeNode is a node from a native spec and the Xray outbound, if any,
// that runs the same node.
func NativeNode(spec, xray Config) SubscriptionNode { return nativeSubscriptionNode(spec, xray) }

func nativeSubscriptionNode(spec, xray Config) SubscriptionNode {
	name, _ := spec["name"].(string)
	proto, _ := spec["type"].(string)
	node := SubscriptionNode{
		Name: name, Type: proto, Spec: spec, XrayOutbound: xray,
	}
	if id, ok := spec["x-id"].(string); ok && strings.TrimSpace(id) != "" {
		// The upstream's own key for the node. The spec keeps it too, as an
		// extension like any other.
		node.UpstreamID = &id
	}
	return node
}

func parseClashSubscription(doc YAMLMap) (Subscription, error) {
	sub := Subscription{Format: FormatClashYAML, BaseExtra: Config{}}
	names := map[string]Config{}
	proxies, err := subscriptionYAMLList(doc, "proxies")
	if err != nil {
		return Subscription{}, err
	}
	for i, raw := range proxies {
		obj, ok := raw.(YAMLMap)
		if !ok {
			return Subscription{}, fmt.Errorf("proxies[%d] is not a mapping", i)
		}
		spec := obj.Plain()
		name, validName := clashName(spec["name"])
		_, validType := spec["type"].(string)
		if !validName || name == "" || !validType {
			return Subscription{}, fmt.Errorf("proxies[%d] requires a name and type", i)
		}
		spec["name"] = name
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
		obj, ok := raw.(YAMLMap)
		if !ok {
			return Subscription{}, fmt.Errorf("proxy-groups[%d] is not a mapping", i)
		}
		name, ok := clashName(obj.Get("name"))
		if !ok {
			return Subscription{}, fmt.Errorf("proxy-groups[%d] has no name", i)
		}
		rawMembers, err := subscriptionYAMLList(obj, "proxies")
		if err != nil {
			return Subscription{}, fmt.Errorf("proxy-groups[%d]: %w", i, err)
		}
		group := SubscriptionGroup{Name: name, Spec: obj.Plain(), Members: []string{}}
		for _, v := range rawMembers {
			group.Members = append(group.Members, YAMLText(v))
		}
		delete(group.Spec, "name")
		delete(group.Spec, "proxies")
		sub.Groups = append(sub.Groups, group)
	}

	rules, err := subscriptionYAMLList(doc, "rules")
	if err != nil {
		return Subscription{}, err
	}
	for _, v := range rules {
		sub.Rules = append(sub.Rules, YAMLText(v))
	}
	sub.ProxyProviders, sub.ProxyProviderOrder, err = subscriptionProviders(doc, "proxy-providers")
	if err != nil {
		return Subscription{}, err
	}
	sub.RuleProviders, sub.RuleProviderOrder, err = subscriptionProviders(doc, "rule-providers")
	if err != nil {
		return Subscription{}, err
	}
	for _, field := range doc {
		switch field.Key {
		case "proxies", "proxy-groups", "rules", "proxy-providers", "rule-providers":
		default:
			sub.BaseExtra[field.Key] = PlainYAML(field.Value)
		}
	}
	return sub, nil
}

// clashName is the name of a node or group. Like mihomo, it takes a
// number written without quotes.
func clashName(v any) (string, bool) {
	switch v.(type) {
	case string, int64, float64:
		return YAMLText(v), true
	}
	return "", false
}

func subscriptionYAMLList(m YAMLMap, key string) ([]any, error) {
	raw := m.Get(key)
	if raw == nil {
		return nil, nil
	}
	if values, ok := raw.([]any); ok {
		return values, nil
	}
	return nil, fmt.Errorf("%s is not a list", key)
}

func subscriptionProviders(doc YAMLMap, key string) (map[string]Config, []string, error) {
	providers := map[string]Config{}
	if doc.Get(key) == nil {
		return providers, nil, nil
	}
	raw, ok := doc.Get(key).(YAMLMap)
	if !ok {
		return nil, nil, fmt.Errorf("%s is not a mapping", key)
	}
	order := make([]string, 0, len(raw))
	// mihomo decodes every entry as a mapping and refuses the whole file
	// when one is not, so an entry is not dropped here either.
	for _, field := range raw {
		name := field.Key
		obj, ok := field.Value.(YAMLMap)
		if !ok {
			return nil, nil, fmt.Errorf("%s.%s is not a mapping", key, name)
		}
		providers[name] = obj.Plain()
		order = append(order, name)
	}
	return providers, order, nil
}
