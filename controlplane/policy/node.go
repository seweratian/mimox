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

// CheckPatch decides whether a user patch may be saved over base. No
// patch changes the protocol type or sets a field in the reserved "x-"
// namespace other than the front proxy and the chain DNS setting, which
// catalog.SplitChainDNS checks. An own node, or an upstream node
// that met the full matrix as it came, must still meet it; any other
// upstream node keeps the extensions only its subscription vouches for,
// and the fields the patch writes are checked by kind.
func CheckPatch(base, patch catalog.Config, own bool) error {
	if _, _, err := catalog.SplitChainDNS(patch); err != nil {
		return err
	}
	for key := range patch {
		if key == "type" {
			return errors.New("userPatch cannot change the protocol type")
		}
		if strings.HasPrefix(key, "x-") && key != catalog.FrontProxyKey && key != catalog.ChainDNSKey {
			return fmt.Errorf("userPatch cannot set the reserved field %s", key)
		}
	}
	merged := mergePatch(base, patch)
	if own || catalog.CheckNodeSpec(base) == nil {
		return catalog.CheckNodeSpec(merged)
	}
	return catalog.CheckPatchedFields(merged, patch)
}

// XrayFor converts an effective native spec into the Xray outbound that
// runs the same node, or returns nil and why Xray cannot express it. The
// chain DNS setting is mihomo's alone and plays no part.
func XrayFor(spec catalog.Config) (catalog.Config, string) {
	spec = catalog.WithoutChainDNS(spec)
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
	out := rebuildOutbound(spec)
	if out == nil {
		return nil, "Xray 不能表达这个节点当前的参数"
	}
	if reason := XrayRefusal(out); reason != "" {
		return nil, reason
	}
	return out, ""
}

// xrayExtensions are the outbound paths an Xray outbound given by hand may
// set or leave out apart from what mihomoSpec derives, with the kind of
// value each takes (Xray reads sockopt numbers as int32; a negative
// keepalive or fast open turns it off): tuning that keeps
// the node's endpoint, identity, security and network path. A "*" stands
// for a list index; "tree" covers
// everything under the path. Socket options are listed one by one, so
// dialerProxy, mark, interface, tproxy and the like are refused.
var xrayExtensions = map[string]string{
	"streamSettings.xhttpSettings.extra": "tree", "streamSettings.xhttpSettings.mode": "text",
	"streamSettings.realitySettings.spiderX": "text", "settings.vnext.*.users.*.level": "int", "settings.servers.*.level": "int",
	"settings.noKernelTun":               "bool",
	"streamSettings.sockopt.tcpFastOpen": "boolint", "streamSettings.sockopt.tcpNoDelay": "bool", "streamSettings.sockopt.tcpMptcp": "bool",
	"streamSettings.sockopt.tcpKeepAliveInterval": "int32", "streamSettings.sockopt.tcpKeepAliveIdle": "int32",
	"streamSettings.sockopt.tcpUserTimeout": "uint", "streamSettings.sockopt.tcpMaxSeg": "uint", "streamSettings.sockopt.tcpWindowClamp": "uint",
	"streamSettings.sockopt.tcpCongestion": "text", "streamSettings.sockopt.domainStrategy": "text",
}

// CheckXrayOutbound accepts an Xray outbound given next to a native spec
// only when it runs the same node: it must equal the outbound XrayFor
// derives from spec at every path (protocol, address, port, credentials,
// flow, TLS or REALITY, transport) except the xrayExtensions, whose values
// must be of their kind. Messages name paths, never values.
func CheckXrayOutbound(spec, given catalog.Config) error {
	derived, reason := XrayFor(spec)
	if derived == nil {
		return errors.New("xrayOutbound cannot run this node: " + reason)
	}
	want, got := map[string]any{}, map[string]any{}
	flattenConfig("", derived, want)
	flattenConfig("", given, got)
	for path, v := range want {
		if _, ext := xrayExtension(path); !ext && !sameJSONValue(got[path], v) {
			return fmt.Errorf("xrayOutbound differs from mihomoSpec at %s", path)
		}
	}
	for path, v := range got {
		kind, ext := xrayExtension(path)
		if _, derivedToo := want[path]; !derivedToo && !ext {
			return fmt.Errorf("xrayOutbound sets %s, which mihomoSpec does not", path)
		}
		if ext && !valueOfKind(v, kind) {
			return fmt.Errorf("xrayOutbound %s has the wrong kind of value", path)
		}
	}
	return checkKeepAlive(mapValue(mapValue(given["streamSettings"])["sockopt"]))
}

// checkKeepAlive refuses what Xray refuses: a negative keepalive value,
// which turns keepalive off, next to a positive one, and any pair whose
// product Xray, multiplying the two as int32, sees as negative. Both are
// already within int32, so their product fits int64 and int32() wraps it
// as Xray's own multiplication does. An absent value is 0.
func checkKeepAlive(sockopt catalog.Config) error {
	idle, _ := sockopt["tcpKeepAliveIdle"].(int64)
	interval, _ := sockopt["tcpKeepAliveInterval"].(int64)
	if idle < 0 && interval > 0 || interval < 0 && idle > 0 || int32(idle*interval) < 0 {
		return errors.New("xrayOutbound sockopt tcpKeepAliveIdle and tcpKeepAliveInterval are a pair Xray refuses")
	}
	return nil
}

func valueOfKind(v any, kind string) bool {
	_, isBool := v.(bool)
	n, isInt := v.(int64)
	inInt32 := isInt && n >= math.MinInt32 && n <= math.MaxInt32
	_, isText := v.(string)
	switch kind {
	case "bool":
		return isBool
	case "int":
		return isInt
	case "int32":
		return inInt32
	case "uint":
		return inInt32 && n >= 0
	case "boolint":
		return isBool || inInt32
	case "text":
		return isText
	}
	return true
}

func flattenConfig(prefix string, v any, out map[string]any) {
	join := func(k string) string {
		if prefix == "" {
			return k
		}
		return prefix + "." + k
	}
	switch v := v.(type) {
	case catalog.Config:
		if len(v) == 0 {
			out[prefix] = v
		}
		for k, item := range v {
			flattenConfig(join(k), item, out)
		}
	case []any:
		if len(v) == 0 {
			out[prefix] = v
		}
		for i, item := range v {
			flattenConfig(join(strconv.Itoa(i)), item, out)
		}
	default:
		out[prefix] = v
	}
}

func xrayExtension(path string) (string, bool) {
	parts := strings.Split(path, ".")
	for i, p := range parts {
		if _, err := strconv.Atoi(p); err == nil {
			parts[i] = "*"
		}
	}
	general := strings.Join(parts, ".")
	if kind, ok := xrayExtensions[general]; ok {
		return kind, true
	}
	for ext, kind := range xrayExtensions {
		if kind == "tree" && strings.HasPrefix(general, ext+".") {
			return kind, true
		}
	}
	return "", false
}

func sameJSONValue(a, b any) bool {
	x, errX := catalog.CanonicalJSON(a)
	y, errY := catalog.CanonicalJSON(b)
	return errX == nil && errY == nil && x == y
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
// xray is the node's Xray outbound, if it runs there: a Trojan link without
// TLS was once stored with a spec too, which cannot say so and dials TLS.
func mihomoBlocker(spec, xray catalog.Config) string {
	proto, network := textValue(spec["type"]), textValue(spec["network"])
	if (proto == "vmess" || proto == "trojan") && network == "xhttp" {
		return "mihomo 的 " + proto + " 不支持 XHTTP"
	}
	if proto == "trojan" && xray != nil && nonempty(textValue(mapValue(xray["streamSettings"])["security"]), "none") == "none" {
		return "mihomo 的 trojan 必须使用 TLS"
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
// becomes "auto" and a stored "xray" becomes "mihomo" when Xray can no
// longer run the node; an "xray" or "mihomo" the request asks for and cannot have is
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
	}
	// An outbound the pinned Xray refuses is left to mihomo. A node with
	// Xray alone keeps it: its edits change nothing Xray reads.
	runsOnXray := xray != nil
	if e.MihomoSpec != nil && runsOnXray {
		reason = XrayRefusal(xray)
		runsOnXray = reason == ""
	}
	if e.MihomoSpec != nil && xray == nil {
		var derived catalog.Config
		derived, reason = XrayFor(mergePatch(e.MihomoSpec, e.NewPatch))
		runsOnXray = derived != nil
	}
	mihomo := "节点没有 mihomo 配置"
	if e.MihomoSpec != nil {
		runnable := xray
		if !runsOnXray {
			runnable = nil
		}
		mihomo = mihomoBlocker(mergePatch(e.MihomoSpec, e.NewPatch), runnable)
	}
	if mihomo != "" && !runsOnXray {
		return nil, "", fmt.Errorf("%w: %s；%s", ErrNoEngine, mihomo, reason)
	}
	engine := e.Engine
	switch {
	case engine == "xray" && !runsOnXray:
		if e.EngineSet || mihomo != "" {
			return nil, "", fmt.Errorf("%w: Xray 不能运行这个节点：%s", ErrNoEngine, reason)
		}
		engine = "mihomo"
	case engine == "auto:xray" && !runsOnXray:
		engine = "auto"
	case engine == "mihomo" && mihomo != "":
		if e.EngineSet {
			return nil, "", fmt.Errorf("%w: %s", ErrNoEngine, mihomo)
		}
		engine = "auto"
	}
	return xray, engine, nil
}
