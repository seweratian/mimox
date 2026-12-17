package api

import (
	"database/sql"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

func chainSpec(setting any) map[string]any {
	spec := realityNode()
	spec[catalog.ChainDNSKey] = setting
	return spec
}

func nodeCount(t *testing.T, store *catalog.Store) int {
	t.Helper()
	var n int
	if err := store.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM nodes`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// D27, D17, D23: the editor's setting is checked, kept out of the engine
// decision and stored in the user patch; a bad one stores nothing.
func TestCreateOwnNodeStoresTheChainDNSSetting(t *testing.T) {
	s, store := testAPI(t)
	ns := func(items ...map[string]any) map[string]any {
		list := []any{}
		for _, item := range items {
			list = append(list, item)
		}
		return map[string]any{"enabled": true, "nameservers": list}
	}
	for name, bad := range map[string]any{
		"plain http":    ns(map[string]any{"url": "http://1.1.1.1/dns-query"}),
		"domain host":   ns(map[string]any{"url": "https://dns.google/dns-query"}),
		"query":         ns(map[string]any{"url": "https://1.1.1.1/dns-query?x=1"}),
		"fragment":      ns(map[string]any{"url": "https://1.1.1.1/dns-query#F"}),
		"tls-name":      ns(map[string]any{"url": "https://1.1.1.1/dns-query", "tls-name": "*.example.net"}),
		"none":          ns(),
		"five":          ns(map[string]any{"url": "https://1.1.1.1/a"}, map[string]any{"url": "https://1.1.1.1/b"}, map[string]any{"url": "https://1.1.1.1/c"}, map[string]any{"url": "https://1.1.1.1/d"}, map[string]any{"url": "https://1.1.1.1/e"}),
		"enabled text":  map[string]any{"enabled": "yes"},
		"not a mapping": true,
	} {
		var fault Error
		call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": chainSpec(bad), "pick": true}, http.StatusBadRequest, &fault)
		if fault.Code != "InvalidRequest" || !strings.Contains(fault.Message, catalog.ChainDNSKey) {
			t.Errorf("%s: %+v", name, fault)
		}
	}
	if n := nodeCount(t, store); n != 0 {
		t.Fatalf("a refused node must store nothing: %d nodes", n)
	}

	var plain, on, off createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode(), "engine": "xray"}, http.StatusCreated, &plain)
	setting := map[string]any{"enabled": true, "nameservers": []any{map[string]any{"url": "https://203.0.113.7/dns-query", "tls-name": "doh.example.net"}}}
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": chainSpec(setting), "engine": "xray"}, http.StatusCreated, &on)
	chained := chainSpec(map[string]any{"enabled": false})
	chained["dialer-proxy"] = "Edge"
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": chained}, http.StatusCreated, &off)
	want := nodeOf(t, s, plain.NodeID)
	got := nodeOf(t, s, on.NodeID)
	if got.MihomoSpec[catalog.ChainDNSKey] != nil || !reflect.DeepEqual(got.UserPatch, map[string]any{catalog.ChainDNSKey: setting}) {
		t.Fatalf("the setting belongs in the user patch: %+v", got)
	}
	if on.Engine != "xray" || !slices.Equal(got.UsableEngines, want.UsableEngines) || !reflect.DeepEqual(got.XrayOutbound, want.XrayOutbound) {
		t.Fatalf("the setting must not change the engine: %+v vs %+v", got, want)
	}
	if n := nodeOf(t, s, off.NodeID); !reflect.DeepEqual(n.UserPatch[catalog.ChainDNSKey], map[string]any{"enabled": false}) {
		t.Fatalf("a new chain created off stays off: %+v", n.UserPatch)
	}
}

// D18: the node export carries no setting, in YAML or as a lost field.
func TestNodeExportLeavesTheChainDNSSettingOut(t *testing.T) {
	s, _ := testAPI(t)
	var created createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": chainSpec(map[string]any{"enabled": true})}, http.StatusCreated, &created)
	patch := map[string]any{catalog.ChainDNSKey: map[string]any{"enabled": false}, "udp": true}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": created.NodeID, "userPatch": patch}, http.StatusOK, nil)
	var exported struct {
		Link       string   `json:"link"`
		YAML       string   `json:"yaml"`
		LostFields []string `json:"lostFields"`
	}
	raw := call(t, s, http.MethodPost, "/v1/nodes/export", map[string]any{"nodeId": created.NodeID}, http.StatusOK, &exported)
	if strings.Contains(string(raw), catalog.ChainDNSKey) || exported.Link == "" || slices.Contains(exported.LostFields, catalog.ChainDNSKey) {
		t.Fatalf("export leaks the setting: %s", raw)
	}
}

// The preview serves what the compiler did with each setting.
func TestPreviewServesChainDNS(t *testing.T) {
	s, _ := testAPI(t)
	var front, edge createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode(), "pick": true}, http.StatusCreated, &front)
	landing := maps.Clone(realityNode())
	landing["name"], landing["server"], landing["dialer-proxy"] = "Landing", "land.example.com", "Edge"
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": landing, "pick": true}, http.StatusCreated, &edge)
	var preview previewView
	call(t, s, http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: edge.LibraryID}, http.StatusOK, &preview)
	want := compiler.ChainDNSEntry{Domain: "land.example.com", Front: "Edge",
		Nameservers: []string{"https://1.1.1.1/dns-query#Edge", "https://8.8.8.8/dns-query#Edge"}, Nodes: []string{"Landing"},
		Affected: []string{}, Providers: []string{}, Notes: []string{}, Status: compiler.ChainDNSGenerated}
	if len(preview.ChainDNS) != 1 || !reflect.DeepEqual(preview.ChainDNS[0], want) {
		t.Fatalf("preview chainDns: %+v", preview.ChainDNS)
	}
}
