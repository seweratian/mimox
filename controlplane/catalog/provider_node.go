package catalog

import (
	"errors"
	"fmt"

	"github.com/dlclark/regexp2/v2"
)

// ErrProviderNode is a node of a provider that cannot stand on its own.
var ErrProviderNode = errors.New("the provider's node cannot be copied")

// ProviderNode is the node the engine runs as name from a proxy provider:
// its entry in source, what the provider last loaded, with the provider's
// overrides (mihomo's adapter/provider/override.go). A nil source reads the
// nodes written into the provider itself.
func ProviderNode(provider Config, source []byte, name string, toXray XrayConverter) (SubscriptionNode, error) {
	specs, err := providerSpecs(provider, source)
	if err != nil {
		return SubscriptionNode{}, fmt.Errorf("%w: %v", ErrProviderNode, err)
	}
	for _, spec := range specs {
		if err := overrideProviderNode(spec, provider); err != nil {
			return SubscriptionNode{}, fmt.Errorf("%w: %v", ErrProviderNode, err)
		}
		if spec["name"] != name {
			continue
		}
		if configString(spec, "dialer-proxy") != "" {
			return SubscriptionNode{}, fmt.Errorf("%w: it goes through another node", ErrProviderNode)
		}
		nodes, _, err := checkImported([]SubscriptionNode{nativeSubscriptionNode(spec, nil)}, nil, toXray)
		if err != nil {
			return SubscriptionNode{}, fmt.Errorf("%w: %v", ErrProviderNode, err)
		}
		return nodes[0], nil
	}
	return SubscriptionNode{}, fmt.Errorf("%w: it is not in what the provider last loaded", ErrProviderNode)
}

func providerSpecs(provider Config, source []byte) ([]Config, error) {
	var specs []Config
	if source == nil {
		payload, _ := provider["payload"].([]any)
		for _, raw := range payload {
			if spec, ok := raw.(Config); ok {
				specs = append(specs, spec)
			}
		}
		return specs, nil
	}
	sub, err := ParseSubscription(source)
	if err != nil {
		return nil, err
	}
	for _, n := range sub.Nodes {
		specs = append(specs, n.Spec)
	}
	return specs, nil
}

// providerOverrides are the node fields a provider's override may set.
var providerOverrides = []string{
	"tfo", "mptcp", "udp", "udp-over-tcp", "up", "down", "dialer-proxy", "skip-cert-verify",
	"name-cert-verify", "interface-name", "routing-mark", "ip-version",
}

func overrideProviderNode(spec, provider Config) error {
	if front := configString(provider, "dialer-proxy"); front != "" {
		spec["dialer-proxy"] = front
	}
	override, _ := provider["override"].(Config)
	if override["override-expr"] != nil {
		return errors.New("the provider changes its nodes by expressions")
	}
	for _, key := range providerOverrides {
		if value := override[key]; value != nil {
			spec[key] = value
		}
	}
	name := configString(spec, "name")
	renames, _ := override["proxy-name"].([]any)
	for _, raw := range renames {
		rename, _ := raw.(Config)
		pattern, err := regexp2.Compile(configString(rename, "pattern"))
		if err != nil {
			return err
		}
		if name, err = pattern.Replace(name, configString(rename, "target"), 0, -1); err != nil {
			return err
		}
	}
	spec["name"] = configString(override, "additional-prefix") + name + configString(override, "additional-suffix")
	return nil
}
