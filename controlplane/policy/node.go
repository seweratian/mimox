package policy

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// ErrNoEngine means neither backend can run a node as it would be saved.
var ErrNoEngine = errors.New("no engine can run this node")

// MergePatch applies an RFC 7386 JSON Merge Patch: the effective spec of a
// node is MergePatch(mihomoSpec, userPatch).
func MergePatch(target, patch catalog.Config) catalog.Config { return mergePatch(target, patch) }

// XrayFor converts an effective native spec into the Xray outbound that
// runs the same node, or returns nil and why Xray cannot express it.
func XrayFor(spec catalog.Config) (catalog.Config, string) {
	if field := frontProxyField(spec); field != "" {
		return nil, "链式代理只能由 mihomo 串联：" + field
	}
	proto := textValue(spec["type"])
	switch proto {
	case "tuic", "anytls", "openvpn":
		return nil, "Xray 没有 " + proto + " 出站"
	case "socks5", "http":
		return nil, "MimoX 只用 mihomo 运行 " + proto + " 节点"
	case "wireguard":
		if spec["amnezia-wg-option"] != nil {
			return nil, "Xray 不支持 AmneziaWG 混淆参数"
		}
	case "ss":
		if spec["plugin"] != nil {
			return nil, "Xray 不支持 Shadowsocks 插件"
		}
	case "hysteria2":
		for _, key := range []string{"up", "down"} {
			if bps, ok := hysteriaBytesPerSecond(spec[key]); ok && bps > 0 && bps < xrayMinBrutal {
				return nil, "Xray 要求 Hysteria2 带宽至少 65536 B/s（0.5 Mbps）"
			}
		}
	}
	if spec["skip-cert-verify"] == true && textValue(spec["fingerprint"]) == "" {
		return nil, "Xray 已不支持跳过证书验证（skip-cert-verify），可以改填证书指纹"
	}
	if out := rebuildOutbound(spec); out != nil {
		return out, ""
	}
	return nil, "Xray 不能表达这个节点当前的参数"
}

// xrayMinBrutal is Xray's least Brutal bandwidth: "BrutalUp must be at
// least 65536 bytes per second".
const xrayMinBrutal = 65536

// hysteriaBytesPerSecond reads a mihomo bandwidth as Xray does: a bare
// number is Mbps and units are binary.
func hysteriaBytesPerSecond(v any) (float64, bool) {
	m := bandwidthPattern.FindStringSubmatch(strings.ToLower(strings.TrimSpace(textValue(v))))
	if m == nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, false
	}
	unit := nonempty(m[2], "m")
	return math.Floor(value * math.Pow(1024, float64(strings.Index("kmgt", unit)+1)) / 8), true
}

// mihomoBlocker says why mihomo cannot run a native spec, "" when it can.
func mihomoBlocker(spec catalog.Config) string {
	proto, network := textValue(spec["type"]), textValue(spec["network"])
	if (proto == "vmess" || proto == "trojan") && network == "xhttp" {
		return "mihomo 的 " + proto + " 不支持 XHTTP"
	}
	return ""
}

// NodeEdit is a node's stored state and the user fields an edit sets.
type NodeEdit struct {
	MihomoSpec, OldPatch, NewPatch, StoredXray catalog.Config
	// PatchChanged is true when the edit writes userPatch.
	PatchChanged bool
	// Engine is the stored choice, or the requested one when EngineSet.
	Engine    string
	EngineSet bool
}

// ResyncNode recomputes what follows from an edit: the Xray outbound from
// the effective spec, and an engine choice that can still run it. An Xray
// outbound the edit leaves untouched is kept as stored; a front proxy or
// anything else Xray cannot express clears it. A stored "auto:xray"
// becomes "auto" and a stored "xray" becomes "mihomo" when the outbound
// is gone; an "xray" or "mihomo" the request asks for and cannot have is
// refused with the reason.
func ResyncNode(e NodeEdit) (catalog.Config, string, error) {
	xray := e.StoredXray
	reason := ""
	if e.MihomoSpec != nil && e.PatchChanged {
		before := mergePatch(e.MihomoSpec, e.OldPatch)
		after := mergePatch(e.MihomoSpec, e.NewPatch)
		if xray == nil || frontProxyField(after) != "" || len(changedXrayFields(before, after)) > 0 {
			xray, reason = XrayFor(after)
		}
	} else if e.MihomoSpec != nil && xray == nil {
		_, reason = XrayFor(mergePatch(e.MihomoSpec, e.OldPatch))
	}
	mihomo := ""
	if e.MihomoSpec == nil {
		mihomo = "节点没有 mihomo 配置"
	} else {
		mihomo = mihomoBlocker(mergePatch(e.MihomoSpec, e.NewPatch))
	}
	if mihomo != "" && xray == nil {
		return nil, "", fmt.Errorf("%w: %s；%s", ErrNoEngine, mihomo, reason)
	}
	engine := e.Engine
	switch {
	case engine == "xray" && xray == nil:
		if e.EngineSet || mihomo != "" {
			return nil, "", fmt.Errorf("%w: Xray 不能运行这个节点：%s", ErrNoEngine, reason)
		}
		engine = "mihomo"
	case engine == "auto:xray" && xray == nil:
		engine = "auto"
	case engine == "mihomo" && mihomo != "":
		if e.EngineSet {
			return nil, "", fmt.Errorf("%w: %s", ErrNoEngine, mihomo)
		}
		engine = "auto"
	}
	return xray, engine, nil
}
