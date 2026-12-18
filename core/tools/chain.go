package tools

import (
	"errors"
	"fmt"

	"github.com/metacubex/mihomo/adapter"
	"github.com/metacubex/mihomo/component/proxydialer"
	"github.com/metacubex/mihomo/constant"
)

// maxChain is how many proxies one test goes through at most.
const maxChain = 4

// build makes the proxy target of proxies, dialling through its front
// (dialer-proxy) when it has one. The fronts come from proxies too and are
// linked here: mihomo would look the name up in the running core, which may
// have none or another one.
func build(proxies []map[string]any, target string) (constant.Proxy, func(), error) {
	byName := make(map[string]map[string]any, len(proxies))
	for _, m := range proxies {
		if name, _ := m["name"].(string); name != "" {
			byName[name] = m
		}
	}
	var chain []map[string]any // the target first
	for name := target; name != ""; {
		raw := byName[name]
		if raw == nil {
			return nil, nil, fmt.Errorf("proxy %q not found", name)
		}
		if len(chain) == maxChain {
			return nil, nil, errors.New("proxy chain too long")
		}
		spec := wholeNumbersToInt(raw).(map[string]any)
		name, _ = spec["dialer-proxy"].(string)
		delete(spec, "dialer-proxy")
		chain = append(chain, spec)
	}
	var built []constant.Proxy
	closeAll := func() {
		for i := len(built) - 1; i >= 0; i-- {
			built[i].Close()
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		var options []adapter.ProxyOption
		if len(built) > 0 {
			options = append(options, adapter.WithDialerForAPI(proxydialer.New(built[len(built)-1], false)))
		}
		p, err := adapter.ParseProxy(chain[i], options...)
		if err != nil {
			closeAll()
			return nil, nil, err
		}
		built = append(built, p)
	}
	if len(built) == 0 {
		return nil, nil, errors.New("no proxy to test")
	}
	return built[len(built)-1], closeAll, nil
}
