package catalog

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Fingerprint contains the stored core (server and account) and full
// (including transport and security settings) node identities.
type Fingerprint struct {
	Core, Full string
}

var identityTransportKeys = strings.Fields(
	"network ws-opts grpc-opts h2-opts http-opts xhttp-opts " +
		"tls servername sni alpn flow encryption reality-opts cipher plugin plugin-opts " +
		"obfs obfs-password ports ip ipv6 peers reserved dialer-proxy " +
		"proto auth comp-lzo key-direction amnezia-wg-option",
)

// FingerprintOf is MimoX node identity v1 of a mihomo spec. Stored nodes are
// matched by it on every refresh, so its encoding never changes: a new one
// would be a new version beside this one.
func FingerprintOf(spec Config) (Fingerprint, error) {
	kind := identityText(spec["type"])
	core := Config{"type": kind, "server": nil, "port": nil, "cred": identityCredential(kind, spec)}
	if host := spec["server"]; host != nil {
		core["server"] = strings.ToLower(identityText(host))
	}
	if port := spec["port"]; port != nil {
		core["port"] = identityText(port)
	}
	coreHash, err := identityHash(core)
	if err != nil {
		return Fingerprint{}, fmt.Errorf("core fingerprint: %w", err)
	}
	for _, key := range identityTransportKeys {
		if value := spec[key]; value != nil {
			core[key] = value
		}
	}
	fullHash, err := identityHash(core)
	if err != nil {
		return Fingerprint{}, fmt.Errorf("full fingerprint: %w", err)
	}
	return Fingerprint{Core: coreHash, Full: fullHash}, nil
}

// XrayHash computes the full identity of an Xray-only outbound. This also
// recovers the full identity of rows that stored a summary hash.
func XrayHash(outbound Config) (string, error) {
	return identityHash(outbound)
}

// SubscriptionFingerprint computes the identity that will be persisted for an
// incoming node. An Xray-only outbound retains its full identity independently
// of the summary used for its server/account fingerprint.
func SubscriptionFingerprint(node SubscriptionNode) (Fingerprint, error) {
	if node.Spec != nil {
		return FingerprintOf(node.Spec)
	}
	if node.XrayOutbound == nil {
		return Fingerprint{}, fmt.Errorf("node has no backend representation")
	}
	fp, err := FingerprintOf(XraySummary(node.XrayOutbound, node.Name))
	if err != nil {
		return Fingerprint{}, err
	}
	fp.Full, err = XrayHash(node.XrayOutbound)
	if err != nil {
		return Fingerprint{}, fmt.Errorf("Xray fingerprint: %w", err)
	}
	return fp, nil
}

func identityCredential(kind string, spec Config) any {
	switch kind {
	case "vless", "vmess":
		return spec["uuid"]
	case "tuic":
		if uuid := spec["uuid"]; uuid != nil {
			return uuid
		}
		return spec["token"]
	case "wireguard":
		return spec["public-key"]
	case "openvpn":
		proto := "udp"
		if value := spec["proto"]; value != nil {
			proto = identityText(value)
		}
		return proto + ":" + identityText(spec["username"]) + ":" + identityText(spec["cert"])
	case "socks5", "http":
		return identityText(spec["username"]) + ":" + identityText(spec["password"])
	default:
		return spec["password"]
	}
}

func identityHash(v Config) (string, error) {
	encoded, err := CanonicalJSON(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(encoded))
	return hex.EncodeToString(sum[:]), nil
}

func identityText(v any) string {
	switch value := v.(type) {
	case nil:
		return ""
	case float64, float32, json.Number:
		if encoded, err := CanonicalJSON(value); err == nil {
			return encoded
		}
	}
	return fmt.Sprint(v)
}

// StoredIdentity describes a subscription node and whether deletion would
// discard user data or an existing reference.
type StoredIdentity struct {
	ID          int64
	Type, Name  string
	UpstreamID  *string
	Fingerprint Fingerprint
	HasUserData bool
}

// IncomingIdentity describes the source-provided identity of one entry.
type IncomingIdentity struct {
	Type, Name  string
	UpstreamID  *string
	Fingerprint Fingerprint
}

// NodeMatch records the persistent ID and the stage that matched an entry.
type NodeMatch struct {
	ID   int64
	Step string
}

// IdentityPlan specifies matches by incoming index plus inserts, dropped
// duplicates, and the fate of stored nodes without an incoming match.
type IdentityPlan struct {
	Matched                     map[int]NodeMatch
	matchOrder                  []int
	Inserts, Duplicates         []int
	Deletes, Stale, NeedsReview []int64
}

type matchStage struct {
	name     string
	stored   func(StoredIdentity) (string, bool)
	incoming func(IncomingIdentity) (string, bool)
}

var matchStages = []matchStage{
	{"upstreamId",
		func(n StoredIdentity) (string, bool) { return upstreamKey(n.UpstreamID) },
		func(n IncomingIdentity) (string, bool) { return upstreamKey(n.UpstreamID) }},
	{"fullFingerprint",
		func(n StoredIdentity) (string, bool) { return n.Fingerprint.Full, true },
		func(n IncomingIdentity) (string, bool) { return n.Fingerprint.Full, true }},
	{"name",
		func(n StoredIdentity) (string, bool) { return n.Type + "\x00" + n.Name, true },
		func(n IncomingIdentity) (string, bool) { return n.Type + "\x00" + n.Name, true }},
	{"coreFingerprint",
		func(n StoredIdentity) (string, bool) { return n.Fingerprint.Core, true },
		func(n IncomingIdentity) (string, bool) { return n.Fingerprint.Core, true }},
}

func upstreamKey(id *string) (string, bool) {
	if id == nil || strings.TrimSpace(*id) == "" {
		return "", false
	}
	return *id, true
}

// PlanUpdate matches remaining entries at each stage only when the key is
// unique in both sets. Removed or ambiguous nodes with user data stay stale.
func PlanUpdate(old []StoredIdentity, incoming []IncomingIdentity) IdentityPlan {
	plan := IdentityPlan{
		Matched: make(map[int]NodeMatch),
		Inserts: []int{}, Duplicates: []int{},
		Deletes: []int64{}, Stale: []int64{}, NeedsReview: []int64{},
	}
	seen := make(map[string]bool)
	remaining := make([]bool, len(incoming))
	for index, node := range incoming {
		key := node.Fingerprint.Full + "\x00" + node.Name
		if seen[key] {
			plan.Duplicates = append(plan.Duplicates, index)
			continue
		}
		seen[key] = true
		remaining[index] = true
	}
	matched := make(map[int64]bool)
	ambiguous := make(map[int64]bool)
	for _, stage := range matchStages {
		oldBy := make(map[string][]int64)
		var keys []string
		newBy := make(map[string][]int)
		for _, node := range old {
			if key, ok := stage.stored(node); ok && !matched[node.ID] {
				if len(oldBy[key]) == 0 {
					keys = append(keys, key)
				}
				oldBy[key] = append(oldBy[key], node.ID)
			}
		}
		for index, node := range incoming {
			if key, ok := stage.incoming(node); ok && remaining[index] {
				newBy[key] = append(newBy[key], index)
			}
		}
		for _, key := range keys {
			ids := oldBy[key]
			indices := newBy[key]
			switch {
			case len(indices) == 0:
				continue
			case len(ids) == 1 && len(indices) == 1:
				id, index := ids[0], indices[0]
				plan.Matched[index] = NodeMatch{ID: id, Step: stage.name}
				plan.matchOrder = append(plan.matchOrder, index)
				matched[id], remaining[index] = true, false
			default:
				for _, id := range ids {
					ambiguous[id] = true
				}
			}
		}
	}
	for _, node := range old {
		switch {
		case matched[node.ID]:
			continue
		case node.HasUserData:
			plan.Stale = append(plan.Stale, node.ID)
			if ambiguous[node.ID] {
				plan.NeedsReview = append(plan.NeedsReview, node.ID)
			}
		default:
			plan.Deletes = append(plan.Deletes, node.ID)
		}
	}
	for index, pending := range remaining {
		if pending {
			plan.Inserts = append(plan.Inserts, index)
		}
	}
	return plan
}
