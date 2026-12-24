package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"go.yaml.in/yaml/v3"
)

// flatSettingsV1 names the fields of an unversioned document that lie at its
// top level, by their present names.
var flatSettingsV1 = map[string]string{
	"test.url": "delayTestUrl", "test.timeout": "delayTimeoutMs", "test.concurrency": "delayConcurrency",
	"net.mixedPort": "mixedPort", "net.allowLan": "allowLan", "net.lanUser": "lanUser",
	"net.lanAddress": "lanAddress", "net.lanPassword": "lanPassword", "net.ipv6": "ipv6", "run.mode": "mode",
	"tun.stack": "tunStack", "tun.mtu": "tunMtu", "dns.force": "dnsForce", "net.sniffer": "sniffer",
	"ui.lastProfileId": "lastProfileId", "run.ownNodeRules": "ownNodeRules",
}

// migrateSettingsV1 reads the unversioned document of 3.0.x: settings.json
// with a "managed" object, the flat map its archives hold, or both, since
// restoring an archive wrote the flat map to settings.json and a later edit
// added "managed", which counts more. What the settings do not name is left
// out, such as the WebDAV account of the client before 3.0.
func migrateSettingsV1(data []byte) (productSettings, error) {
	var raw catalog.Config
	if err := compiler.DecodeJSON(data, &raw); err != nil {
		return productSettings{}, fmt.Errorf("decode settings: %w", err)
	}
	fields := catalog.Config{}
	for flat, name := range flatSettingsV1 {
		if value, ok := raw[flat]; ok {
			fields[name] = value
		}
	}
	// The client before 3.0 took any test URL and up to 30 s.
	if url, ok := fields["delayTestUrl"].(string); !ok || !validProbeURL(url) {
		delete(fields, "delayTestUrl")
	}
	for name, limit := range map[string]int64{"delayTimeoutMs": 15000, "delayConcurrency": 64} {
		number, _ := fields[name].(json.Number)
		if n, err := number.Int64(); err != nil || n < 1 {
			delete(fields, name)
		} else {
			fields[name] = min(limit, n)
		}
	}
	// Whole documents lie in the flat map as text.
	for flat, name := range map[string]string{"adv.json": "advanced", "ui.nodePlaces": "nodePlaces"} {
		var doc catalog.Config
		if text, ok := raw[flat].(string); ok && compiler.DecodeJSON([]byte(text), &doc) == nil {
			fields[name] = doc
		}
	}
	var dns catalog.Config
	if text, ok := raw["dns.yaml"].(string); ok && yaml.Unmarshal([]byte(text), &dns) == nil {
		fields["dns"] = dns
	}
	if managed, ok := raw["managed"]; ok {
		nested, ok := managed.(catalog.Config)
		if !ok {
			return productSettings{}, errors.New("managed settings must be an object")
		}
		maps.Copy(fields, nested)
	}
	encoded, err := json.Marshal(fields)
	if err != nil {
		return productSettings{}, err
	}
	m, err := decodeProductSettings(encoded)
	if err != nil {
		return productSettings{}, err
	}
	defaults := compiler.DefaultManagedSettings()
	if !validTunMTU(m.TunMtu) {
		m.TunMtu = defaults.TunMtu
	}
	// Mihomo dropped this one, and the page no longer offers it.
	delete(m.Advanced, "global-client-fingerprint")
	// Without these marks the document is older than LAN sharing, separate
	// ports and a chosen random port: it must not start any of them.
	if raw["net.inboundsV1"] != true {
		m.AllowLan = false
		delete(m.Advanced, "port")
		delete(m.Advanced, "socks-port")
	}
	if raw["net.fixedMixedPortV1"] != true && m.MixedPort == 0 {
		m.MixedPort = defaults.MixedPort
	}
	return m, nil
}
