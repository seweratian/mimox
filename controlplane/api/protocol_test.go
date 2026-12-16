package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestV1ProfileIDsAreExactDecimalStrings(t *testing.T) {
	const id = int64(9007199254740993)
	srv, store := testAPI(t)
	seed := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO profiles(id,kind,name) VALUES(?,'local_yaml','wide id')`, id)
		return err
	}
	if err := store.Write(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/v1/profiles", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("profile list returned HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if !bytes.Contains(rec.Body.Bytes(), []byte(`"id":"9007199254740993"`)) {
		t.Fatalf("ID was not encoded as a string: %s", rec.Body.String())
	}
	var profile ProfileRequest
	if err := json.Unmarshal([]byte(`{"profileId":"9007199254740993"}`), &profile); err != nil || int64(profile.ProfileID) != id {
		t.Fatalf("wide profile ID: %d %v", profile.ProfileID, err)
	}
	if err := json.Unmarshal([]byte(`{"profileId":9007199254740993}`), &profile); err == nil {
		t.Fatal("accepted numeric wire ID")
	}
	for _, wire := range []string{`"01"`, `"+1"`, `"1.0"`, `"9223372036854775808"`} {
		if err := json.Unmarshal([]byte(`{"profileId":`+wire+`}`), &profile); err == nil {
			t.Errorf("accepted noncanonical wire ID %s", wire)
		}
	}
}

func TestV1RejectsInvalidImportsBeforePublication(t *testing.T) {
	srv, _ := testAPI(t)
	valid := `proxies:
  - {name: Fixture, type: ss, server: relay.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}
proxy-groups:
  - {name: Group, type: select, proxies: [Fixture]}
rules: [MATCH,Group]
`
	invalid := strings.ReplaceAll(valid, "proxies: [Fixture]", "proxies: [Fixture") // not YAML
	reqBody, _ := json.Marshal(ImportRequest{Name: "broken", Content: []byte(invalid)})
	req := httptest.NewRequest(http.MethodPost, "/v1/profiles/import", bytes.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Fatalf("bad import returned HTTP %d %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/v1/profiles", nil)
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("import left a profile: %d %s", rec.Code, rec.Body.String())
	}
}

func TestV1RequiresBearerAndRejectsTrailingBody(t *testing.T) {
	srv, _ := testAPI(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/hello", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Fatalf("unauthenticated hello: %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/v1/compile/preview", strings.NewReader(`{"profileId":"1"}{}`))
	req.Header.Set("Authorization", "Bearer test-token")
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != 400 {
		t.Fatalf("trailing JSON: %d %s", rec.Code, rec.Body.String())
	}
}

func testAPI(t *testing.T) (*Server, *catalog.Store) {
	t.Helper()
	dir := t.TempDir()
	store, err := catalog.OpenStore(t.Context(), filepath.Join(dir, "catalog.db"), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	settings, err := OpenSettings(dir)
	if err != nil {
		t.Fatal(err)
	}
	return New(store, nil, settings, "test-token"), store
}

func TestV1RefreshValidatesAndKeepsLastAcceptedProfile(t *testing.T) {
	srv, _ := testAPI(t)
	const valid = `proxies:
  - {name: Fixture, type: ss, server: relay.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}
proxy-groups:
  - {name: Group, type: select, proxies: [Fixture]}
rules: ["MATCH,Group"]
`
	var broken atomic.Bool
	subscription := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body := valid
		if broken.Load() {
			body = strings.ReplaceAll(valid, "proxies: [Fixture]", "proxies: [Fixture") // not YAML
		}
		_, _ = w.Write([]byte(body))
	}))
	defer subscription.Close()
	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{URL: subscription.URL}, http.StatusCreated, &profile)
	request := ProfileRequest{ProfileID: profile.ID}
	var before, after previewView
	call(t, srv, http.MethodPost, "/v1/compile/preview", request, http.StatusOK, &before)
	broken.Store(true)
	call(t, srv, http.MethodPost, "/v1/profiles/refresh", request, http.StatusUnprocessableEntity, nil)
	call(t, srv, http.MethodPost, "/v1/compile/preview", request, http.StatusOK, &after)
	if before.PlanID == "" || before.PlanID != after.PlanID || before.CatalogEpoch != after.CatalogEpoch {
		t.Fatalf("rejected refresh changed published plan: before %+v, after %+v", before, after)
	}
}
