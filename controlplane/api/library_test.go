package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func idText(id ID) string { return strconv.FormatInt(int64(id), 10) }

type libraryProfile struct {
	ID            ID     `json:"id"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	NodeCount     ID     `json:"nodeCount"`
	InfoUpload    *ID    `json:"infoUpload"`
	InfoDownload  *ID    `json:"infoDownload"`
	InfoTotal     *ID    `json:"infoTotal"`
	InfoExpire    *ID    `json:"infoExpire"`
	LastUpdatedAt *ID    `json:"lastUpdatedAt"`
	LastError     string `json:"lastError"`
	SoloNode      *ID    `json:"soloNode"`
}

type libraryNode struct {
	ID        ID     `json:"id"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	InLibrary bool   `json:"inLibrary"`
}

type libraryDetail struct {
	Nodes    []libraryNode `json:"nodes"`
	OwnNodes []libraryNode `json:"ownNodes"`
}

func detailOf(t *testing.T, s *Server, id ID) libraryDetail {
	t.Helper()
	var d libraryDetail
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+idText(id), nil, http.StatusOK, &d)
	return d
}

func previewNames(t *testing.T, s *Server, id ID) []string {
	t.Helper()
	var p struct {
		Nodes []struct {
			Name string `json:"name"`
		} `json:"nodes"`
	}
	call(t, s, http.MethodPost, "/v1/compile/preview", map[string]any{"profileId": id}, http.StatusOK, &p)
	var out []string
	for _, n := range p.Nodes {
		out = append(out, n.Name)
	}
	return out
}

func TestLibraryPicksOwnNodesAndSoloNodeCompile(t *testing.T) {
	s, _ := testAPI(t)
	const yaml = "proxies:\n  - {name: SubA, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
		"  - {name: SubB, type: ss, server: b.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n"
	var sub libraryProfile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Airport", "content": []byte(yaml)}, http.StatusCreated, &sub)

	var first, second libraryView
	call(t, s, http.MethodPost, "/v1/library/ensure", nil, http.StatusOK, &first)
	call(t, s, http.MethodPost, "/v1/library/ensure", nil, http.StatusOK, &second)
	if first.LibraryID == 0 || first.LibraryID != second.LibraryID {
		t.Fatalf("ensure is not idempotent: %v then %v", first.LibraryID, second.LibraryID)
	}
	lib := first.LibraryID
	var list []libraryProfile
	call(t, s, http.MethodGet, "/v1/profiles", nil, http.StatusOK, &list)
	libraries := 0
	for _, p := range list {
		if p.Kind == "library" {
			libraries++
		}
	}
	if libraries != 1 {
		t.Fatalf("want one library: %+v", list)
	}

	subNodes := detailOf(t, s, sub.ID).Nodes
	call(t, s, http.MethodPost, "/v1/library/picks", map[string]any{"nodeId": subNodes[1].ID}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/library/picks", map[string]any{"nodeId": "999999"}, http.StatusNotFound, nil)

	var imported struct {
		LibraryID ID       `json:"libraryId"`
		NodeIDs   []ID     `json:"nodeIds"`
		Warnings  []string `json:"warnings"`
	}
	links := "ss://aes-128-gcm:synthetic@own1.invalid:8388#Own1\nvless://not-a-link\nss://aes-128-gcm:synthetic@own2.invalid:8388#Own2\n"
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": links, "pick": true}, http.StatusOK, &imported)
	if imported.LibraryID != lib || len(imported.NodeIDs) != 2 || len(imported.Warnings) != 1 || !bytes.Contains([]byte(imported.Warnings[0]), []byte("line 2")) {
		t.Fatalf("one bad line must not block the others: %+v", imported)
	}
	if bytes.Contains([]byte(imported.Warnings[0]), []byte("not-a-link")) {
		t.Fatalf("warning repeats the link: %q", imported.Warnings[0])
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": "vless://broken"}, http.StatusUnprocessableEntity, nil)

	if got := previewNames(t, s, lib); len(got) != 3 || got[0] != "SubB" || got[1] != "Own1" || got[2] != "Own2" {
		t.Fatalf("library compiles its picks in order: %v", got)
	}
	order := []ID{imported.NodeIDs[1], subNodes[1].ID, imported.NodeIDs[0]}
	call(t, s, http.MethodPut, "/v1/library/picks/order", map[string]any{"nodeIds": order}, http.StatusOK, nil)
	call(t, s, http.MethodPut, "/v1/library/picks/order", map[string]any{"nodeIds": order[:2]}, http.StatusBadRequest, nil)
	if got := previewNames(t, s, lib); got[0] != "Own2" || got[1] != "SubB" || got[2] != "Own1" {
		t.Fatalf("reordered library: %v", got)
	}

	// 仅导入: an own node outside the library still lists, and can run alone.
	var alone struct {
		NodeIDs []ID `json:"nodeIds"`
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": "socks5://u:p@own3.invalid:1080#Own3"}, http.StatusOK, &alone)
	d := detailOf(t, s, lib)
	if len(d.Nodes) != 3 || len(d.OwnNodes) != 3 || d.OwnNodes[2].Name != "Own3" || d.OwnNodes[2].InLibrary || !d.OwnNodes[0].InLibrary {
		t.Fatalf("library detail: %+v", d)
	}
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": lib, "soloNode": alone.NodeIDs[0]}, http.StatusOK, nil)
	if got := previewNames(t, s, lib); len(got) != 1 || got[0] != "Own3" {
		t.Fatalf("a solo node runs alone: %v", got)
	}
	call(t, s, http.MethodGet, "/v1/profiles", nil, http.StatusOK, &list)
	for _, p := range list {
		if p.Kind == "library" && (p.SoloNode == nil || *p.SoloNode != alone.NodeIDs[0] || p.NodeCount != 3) {
			t.Fatalf("listed library: %+v", p)
		}
	}
	// Only an own node of the library can run alone, and only the library.
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": lib, "soloNode": subNodes[0].ID}, http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": sub.ID, "soloNode": imported.NodeIDs[0]}, http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":"`+idText(lib)+`","soloNode":null}`), http.StatusOK, nil)
	if got := previewNames(t, s, lib); len(got) != 3 {
		t.Fatalf("clearing the solo node runs the whole library: %v", got)
	}

	call(t, s, http.MethodDelete, "/v1/library/picks/"+idText(subNodes[1].ID), nil, http.StatusOK, nil)
	call(t, s, http.MethodDelete, "/v1/library/picks/"+idText(subNodes[1].ID), nil, http.StatusNotFound, nil)
	call(t, s, http.MethodPost, "/v1/library/picks/"+idText(subNodes[1].ID), nil, http.StatusMethodNotAllowed, nil)
	if got := previewNames(t, s, lib); len(got) != 2 {
		t.Fatalf("unpicked node still compiled: %v", got)
	}
}

// A node picked in the library is saved as the exit of the whole library,
// also while one own node runs alone and through nested groups.
func TestSetExitSavesThePathThroughTheLibrary(t *testing.T) {
	s, store := openPersistenceServer(t)
	var sub libraryProfile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Airport", "content": []byte(`
proxies: [{name: SubA, type: ss, server: a.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}]
proxy-groups:
  - {name: Main, type: select, proxies: [DIRECT, Region]}
  - {name: Region, type: url-test, url: "http://u.invalid", interval: 300, proxies: [SubA]}
rules: ["MATCH,Main"]
`)}, http.StatusCreated, &sub)
	var imported struct {
		LibraryID ID   `json:"libraryId"`
		NodeIDs   []ID `json:"nodeIds"`
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"pick": true,
		"content": "ss://aes-128-gcm:synthetic@own1.invalid:8388#Own1\nss://aes-128-gcm:synthetic@own2.invalid:8388#Own2\n"}, http.StatusOK, &imported)
	lib, own1, own2 := imported.LibraryID, imported.NodeIDs[0], imported.NodeIDs[1]
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": lib, "soloNode": own1, "ruleSource": "borrow:" + idText(sub.ID)}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/selections/exit", map[string]any{"profileId": lib, "nodeId": own2}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/selections/exit", map[string]any{"profileId": lib, "nodeId": detailOf(t, s, sub.ID).Nodes[0].ID}, http.StatusConflict, nil)

	var plan struct {
		Nodes      []struct{ Name string } `json:"nodes"`
		Selections map[string]struct {
			Member string `json:"member"`
			Fixed  bool   `json:"fixed"`
		} `json:"selections"`
		PrimaryGroup string `json:"primaryGroup"`
	}
	preview := func() {
		t.Helper()
		plan.Selections, plan.Nodes = nil, nil
		call(t, s, http.MethodPost, "/v1/compile/preview", map[string]any{"profileId": lib}, http.StatusOK, &plan)
	}
	if preview(); len(plan.Nodes) != 1 || plan.PrimaryGroup == "Main" || plan.Selections[plan.PrimaryGroup].Member != "Own1" {
		t.Fatalf("alone: %+v", plan)
	}
	honors := func(want bool) {
		t.Helper()
		cand, err := s.settings.Plan(t.Context(), store, int64(lib))
		if err != nil || cand.HonorsBinding != want {
			t.Fatalf("a bound group counts: %v, want %v (%v)", cand.HonorsBinding, want, err)
		}
	}
	honors(false)
	call(t, s, http.MethodPut, "/v1/settings", map[string]any{"ownNodeRules": "library"}, http.StatusOK, nil)
	honors(true)
	if preview(); len(plan.Nodes) != 1 || plan.PrimaryGroup != "Main" || plan.Selections["Region"].Member != "Own1" {
		t.Fatalf("alone on the library's rules: %+v", plan)
	}
	call(t, s, http.MethodPut, "/v1/settings", map[string]any{"ownNodeRules": "template:gfw"}, http.StatusOK, nil)
	if preview(); plan.PrimaryGroup != "节点选择" || plan.Selections["节点选择"].Member != "Own1" {
		t.Fatalf("alone on the GFW list: %+v", plan)
	}
	call(t, s, http.MethodPut, "/v1/settings", map[string]any{"ownNodeRules": "template:none"}, http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":"`+idText(lib)+`","soloNode":null}`), http.StatusOK, nil)
	if preview(); len(plan.Nodes) != 2 || plan.Selections["Main"].Member != "Region" || plan.Selections["Region"].Member != "Own2" || !plan.Selections["Region"].Fixed {
		t.Fatalf("whole library: %+v", plan)
	}
}

func TestLibraryCannotBeDeleted(t *testing.T) {
	s, store := testAPI(t)
	var lib libraryView
	call(t, s, http.MethodPost, "/v1/library/ensure", nil, http.StatusOK, &lib)
	err := store.DeleteProfile(t.Context(), int64(lib.LibraryID))
	if !errors.Is(err, catalog.ErrLibraryProtected) {
		t.Fatalf("deleting the library: %v", err)
	}
	rec := httptest.NewRecorder()
	editError(rec, err)
	if rec.Code != http.StatusConflict || !bytes.Contains(rec.Body.Bytes(), []byte("LibraryProtected")) {
		t.Fatalf("library deletion answered %d %s", rec.Code, rec.Body)
	}
	var list []libraryProfile
	call(t, s, http.MethodGet, "/v1/profiles", nil, http.StatusOK, &list)
	if len(list) != 1 || list[0].Kind != "library" || list[0].Name != "节点库" {
		t.Fatalf("library after a refused delete: %+v", list)
	}
}

func TestProfilesListCarriesUsageExpiryAndNodeCount(t *testing.T) {
	s, store := testAPI(t)
	err := store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO profiles(id,kind,name,url,info_upload,info_download,info_total,info_expire,web_page_url,last_updated_at,last_error)
            VALUES(9007199254740993,'subscription','Airport','https://example.invalid/s',1024,2048,9007199254740995,1893456000,'https://panel.invalid',1700000000000,'FetchFailed')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO nodes(owner_profile,source,type,upstream_name,fp_full,fp_core)
            VALUES(9007199254740993,'subscription','ss','A','f1','c1'),(9007199254740993,'subscription','ss','B','f2','c2')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	raw := call(t, s, http.MethodGet, "/v1/profiles", nil, http.StatusOK, nil)
	for _, text := range []string{`"id":"9007199254740993"`, `"kind":"subscription"`, `"nodeCount":"2"`, `"infoUpload":"1024"`,
		`"infoDownload":"2048"`, `"infoTotal":"9007199254740995"`, `"infoExpire":"1893456000"`, `"lastUpdatedAt":"1700000000000"`,
		`"webPage":"https://panel.invalid"`, `"lastError":"FetchFailed"`, `"soloNode":null`} {
		if !bytes.Contains(raw, []byte(text)) {
			t.Fatalf("profile list lacks %s: %s", text, raw)
		}
	}
	if bytes.Contains(raw, []byte("example.invalid")) {
		t.Fatalf("profile list disclosed the URL: %s", raw)
	}
}

func TestHelloListsLibraryOperations(t *testing.T) {
	s, _ := testAPI(t)
	var hello struct {
		Operations []string `json:"operations"`
	}
	call(t, s, http.MethodGet, "/v1/hello", nil, http.StatusOK, &hello)
	for _, op := range []string{"library.ensure", "library.import", "library.pick", "library.unpick", "library.reorder", "library.node", "node.detail", "node.delete", "node.export"} {
		if !slices.Contains(hello.Operations, op) {
			t.Errorf("hello lacks %s: %v", op, hello.Operations)
		}
	}
}

type importPreview struct {
	Nodes   []importPreviewNode `json:"nodes"`
	Failed  []string            `json:"failed"`
	Ignored []string            `json:"ignored"`
}

func TestImportPreviewListsWhatAConfigLoses(t *testing.T) {
	s, _ := testAPI(t)
	for name, c := range map[string]struct {
		content string
		want    []string
	}{
		"xray": {`{"routing":{"rules":[]},"dns":{},"outbounds":[
			{"protocol":"freedom","tag":"direct"},{"protocol":"blackhole"},
			{"protocol":"socks","tag":"P","settings":{"servers":[{"address":"p.invalid","port":1080}]}}]}`,
			[]string{"dns", "freedom (direct)", "blackhole", "routing"}},
		"sing-box": {`{"route":{},"outbounds":[{"type":"direct","tag":"direct"},{"type":"socks","tag":"P","server":"p.invalid","server_port":1080}]}`,
			[]string{"direct", "route"}},
		"links": {"ss://aes-128-gcm:synthetic@own.invalid:8388#Own", nil},
	} {
		var p importPreview
		call(t, s, http.MethodPost, "/v1/library/preview", map[string]any{"content": c.content}, http.StatusOK, &p)
		if len(p.Nodes) != 1 || !slices.Equal(p.Ignored, c.want) {
			t.Errorf("%s: %d nodes, ignored %q, want %q", name, len(p.Nodes), p.Ignored, c.want)
		}
	}
}

func TestImportPreviewNamesNewDuplicateAndFailedItems(t *testing.T) {
	s, store := testAPI(t)
	const known = "ss://aes-128-gcm:synthetic@own1.invalid:8388#Known\n"
	content := known + "vless://not-a-link\nss://aes-128-gcm:synthetic@own2.invalid:8388#New\nss://aes-128-gcm:synthetic@own2.invalid:8388#Again\n"
	preview := func(content string) (p importPreview) {
		t.Helper()
		call(t, s, http.MethodPost, "/v1/library/preview", map[string]any{"content": content}, http.StatusOK, &p)
		return p
	}

	// Before the library exists everything is new, and a preview stores nothing.
	if p := preview(known); len(p.Nodes) != 1 || p.Nodes[0].DuplicateOf != nil {
		t.Fatalf("a first node is new: %+v", p)
	}
	profiles, err := store.Profiles(t.Context())
	if err != nil || len(profiles) != 0 {
		t.Fatalf("the preview wrote to the catalog: %+v %v", profiles, err)
	}

	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": known}, http.StatusOK, nil)
	p := preview(content)
	if len(p.Nodes) != 3 || len(p.Failed) != 1 {
		t.Fatalf("items: %+v", p)
	}
	if d := p.Nodes[0].DuplicateOf; d == nil || *d != "Known" {
		t.Fatalf("a node already imported: %+v", p.Nodes[0])
	}
	if p.Nodes[1].DuplicateOf != nil || p.Nodes[1].Type != "ss" {
		t.Fatalf("a new node: %+v", p.Nodes[1])
	}
	if d := p.Nodes[2].DuplicateOf; d == nil || *d != "New" {
		t.Fatalf("a node repeated in the text: %+v", p.Nodes[2])
	}
	if !strings.Contains(p.Failed[0], "line 2") || strings.Contains(p.Failed[0], "not-a-link") {
		t.Fatalf("the reason names the line, not the link: %q", p.Failed[0])
	}

	// With nothing usable, each line still says why.
	if p := preview("vless://broken\nss://broken\n"); len(p.Nodes) != 0 || len(p.Failed) != 2 {
		t.Fatalf("only bad lines: %+v", p)
	}
	call(t, s, http.MethodPost, "/v1/library/preview", map[string]any{"content": " "}, http.StatusUnprocessableEntity, nil)
}

func TestImportIntoGroupsIsAllOrNothing(t *testing.T) {
	s, store := testAPI(t)
	const yaml = "proxies:\n  - {name: Up, type: ss, server: up.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
		"proxy-groups:\n  - {name: G, type: select, proxies: [Up]}\n  - {name: H, type: select, proxies: [Up]}\nrules: [\"MATCH,G\"]\n"
	var sub Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Sub", "content": []byte(yaml)}, http.StatusCreated, &sub)
	const link = "ss://aes-128-gcm:synthetic@own.invalid:8388#Own"
	request := map[string]any{"content": link, "profileId": sub.ID, "groups": []string{"G", "H"}}

	// The second import finds the node already there and in both groups.
	for range 2 {
		call(t, s, http.MethodPost, "/v1/library/import", request, http.StatusOK, nil)
		additions, err := store.Additions(t.Context(), int64(sub.ID))
		if err != nil || len(additions) != 2 || additions[0].GroupName != "G" || additions[1].GroupName != "H" {
			t.Fatalf("additions: %+v %v", additions, err)
		}
	}
	if names := previewNames(t, s, sub.ID); !slices.Contains(names, "Own") {
		t.Fatalf("the profile does not run the node: %v", names)
	}

	const other = "ss://aes-128-gcm:synthetic@other.invalid:8388#Other"
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": other, "profileId": "999", "groups": []string{"G"}}, http.StatusNotFound, nil)
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": other, "groups": []string{"G"}}, http.StatusBadRequest, nil)
	var p importPreview
	call(t, s, http.MethodPost, "/v1/library/preview", map[string]any{"content": other}, http.StatusOK, &p)
	if len(p.Nodes) != 1 || p.Nodes[0].DuplicateOf != nil {
		t.Fatalf("a refused import kept the node: %+v", p)
	}
}

// Trojan without TLS never runs on mihomo, and Xray takes it only inside a
// private network: the import says so rather than keeping a dead node.
func TestImportRefusesPlainTrojanOnThePublicInternet(t *testing.T) {
	s, _ := testAPI(t)
	link := func(host string) string { return "trojan://synthetic@" + host + ":443?security=none&type=tcp#T" }
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": link("203.0.113.7")}, http.StatusUnprocessableEntity, nil)
	var preview struct {
		Nodes  []struct{ Name string }
		Failed []string
	}
	call(t, s, http.MethodPost, "/v1/library/preview", map[string]any{"content": link("203.0.113.7") + "\n" + link("192.168.1.2")}, http.StatusOK, &preview)
	if len(preview.Nodes) != 1 || len(preview.Failed) != 1 || !strings.Contains(preview.Failed[0], "Trojan") {
		t.Fatalf("preview = %+v", preview)
	}
	var imported struct {
		LibraryID ID `json:"libraryId"`
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": link("192.168.1.2"), "pick": true}, http.StatusOK, &imported)
	if got := previewNames(t, s, imported.LibraryID); len(got) != 1 || got[0] != "T" {
		t.Fatalf("nodes that run = %v", got)
	}
}
