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

	// 仅导入: an own node outside the library still lists, and can be preferred without dropping existing picks.
	var alone struct {
		NodeIDs []ID `json:"nodeIds"`
	}
	call(t, s, http.MethodPost, "/v1/library/import", map[string]any{"content": "socks5://u:p@own3.invalid:1080#Own3"}, http.StatusOK, &alone)
	d := detailOf(t, s, lib)
	if len(d.Nodes) != 3 || len(d.OwnNodes) != 3 || d.OwnNodes[2].Name != "Own3" || d.OwnNodes[2].InLibrary || !d.OwnNodes[0].InLibrary {
		t.Fatalf("library detail: %+v", d)
	}
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": lib, "soloNode": alone.NodeIDs[0]}, http.StatusOK, nil)
	if got := previewNames(t, s, lib); len(got) != 4 || got[0] != "Own2" || got[1] != "SubB" || got[2] != "Own1" || got[3] != "Own3" {
		t.Fatalf("preferred node preserves library: %v", got)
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
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO profiles(id,kind,name,url,info_upload,info_download,info_total,info_expire,last_updated_at,last_error)
            VALUES(9007199254740993,'subscription','Airport','https://example.invalid/s',1024,2048,9007199254740995,1893456000,1700000000000,'FetchFailed')`); err != nil {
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
		`"lastError":"FetchFailed"`, `"soloNode":null`} {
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
