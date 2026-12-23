package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestV1ProductEditsAreRedactedAndKeepDecimalIDs(t *testing.T) {
	s, store := testAPI(t)
	coord, err := session.Open(t.Context(), &memoryJournal{}, &testDriver{}, store.Epoch, func(ctx context.Context, id int64) (session.Candidate, error) {
		return s.settings.Plan(ctx, store, id)
	}, NewSelectionPersister(store))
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
	const profileID, nodeID = 9007199254740993, 9007199254740994
	err = store.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO profiles(id, kind, name, url, last_error)
            VALUES (?, 'subscription','Example','https://user:pass@example.invalid/path-secret?token=query-secret#fragment-secret','private-refresh-error')`, int64(profileID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO mimox_refresh_status(profile_id,last_attempt_at) VALUES(?,123000)`, int64(profileID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO nodes(id, owner_profile, source, type, upstream_name, fp_full, fp_core,
            mihomo_spec, user_patch, sort_order) VALUES (?, ?, 'subscription','ss','Beta','full','core','{"password":"node-secret"}',
            '{"token":"patch-secret"}', 30), (?, ?, 'subscription','ss','Alpha','full','core','{}',NULL, 1)`,
			int64(nodeID), int64(profileID), int64(nodeID+1), int64(profileID)); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO "groups"(profile_id, source, name, spec_json, members_json)
            VALUES (?, 'subscription','Select','{"type":"select","secret":"group-secret"}',?)`,
			int64(profileID), `[{"node":9007199254740994},{"builtin":"DIRECT"}]`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":"9007199254740993","name":"Edited","autoUpdate":false,"updateIntervalMin":"15"}`), http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":"9007199254740993","updateIntervalMin":30}`), http.StatusBadRequest, nil)
	// Xray cannot run this node, so locking it to Xray is refused.
	call(t, s, http.MethodPost, "/v1/nodes/update", json.RawMessage(`{"nodeId":"9007199254740994","engine":"xray"}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/nodes/update", json.RawMessage(`{"nodeId":"9007199254740994","engine":"mihomo","remark":"Local","favorite":true,"hidden":true}`), http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/selections/set", json.RawMessage(`{"profileId":"9007199254740993","group":"Select","member":{"node":"9007199254740994"},"fixed":true}`), http.StatusOK, nil)
	override := call(t, s, http.MethodPost, "/v1/overrides/upsert", json.RawMessage(`{"profileId":"9007199254740993","name":"fixture","kind":"script","content":"script-secret","enabled":false,"priority":"-5"}`), http.StatusOK, nil)
	var storedID struct {
		ID ID `json:"id"`
	}
	if err := json.Unmarshal(override, &storedID); err != nil || storedID.ID == 0 {
		t.Fatalf("override ID: %s (%v)", override, err)
	}
	raw := call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+strconv.FormatInt(profileID, 10), nil, http.StatusOK, nil)
	for _, secret := range []string{"path-secret", "query-secret", "fragment-secret", "pass@", "node-secret", "patch-secret", "group-secret", "script-secret", "private-refresh-error"} {
		if bytes.Contains(raw, []byte(secret)) {
			t.Fatalf("profile detail disclosed %s: %s", secret, raw)
		}
	}
	// Only the route for it answers with the whole address.
	var source struct{ URL string }
	call(t, s, http.MethodPost, "/v1/profiles/source", map[string]any{"profileId": strconv.FormatInt(profileID, 10)}, http.StatusOK, &source)
	if !strings.Contains(source.URL, "path-secret") || !strings.Contains(source.URL, "query-secret") {
		t.Fatalf("source address is %q", source.URL)
	}
	call(t, s, http.MethodPost, "/v1/profiles/source", map[string]any{"profileId": "4"}, http.StatusNotFound, nil)
	for _, text := range []string{
		`"name":"Edited"`, `"updateIntervalMin":"15"`, `"urlOrigin":"https://example.invalid"`, `"lastAttemptAt":"123000"`,
		`"lastError":"RefreshFailed"`, `"node":"9007199254740994"`, `"fixed":true`, `"priority":"-5"`, `"hasUserPatch":true`,
		`"favorite":true`, `"hidden":true`, `"engine":"mihomo"`, `"enabled":false`,
	} {
		if !bytes.Contains(raw, []byte(text)) {
			t.Fatalf("missing %s from %s", text, raw)
		}
	}
	if bytes.Index(raw, []byte(`"name":"Alpha"`)) > bytes.Index(raw, []byte(`"name":"Beta"`)) {
		t.Fatalf("node order changed: %s", raw)
	}

	call(t, s, http.MethodPost, "/v1/nodes/update", json.RawMessage(`{"nodeId":"9007199254740994","userPatch":null,"remark":null}`), http.StatusOK, nil)
	snap, err := store.Snapshot(t.Context(), profileID)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Nodes[0].UserPatch != nil || snap.Nodes[0].Remark != nil || snap.Nodes[0].Engine != "mihomo" {
		t.Fatalf("clear did not preserve unrelated edit: %+v", snap.Nodes[0])
	}
	call(t, s, http.MethodPost, "/v1/nodes/update", json.RawMessage(`{"nodeId":9007199254740994,"hidden":false}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/selections/set", json.RawMessage(`{"profileId":"9007199254740993","group":"Select","member":{"node":"9007199254740994","builtin":"DIRECT"},"fixed":false}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/overrides/delete", map[string]ID{"id": storedID.ID}, http.StatusOK, nil)
	call(t, s, http.MethodPost, "/v1/profiles/delete", ProfileRequest{ProfileID: profileID}, http.StatusOK, nil)
	call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+strconv.FormatInt(profileID, 10), nil, http.StatusNotFound, nil)
}

func TestV1BorrowPickAndReset(t *testing.T) {
	s, store := testAPI(t)
	err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO profiles(id,kind,name,rule_source)
            VALUES(1,'local_yaml','Borrower','borrow:2'),(2,'local_yaml','Lender',NULL)`)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO "groups"(profile_id,source,name,spec_json,members_json)
            VALUES(2,'subscription','Lender Group','{"type":"select"}','[{"builtin":"DIRECT"}]')`); err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_full,fp_core)
            VALUES(9007199254740993,1,'subscription','ss','Borrower Node','full','core')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	pick := json.RawMessage(`{"profileId":"1","sourceProfileId":"2","group":"Lender Group","mode":"pick","nodeIds":["9007199254740993"]}`)
	call(t, s, http.MethodPost, "/v1/borrow/set", pick, http.StatusOK, nil)
	response := call(t, s, http.MethodGet, "/v1/profiles/detail?profileId=1", nil, http.StatusOK, nil)
	if !bytes.Contains(response, []byte(`"sourceProfileId":"2","group":"Lender Group","mode":"pick","nodeIds":["9007199254740993"],"userSet":true`)) {
		t.Fatalf("unexpected borrow pick: %s", response)
	}
	call(t, s, http.MethodPost, "/v1/borrow/set", json.RawMessage(`{"profileId":"1","sourceProfileId":"3","group":"Lender Group","mode":"all_nodes"}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPost, "/v1/borrow/set", json.RawMessage(`{"profileId":"1","group":"Lender Group","remove":true}`), http.StatusOK, nil)
	response = call(t, s, http.MethodGet, "/v1/profiles/detail?profileId=1", nil, http.StatusOK, nil)
	if !bytes.Contains(response, []byte(`"borrow":[]`)) {
		t.Fatalf("unexpected borrow reset: %s", response)
	}
}

func TestV1ManagedSettingsPatchPersistsAndKeepsSecretsPrivate(t *testing.T) {
	s, _ := testAPI(t)
	call(t, s, http.MethodPut, "/v1/settings", json.RawMessage(`{"mixedPort":1090,"mode":"global","allowLan":true,"lanUser":"local","lanPassword":"private-fixture","dns":{"enable":true}}`), http.StatusOK, nil)
	data := call(t, s, http.MethodGet, "/v1/settings", nil, http.StatusOK, nil)
	if !bytes.Contains(data, []byte(`"mixedPort":1090`)) || !bytes.Contains(data, []byte(`"hasLanPassword":true`)) || bytes.Contains(data, []byte("private-fixture")) {
		t.Fatalf("settings response: %s", data)
	}
	call(t, s, http.MethodPut, "/v1/settings", json.RawMessage(`{"ipv6":false,"sniffer":false}`), http.StatusOK, nil)
	call(t, s, http.MethodPut, "/v1/settings", json.RawMessage(`{"mode":"unsupported"}`), http.StatusBadRequest, nil)
	call(t, s, http.MethodPut, "/v1/settings", json.RawMessage(`{"ipv6":null}`), http.StatusBadRequest, nil)
	fromDisk, err := OpenSettings(filepath.Dir(s.settings.path))
	if err != nil {
		t.Fatal(err)
	}
	got := fromDisk.snapshot().managed
	if got.IPv6 || got.Sniffer || got.MixedPort != 1090 || got.Mode != "global" || got.LanPassword == nil || *got.LanPassword != "private-fixture" || got.DNS["enable"] != true {
		t.Fatalf("managed patch not durable: %+v", got)
	}
}

func TestDeletingTheRunningLibraryIsLibraryProtected(t *testing.T) {
	s, store := testAPI(t)
	lib, err := store.EnsureLibrary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	coord, err := session.Open(t.Context(), &memoryJournal{}, &testDriver{}, store.Epoch, func(context.Context, int64) (session.Candidate, error) {
		return session.Candidate{PlanID: "fixture"}, nil
	}, NewSelectionPersister(store))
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
	request := session.Request{ClientID: "test", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: ID(lib)}}
	call(t, s, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	if receipt := getTerminal(t, s, request); receipt.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", receipt)
	}
	var fault Error
	call(t, s, http.MethodPost, "/v1/profiles/delete", ProfileRequest{ProfileID: ID(lib)}, http.StatusConflict, &fault)
	if fault.Code != "LibraryProtected" {
		t.Fatalf("deleting the running library: %+v", fault)
	}
}

func TestV1RefusesDeletingUnsettledOrActiveProfile(t *testing.T) {
	s, store := testAPI(t)
	id, err := store.CreateProfile(t.Context(), catalog.ProfileSettings{Kind: "local_yaml", Name: "active"})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	coord, err := session.Open(t.Context(), &memoryJournal{}, &testDriver{}, store.Epoch, func(ctx context.Context, id int64) (session.Candidate, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return session.Candidate{}, ctx.Err()
		case <-release:
		}
		return session.Candidate{PlanID: "fixture"}, nil
	}, NewSelectionPersister(store))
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
	request := session.Request{ClientID: "test", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: ID(id)}}
	call(t, s, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("planner not entered")
	}
	var fault Error
	call(t, s, http.MethodPost, "/v1/profiles/delete", ProfileRequest{ProfileID: ID(id)}, http.StatusConflict, &fault)
	if fault.Code != "ProfileInUse" {
		t.Fatalf("pending deletion: %+v", fault)
	}
	close(release)
	if receipt := getTerminal(t, s, request); receipt.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", receipt)
	}
	call(t, s, http.MethodPost, "/v1/profiles/delete", ProfileRequest{ProfileID: ID(id)}, http.StatusConflict, &fault)
	if fault.Code != "ProfileInUse" {
		t.Fatalf("active deletion: %+v", fault)
	}
}

func TestStaleNodeActions(t *testing.T) {
	s, store := testAPI(t)
	ctx := t.Context()
	err := store.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO profiles(id,kind,name) VALUES(40,'subscription','Feed');
  INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_full,fp_core,stale,favorite,remark,user_patch)
  VALUES (41,40,'subscription','ss','Removed','f','c',1,1,'mine','{"udp":true}'),
         (42,40,'subscription','ss','Current','f2','c2',0,0,NULL,NULL),
         (43,40,'subscription','ss','Expired','f3','c3',1,0,NULL,NULL)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	post := func(action, id string, status int) {
		call(t, s, "POST", "/v1/nodes/"+action, map[string]string{"nodeId": id}, status, nil)
	}
	post("archive", "42", 404)
	post("delete", "42", 409)
	post("archive", "41", 200)
	post("archive", "41", 404)
	post("delete", "43", 200)
	if _, err := store.Node(ctx, 43); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("deleted node: %v", err)
	}
	if err := store.DeleteProfile(ctx, 40); err != nil {
		t.Fatal(err)
	}
	n, err := store.Node(ctx, 41)
	if err != nil || n.Stale || !n.InLibrary || !n.Favorite || n.Source != "user" || n.Remark == nil || *n.Remark != "mine" || n.UserPatch["udp"] != true {
		t.Fatalf("lost archived data: %+v %v", n, err)
	}
}

func TestManagedTunMTU(t *testing.T) {
	s, _ := testAPI(t)
	for _, mtu := range []int{1280, 9000} {
		call(t, s, "PUT", "/v1/settings", map[string]int{"tunMtu": mtu}, 200, nil)
		if got := s.settings.snapshot().managed.TunMtu; got != mtu {
			t.Fatalf("saved MTU %d, want %d", got, mtu)
		}
	}
	for _, mtu := range []any{-1, 0, 1279, 9001, 1500.5, "1500", nil} {
		call(t, s, "PUT", "/v1/settings", map[string]any{"tunMtu": mtu, "mixedPort": 7899}, 400, nil)
		if got := s.settings.snapshot().managed; got.TunMtu != 9000 || got.MixedPort == 7899 {
			t.Fatalf("invalid patch persisted: %+v", got)
		}
	}
}

func TestLegacyTunMTU(t *testing.T) {
	for _, raw := range []catalog.Config{
		{"tun.mtu": 1279, "net.mixedPort": 9001},
		{"managed": catalog.Config{"tunMtu": 9001, "mixedPort": 9001}},
		{"tun.mtu": 1400, "managed": catalog.Config{"tunMtu": 0, "mixedPort": 9001}},
	} {
		p, err := decodePreferences(raw)
		if err != nil || p.managed.TunMtu != 1500 || p.managed.MixedPort != 9001 {
			t.Fatalf("legacy settings: %+v, %v", p.managed, err)
		}
		exported, err := p.export()
		if err != nil || exported["tun.mtu"] != json.Number("1500") {
			t.Fatalf("exported MTU %v, %v", exported["tun.mtu"], err)
		}
	}
}

func TestLegacyTunMTUOnDisk(t *testing.T) {
	s, _ := testAPI(t)
	dir := filepath.Dir(s.settings.path)
	for _, mtu := range []int{1279, 1280, 1450, 9000, 9001} {
		data := []byte(`{"managed":{"tunMtu":` + strconv.Itoa(mtu) + `,"mixedPort":8100}}`)
		if err := os.WriteFile(s.settings.path, data, 0600); err != nil {
			t.Fatal(err)
		}
		settings, err := OpenSettings(dir)
		if err != nil {
			t.Fatal(err)
		}
		s.settings = settings
		call(t, s, "PUT", "/v1/settings", map[string]bool{"sniffer": false}, 200, nil)
		reopened, err := OpenSettings(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := mtu
		if mtu == 1279 || mtu == 9001 {
			want = 1500
		}
		if m := reopened.snapshot().managed; m.TunMtu != want || m.MixedPort != 8100 || m.Sniffer {
			t.Fatalf("upgrading MTU %d changed settings: %+v", mtu, m)
		}
	}
}

func TestManagedInbounds(t *testing.T) {
	s, _ := testAPI(t)
	patch := func(v string, code int) { call(t, s, "PUT", "/v1/settings", json.RawMessage(v), code, nil) }
	for _, v := range []string{
		`{"allowLan":true,"lanUser":"user"}`,
		`{"allowLan":true,"lanPassword":"p"}`,
		`{"allowLan":true,"lanUser":"a:b","lanPassword":"secret"}`,
		`{"allowLan":true,"lanUser":"user","lanPassword":" "}`,
		`{"allowLan":true,"lanAddress":"0.0.0.0","lanUser":"u","lanPassword":"p"}`,
		`{"mixedPort":7890,"advanced":{"port":7890}}`, `{"advanced":{"socks-port":65536}}`,
		`{"advanced":{"port":0}}`, `{"advanced":{"port":"1080"}}`,
		`{"advanced":{"port":1080,"socks-port":1080}}`,
	} {
		patch(v, 400)
	}
	patch(`{"mixedPort":7890,"allowLan":true,"lanAddress":"192.168.1.42","lanUser":"u","lanPassword":"p","advanced":{"port":8080,"socks-port":1080}}`, 200)
	patch(`{"mixedPort":8080}`, 400)
	saved := s.settings.snapshot()
	raw, err := saved.export()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := decodePreferences(raw)
	if err != nil || restored.inbounds != (session.Inbounds{Mixed: 7890, HTTP: 8080, SOCKS: 1080, User: "u", Password: "p", Address: "192.168.1.42"}) {
		t.Fatalf("inbound restore: %v", err)
	}
	delete(raw, "net.inboundsV1")
	old, err := decodePreferences(raw)
	if err != nil || old.inbounds != (session.Inbounds{Mixed: 7890}) || old.managed.AllowLan {
		t.Fatalf("preview settings activated: %+v %v", old.inbounds, err)
	}
	// Legacy beta settings that accidentally persisted mixedPort=0 migrate to 7890.
	legacyZero := catalog.Config{"managed": catalog.Config{"mixedPort": 0}, "net.inboundsV1": true}
	migrated, err := decodePreferences(legacyZero)
	if err != nil || migrated.managed.MixedPort != 7890 || migrated.inbounds.Mixed != 7890 {
		t.Fatalf("expected legacy mixedPort=0 migration to 7890, got %+v %v", migrated.managed.MixedPort, err)
	}
	// One tap: no address, no account.
	patch(`{"allowLan":true,"lanAddress":"","lanUser":null,"lanPassword":null,"advanced":null}`, 200)
	if got := s.settings.snapshot().inbounds; got != (session.Inbounds{Mixed: 7890}) {
		t.Fatalf("sharing without an account: %+v", got)
	}
	// Explicit user save of mixedPort=0 is still respected.
	patch(`{"mixedPort":0}`, 200)
	if got := s.settings.snapshot().managed.MixedPort; got != 0 {
		t.Fatalf("explicit mixedPort=0 should be respected, got %d", got)
	}
}
