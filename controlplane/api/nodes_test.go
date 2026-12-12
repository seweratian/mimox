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

// syntheticCA is a self-signed certificate made for the test run.
func syntheticCA(t *testing.T) string {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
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
	ovpn := map[string]any{"name": "O", "type": "openvpn", "server": "vpn.invalid", "port": 1194, "ca": syntheticCA(t), "username": "u",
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
	})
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
	derived["mux"] = map[string]any{"enabled": false}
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
