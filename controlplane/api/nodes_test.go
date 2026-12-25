package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

// Synthetic key material: well-formed, never real.
var (
	nodeTestReality = base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("\x21", 32)))
)

type createdNode struct {
	LibraryID ID     `json:"libraryId"`
	NodeID    ID     `json:"nodeId"`
	Engine    string `json:"engine"`
}

type editorNode struct {
	ID            ID             `json:"id"`
	Source        string         `json:"source"`
	Engine        string         `json:"engine"`
	NeedsReview   bool           `json:"needsReview"`
	InLibrary     bool           `json:"inLibrary"`
	MihomoSpec    map[string]any `json:"mihomoSpec"`
	XrayOutbound  map[string]any `json:"xrayOutbound"`
	UserPatch     map[string]any `json:"userPatch"`
	UsableEngines []string       `json:"usableEngines"`
}

type ovpnMaterial struct{ CA, Cert, Key, StrangerKey string }

// openVPNMaterial makes a CA, a client certificate it signed, the client
// key and an unrelated key, all for this test run.
func openVPNMaterial(t *testing.T) ovpnMaterial {
	t.Helper()
	newKey := func() *ecdsa.PrivateKey {
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	encodeKey := func(k *ecdsa.PrivateKey) string {
		der, err := x509.MarshalPKCS8PrivateKey(k)
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	}
	caKey, clientKey := newKey(), newKey()
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &clientKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return ovpnMaterial{
		CA:   string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		Cert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})),
		Key:  encodeKey(clientKey), StrangerKey: encodeKey(newKey()),
	}
}

func realityNode() map[string]any {
	return map[string]any{"name": "Edge", "type": "vless", "server": "edge.invalid", "port": 443,
		"uuid": "11111111-2222-4333-8444-555555555555", "flow": "xtls-rprx-vision", "tls": true,
		"servername": "www.example.invalid", "client-fingerprint": "chrome",
		"reality-opts": map[string]any{"public-key": nodeTestReality, "short-id": "0123abcd"}}
}

func nodeOf(t *testing.T, s *Server, id ID) editorNode {
	t.Helper()
	var n editorNode
	raw := call(t, s, http.MethodPost, "/v1/nodes/detail", map[string]any{"nodeId": id}, http.StatusOK, &n)
	if !strings.Contains(string(raw), `"id":"`+idText(id)+`"`) {
		t.Fatalf("node IDs must be decimal strings: %s", raw)
	}
	return n
}

func TestOwnNodeCreateEditExportDelete(t *testing.T) {
	s, _ := testAPI(t)
	var created createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode(), "pick": true}, http.StatusCreated, &created)
	if created.NodeID == 0 || created.Engine != "auto" {
		t.Fatalf("create: %+v", created)
	}
	n := nodeOf(t, s, created.NodeID)
	if n.Source != "user" || !n.InLibrary || n.XrayOutbound == nil || !slices.Equal(n.UsableEngines, []string{"mihomo", "xray"}) || n.MihomoSpec["uuid"] == nil {
		t.Fatalf("detail: %+v", n)
	}

	// A front proxy clears Xray and moves auto:xray back to auto.
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": created.NodeID, "engine": "auto:xray"}, http.StatusOK, nil)
	front := map[string]any{"x-front-proxy": map[string]any{"type": "socks5", "server": "front.invalid", "port": 1080}}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": created.NodeID, "userPatch": front}, http.StatusOK, nil)
	n = nodeOf(t, s, created.NodeID)
	if n.XrayOutbound != nil || n.Engine != "auto" || !slices.Equal(n.UsableEngines, []string{"mihomo"}) {
		t.Fatalf("a front proxy must leave no Xray outbound: %+v", n)
	}
	var fault Error
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": created.NodeID, "engine": "xray"}, http.StatusBadRequest, &fault)
	if fault.Code != "InvalidRequest" || !strings.Contains(fault.Message, "x-front-proxy") {
		t.Fatalf("Xray with a front proxy: %+v", fault)
	}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": created.NodeID, "userPatch": map[string]any{"x-front-proxy": map[string]any{"type": "socks5", "server": "front.invalid", "port": 1080, "tls": true}}}, http.StatusBadRequest, nil)
	// Clearing the patch restores Xray.
	call(t, s, http.MethodPost, "/v1/nodes/update", json.RawMessage(`{"nodeId":"`+idText(created.NodeID)+`","userPatch":null,"engine":"xray"}`), http.StatusOK, nil)
	if n = nodeOf(t, s, created.NodeID); n.XrayOutbound == nil || n.Engine != "xray" || n.UserPatch != nil {
		t.Fatalf("clearing the patch: %+v", n)
	}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": created.NodeID, "needsReview": true}, http.StatusBadRequest, nil)

	var exported struct {
		Link       string   `json:"link"`
		YAML       string   `json:"yaml"`
		LostFields []string `json:"lostFields"`
	}
	call(t, s, http.MethodPost, "/v1/nodes/export", map[string]any{"nodeId": created.NodeID}, http.StatusOK, &exported)
	if !strings.HasPrefix(exported.Link, "vless://") || !strings.Contains(exported.Link, "security=reality") ||
		!strings.Contains(exported.YAML, "proxies:") || exported.LostFields == nil {
		t.Fatalf("export: %+v", exported)
	}

	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": created.LibraryID, "soloNode": created.NodeID}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/nodes/delete", map[string]any{"nodeId": created.NodeID}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/nodes/detail", map[string]any{"nodeId": created.NodeID}, http.StatusNotFound, nil)
	var detail struct {
		Profile struct {
			SoloNode *ID `json:"soloNode"`
		} `json:"profile"`
		Nodes []libraryNode `json:"nodes"`
	}
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+idText(created.LibraryID), nil, http.StatusOK, &detail)
	if detail.Profile.SoloNode != nil || len(detail.Nodes) != 0 {
		t.Fatalf("delete must clear the solo node and the pick: %+v", detail)
	}
}

func TestCreateOwnNodeRejectsIllegalCombinations(t *testing.T) {
	s, _ := testAPI(t)
	hy := map[string]any{"name": "H", "type": "hysteria2", "server": "h.invalid", "port": 443, "password": "synthetic",
		"reality-opts": map[string]any{"public-key": nodeTestReality}}
	vless := realityNode()
	vless["ports"] = "20000-30000"
	hop := map[string]any{"name": "H", "type": "hysteria2", "server": "h.invalid", "port": 443, "password": "synthetic", "ports": "20000-30000", "hop-interval": 30}
	ovpn := map[string]any{"name": "O", "type": "openvpn", "server": "vpn.invalid", "port": 1194, "ca": openVPNMaterial(t).CA, "username": "u",
		"tls-crypt": "-----BEGIN OpenVPN Static key V1-----\ntop-secret-material\n-----END OpenVPN Static key V1-----"}
	frontOnXray := realityNode()
	frontOnXray["dialer-proxy"] = "Front"
	for name, body := range map[string]map[string]any{
		"hy2+reality":         {"mihomoSpec": hy},
		"vless+port hopping":  {"mihomoSpec": vless},
		"numeric hop":         {"mihomoSpec": hop},
		"malformed OpenVPN":   {"mihomoSpec": ovpn},
		"front proxy on xray": {"mihomoSpec": frontOnXray, "engine": "xray"},
		"unknown engine":      {"mihomoSpec": realityNode(), "engine": "fastest"},
	} {
		var fault Error
		call(t, s, http.MethodPost, "/v1/library/node", body, http.StatusBadRequest, &fault)
		if strings.Contains(fault.Message, "top-secret") || strings.Contains(fault.Message, nodeTestReality) {
			t.Errorf("%s: error leaks key material: %q", name, fault.Message)
		}
	}
	var fault Error
	sub := `proxies:
  - {name: Up, type: ss, server: up.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}
`
	var profile libraryProfile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Sub", "content": []byte(sub)}, http.StatusCreated, &profile)
	up := detailOf(t, s, profile.ID).Nodes[0]
	call(t, s, http.MethodPost, "/v1/nodes/delete", map[string]any{"nodeId": up.ID}, http.StatusConflict, &fault)
	if fault.Code != "NotOwnNode" {
		t.Fatalf("deleting a subscription node: %+v", fault)
	}
}

func TestDeletingTheRunningSoloNodeIsProfileInUse(t *testing.T) {
	s, store := testAPI(t)
	var created createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode()}, http.StatusCreated, &created)
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": created.LibraryID, "soloNode": created.NodeID}, http.StatusOK, nil)
	coord, err := session.Open(t.Context(), &memoryJournal{}, &testDriver{}, store.Epoch, func(context.Context, int64) (session.Candidate, error) {
		return session.Candidate{PlanID: "fixture"}, nil
	}, NewSelectionPersister(store), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	s.coordinator = coord
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if err := coord.Shutdown(ctx); err != nil {
			t.Error(err)
		}
	})
	request := session.Request{ClientID: "test", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: created.LibraryID}}
	call(t, s, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	if receipt := getTerminal(t, s, request); receipt.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", receipt)
	}
	var fault Error
	call(t, s, http.MethodPost, "/v1/nodes/delete", map[string]any{"nodeId": created.NodeID}, http.StatusConflict, &fault)
	if fault.Code != "ProfileInUse" {
		t.Fatalf("deleting the running solo node: %+v", fault)
	}
}

func TestImportFormatsThroughTheLibrary(t *testing.T) {
	s, _ := testAPI(t)
	var imported struct {
		NodeIDs  []ID     `json:"nodeIds"`
		Warnings []string `json:"warnings"`
	}
	singbox := `{"outbounds":[{"type":"trojan","tag":"T","server":"t.invalid","server_port":443,"password":"synthetic"},{"type":"direct","tag":"d"}]}`
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": singbox, "pick": true}, http.StatusOK, &imported)
	if len(imported.NodeIDs) != 1 {
		t.Fatalf("sing-box import: %+v", imported)
	}
	if n := nodeOf(t, s, imported.NodeIDs[0]); n.XrayOutbound == nil || n.MihomoSpec["type"] != "trojan" {
		t.Fatalf("a sing-box node Xray can run gets its outbound: %+v", n)
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": "client\nremote vpn.invalid 1194\n<ca>\nnot pem\n</ca>\n"}, http.StatusUnprocessableEntity, nil)
}

func TestImportSendsAndKeepsTheUserAgent(t *testing.T) {
	s, _ := testAPI(t)
	var agents []string
	subscription := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents = append(agents, r.UserAgent())
		_, _ = w.Write([]byte("proxies:\n  - {name: A, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n"))
	}))
	defer subscription.Close()
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{Content: []byte("proxies: []\n"), UserAgent: "x"}, http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: subscription.URL, UserAgent: "bad\nagent"}, http.StatusBadRequest, nil)
	var profile Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: subscription.URL, UserAgent: " v2rayN/7 "}, http.StatusCreated, &profile)
	call(t, s, http.MethodPost, "/v1/profiles/refresh", ProfileRequest{ProfileID: profile.ID}, http.StatusOK, nil)
	if len(agents) != 2 || agents[0] != "v2rayN/7" || agents[1] != "v2rayN/7" {
		t.Fatalf("user agent on import and refresh: %q", agents)
	}
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: subscription.URL}, http.StatusCreated, nil)
	if agents[2] != "clash.meta" {
		t.Fatalf("default user agent: %q", agents)
	}
}

func TestRefreshReportsPatchedNodesForReview(t *testing.T) {
	s, _ := testAPI(t)
	var server atomic.Value
	server.Store("a.invalid")
	subscription := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("proxies:\n  - {name: A, type: ss, server: " + server.Load().(string) + ", port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
			"  - {name: B, type: ss, server: b.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n"))
	}))
	defer subscription.Close()
	var profile Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: subscription.URL}, http.StatusCreated, &profile)
	nodes := detailOf(t, s, profile.ID).Nodes
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": nodes[0].ID, "userPatch": map[string]any{"udp": false}}, http.StatusOK, nil)

	var report refreshView
	call(t, s, http.MethodPost, "/v1/profiles/refresh", ProfileRequest{ProfileID: profile.ID}, http.StatusOK, &report)
	if report.ReviewCount != 0 || report.Matched != 2 {
		t.Fatalf("an unchanged upstream needs no review: %+v", report)
	}
	server.Store("a2.invalid")
	raw := call(t, s, http.MethodPost, "/v1/profiles/refresh", ProfileRequest{ProfileID: profile.ID}, http.StatusOK, &report)
	if report.ReviewCount != 1 || len(report.ReviewNodeIDs) != 1 || report.ReviewNodeIDs[0] != nodes[0].ID || !strings.Contains(string(raw), `"reviewNodeIds":["`) {
		t.Fatalf("a patched node whose upstream changed needs review: %s", raw)
	}
	if n := nodeOf(t, s, nodes[0].ID); !n.NeedsReview || n.UserPatch["udp"] != false {
		t.Fatalf("the patch is kept and the node flagged: %+v", n)
	}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": nodes[0].ID, "needsReview": false}, http.StatusOK, nil)
	if n := nodeOf(t, s, nodes[0].ID); n.NeedsReview {
		t.Fatalf("confirming must clear the flag: %+v", n)
	}
}

func TestPatchAndXrayOutboundBoundaries(t *testing.T) {
	s, _ := testAPI(t)
	var created createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode()}, http.StatusCreated, &created)
	derived := nodeOf(t, s, created.NodeID).XrayOutbound
	derived["streamSettings"].(map[string]any)["sockopt"] = map[string]any{"tcpNoDelay": true}
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode(), "xrayOutbound": derived}, http.StatusCreated, nil)
	settings := derived["settings"].(map[string]any)
	user := settings["vnext"].([]any)[0].(map[string]any)["users"].([]any)[0].(map[string]any)
	user["id"] = "99999999-2222-4333-8444-555555555555"
	var fault Error
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": realityNode(), "xrayOutbound": derived}, http.StatusBadRequest, &fault)
	if !strings.Contains(fault.Message, "users.0.id") || strings.Contains(fault.Message, "99999999") {
		t.Fatalf("a conflicting xrayOutbound names the path only: %+v", fault)
	}

	sub := "proxies:\n  - {name: Up, type: ss, server: up.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n"
	var profile libraryProfile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Sub", "content": []byte(sub)}, http.StatusCreated, &profile)
	up := detailOf(t, s, profile.ID).Nodes[0].ID
	for _, patch := range []map[string]any{
		{"type": "trojan"},
		{"x-internal": true},
		{"x-front-proxy": map[string]any{"type": "ftp", "server": "front.invalid", "port": 21}},
		{"x-front-proxy": map[string]any{"type": "socks5", "server": "front.invalid", "port": 1080, "password": 7}},
	} {
		call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": up, "userPatch": patch}, http.StatusBadRequest, nil)
	}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": up, "userPatch": map[string]any{
		"x-front-proxy": map[string]any{"type": "http", "server": "front.invalid", "port": 3128, "tls": true}}}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": up, "userPatch": map[string]any{"x-front-proxy": nil}}, http.StatusOK, nil)
}

// previewSolo compiles the library running node id alone.
func previewSolo(t *testing.T, s *Server, lib, id ID, status int) {
	t.Helper()
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": lib, "soloNode": id}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: lib}, status, nil)
}

func TestOpenVPNNeedsCredentialsToRun(t *testing.T) {
	s, _ := testAPI(t)
	m := openVPNMaterial(t)
	base := map[string]any{"name": "VPN", "type": "openvpn", "server": "vpn.invalid", "port": 1194, "proto": "udp", "ca": m.CA}
	with := func(extra map[string]any) map[string]any {
		out := maps.Clone(base)
		maps.Copy(out, extra)
		return out
	}
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": base}, http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": with(map[string]any{"cert": m.Cert, "key": m.StrangerKey})}, http.StatusBadRequest, nil)
	var leafAsCA Error
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": with(map[string]any{"ca": m.Cert, "username": "u"})}, http.StatusBadRequest, &leafAsCA)
	if !strings.Contains(leafAsCA.Message, "not a CA") {
		t.Fatalf("a leaf certificate as CA: %+v", leafAsCA)
	}
	for _, extra := range []map[string]any{{"username": "u", "password": "synthetic"}, {"cert": m.Cert, "key": m.Key}} {
		var created createdNode
		call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": with(extra)}, http.StatusCreated, &created)
		previewSolo(t, s, created.LibraryID, created.NodeID, http.StatusOK)
	}
}

func TestImportedOpenVPNWithoutCredentialsWaitsForReview(t *testing.T) {
	s, _ := testAPI(t)
	m := openVPNMaterial(t)
	profile := func(extra string) string {
		return "client\ndev tun\nproto udp\nremote vpn.invalid 1194\nauth-user-pass\n<ca>\n" + m.CA + "</ca>\n" + extra
	}
	type imported struct {
		LibraryID ID       `json:"libraryId"`
		NodeIDs   []ID     `json:"nodeIds"`
		Warnings  []string `json:"warnings"`
	}
	var inline imported
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": profile("<auth-user-pass>\nuser\nsynthetic\n</auth-user-pass>\n")}, http.StatusOK, &inline)
	if n := nodeOf(t, s, inline.NodeIDs[0]); n.NeedsReview || len(inline.Warnings) != 0 {
		t.Fatalf("inline credentials need no review: %+v %q", n, inline.Warnings)
	}
	previewSolo(t, s, inline.LibraryID, inline.NodeIDs[0], http.StatusOK)

	var bare imported
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": profile("")}, http.StatusOK, &bare)
	id := bare.NodeIDs[0]
	if n := nodeOf(t, s, id); !n.NeedsReview || len(bare.Warnings) != 1 || !strings.Contains(bare.Warnings[0], "username") {
		t.Fatalf("bare auth-user-pass is stored for review with a warning: %+v %q", n, bare.Warnings)
	}
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": id, "needsReview": false}, http.StatusBadRequest, nil)
	previewSolo(t, s, bare.LibraryID, id, http.StatusUnprocessableEntity)
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": id, "needsReview": false,
		"userPatch": map[string]any{"username": "user", "password": "synthetic"}}, http.StatusOK, nil)
	if n := nodeOf(t, s, id); n.NeedsReview {
		t.Fatalf("credentials let the review clear: %+v", n)
	}
	previewSolo(t, s, bare.LibraryID, id, http.StatusOK)

	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": strings.Replace(profile(""), "auth-user-pass\n", "", 1)}, http.StatusUnprocessableEntity, nil)
}

func TestCreateWireGuardNeedsAllowedIPs(t *testing.T) {
	s, _ := testAPI(t)
	key := func(b byte) string {
		return base64.StdEncoding.EncodeToString([]byte(strings.Repeat(string(rune(b)), 32)))
	}
	wg := map[string]any{"name": "W", "type": "wireguard", "server": "wg.invalid", "port": 51820, "private-key": key(1), "public-key": key(2), "ip": "10.0.0.2"}
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": wg}, http.StatusBadRequest, nil)
	wg["allowed-ips"] = []any{}
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": wg}, http.StatusBadRequest, nil)
	wg["allowed-ips"] = []any{"0.0.0.0/0", "::/0"}
	var created createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": wg}, http.StatusCreated, &created)
	previewSolo(t, s, created.LibraryID, created.NodeID, http.StatusOK)
}

// The product path end to end over HTTP: import, edit with the API's own
// edit hook, and compile.
func TestImportEditPreviewOverHTTP(t *testing.T) {
	s, _ := testAPI(t)
	config := `{"outbounds":[
	  {"type":"trojan","tag":"T","server":"t.invalid","server_port":443,"password":"synthetic","tls":{"enabled":true,"server_name":"t.invalid"}},
	  {"type":"vless","tag":"V","server":"v.invalid","server_port":443,"uuid":"11111111-2222-4333-8444-555555555555",
	   "tls":{"enabled":true,"server_name":"v.invalid","alpn":["h2"]},"transport":{"type":"ws","path":"/ws"}}]}`
	var imported struct {
		LibraryID ID   `json:"libraryId"`
		NodeIDs   []ID `json:"nodeIds"`
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": config, "pick": true}, http.StatusOK, &imported)
	trojan, vless := imported.NodeIDs[0], imported.NodeIDs[1]
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": trojan, "remark": "Edge",
		"userPatch": map[string]any{"x-front-proxy": map[string]any{"type": "socks5", "server": "front.invalid", "port": 1080}}}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": trojan, "engine": "xray"}, http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": vless, "engine": "xray"}, http.StatusOK, nil)
	var preview previewView
	call(t, s, http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: imported.LibraryID}, http.StatusOK, &preview)
	names := map[string]bool{}
	for _, n := range preview.Nodes {
		names[n.Name] = true
		if strings.Contains(n.Name, "前置") {
			t.Errorf("preview lists the front proxy %q", n.Name)
		}
	}
	if !names["Edge"] || !names["V"] || !preview.XrayRequired {
		t.Fatalf("preview: %+v", preview)
	}
}

func TestReimportedOpenVPNKeepsItsReviewHonest(t *testing.T) {
	s, store := testAPI(t)
	m := openVPNMaterial(t)
	bare := "client\nproto udp\nremote vpn.invalid 1194\nauth-user-pass\n<ca>\n" + m.CA + "</ca>\n"
	importBare := func() ID {
		var out struct {
			NodeIDs []ID `json:"nodeIds"`
		}
		call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": bare}, http.StatusOK, &out)
		return out.NodeIDs[0]
	}
	id := importBare()
	// A row stored before the flag existed.
	sqlExec(t, store, `UPDATE nodes SET needs_review=0 WHERE id=?`, int64(id))
	if again := importBare(); again != id || !nodeOf(t, s, id).NeedsReview {
		t.Fatalf("a re-import without credentials flags the node again: %v %+v", again, nodeOf(t, s, id))
	}

	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": id, "needsReview": false,
		"userPatch": map[string]any{"username": "user", "password": "synthetic"}}, http.StatusOK, nil)
	if again := importBare(); again != id {
		t.Fatalf("re-import matched %v, want %v", again, id)
	}
	n := nodeOf(t, s, id)
	if n.NeedsReview || n.UserPatch["username"] != "user" {
		t.Fatalf("a re-import leaves a node the user completed alone: %+v", n)
	}
}
