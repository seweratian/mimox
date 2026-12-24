package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/apps"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestRuleRoutes(t *testing.T) {
	srv, store := testAPI(t)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO profiles(id,name,kind) VALUES(9007199254740993,'A','local_yaml');
 INSERT INTO rules(id,source,raw,position,sort_order) VALUES(99,'subscription','MATCH,DIRECT','main',0)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const big = "9007199254740993"
	forced := map[string]any{"matchKind": "exe_name", "pattern": "g.exe", "action": "force_group", "targetGroup": "Main", "targetProfileId": big}
	var group processRuleView
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", forced, 201, &group)
	if group.TargetProfileID == nil || *group.TargetProfileID != 9007199254740993 || group.TargetGroup == nil || *group.TargetGroup != "Main" {
		t.Fatal(group)
	}
	group.Action = "direct"
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", group, 200, &group)
	if group.TargetProfileID != nil || group.TargetGroup != nil {
		t.Fatal(group)
	}
	call(t, srv, "POST", "/v1/proxifier-rules/delete", map[string]ID{"id": group.ID}, 200, nil)
	forced["targetProfileId"] = nil // the profile was deleted
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", forced, 400, nil)
	forced["targetProfileId"] = "5"
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", forced, 404, nil)
	p := map[string]any{"matchKind": "path_glob", "pattern": " C:/Games/* ", "action": "follow_rules"}
	var saved processRuleView
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", map[string]any{"matchKind": "exe_name", "pattern": "a", "action": "force_group"}, 400, nil)
	for protocols, status := range map[string]int{"tcp": 400, "udp": 400, "tcp,udp": 201, "": 201} { // as 3.0.x sends them
		var old processRuleView
		call(t, srv, "POST", "/v1/proxifier-rules/upsert", map[string]any{"matchKind": "exe_name", "pattern": "a", "action": "direct", "protocols": protocols}, status, &old)
		if status == 201 {
			call(t, srv, "POST", "/v1/proxifier-rules/delete", map[string]ID{"id": old.ID}, 200, nil)
		}
	}
	if left, err := store.ProcessRules(t.Context()); err != nil || len(left) != 0 {
		t.Fatal("a refused rule was saved", left, err)
	}
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", p, 201, &saved)
	if saved.ID == 0 || saved.Pattern != "C:/Games/*" || !saved.Enabled {
		t.Fatal(saved)
	}
	saved.Enabled = false
	call(t, srv, "POST", "/v1/proxifier-rules/upsert", saved, 200, nil)
	call(t, srv, "PUT", "/v1/proxifier-rules/order", json.RawMessage(`{"ids":[]}`), 400, nil)
	call(t, srv, "PUT", "/v1/proxifier-rules/order", map[string]any{"ids": []ID{saved.ID}}, 200, nil)
	data := call(t, srv, "GET", "/v1/proxifier-rules", nil, 200, nil)
	if !bytes.Contains(data, []byte(`"enabled":false`)) {
		t.Fatal(string(data))
	}
	del := map[string]ID{"id": saved.ID}
	call(t, srv, "POST", "/v1/proxifier-rules/delete", del, 200, nil)
	call(t, srv, "POST", "/v1/proxifier-rules/delete", del, 404, nil)
	call(t, srv, "POST", "/v1/proxifier-rules/delete", json.RawMessage(`{"id":1}`), 400, nil)
	var rule userRuleView
	call(t, srv, "POST", "/v1/rules/upsert", json.RawMessage(`{"position":"prepend","raw":"MATCH,DIRECT","source":"subscription"}`), 201, &rule)
	if rule.Source != "user" || !rule.Enabled {
		t.Fatal(rule)
	}
	rule.ProfileID = new(ID(9007199254740993))
	call(t, srv, "POST", "/v1/rules/upsert", rule, 200, nil)
	call(t, srv, "PUT", "/v1/rules/order", map[string]any{"profileId": big, "position": "prepend", "ids": []ID{rule.ID}}, 200, nil)
	for query, n := range map[string]int{"scope=global": 0, "scope=all": 1, "profileId=" + big: 1, "scope=profile&profileId=" + big: 1} {
		var list struct{ Rules []userRuleView }
		call(t, srv, "GET", "/v1/rules?"+query, nil, 200, &list)
		if len(list.Rules) != n {
			t.Fatal(query, list)
		}
	}
	call(t, srv, "GET", "/v1/rules?scope=profile", nil, 400, nil)
	call(t, srv, "POST", "/v1/rules/delete", map[string]ID{"id": rule.ID}, 200, nil)
	var conflict Error
	call(t, srv, "POST", "/v1/rules/delete", map[string]string{"id": "99"}, 409, &conflict)
	if conflict.Code != "NotUserRule" {
		t.Fatal(conflict)
	}
}

func TestAdditionRoutes(t *testing.T) {
	srv, store := testAPI(t)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO profiles(id,name,kind) VALUES(1,'A','local_yaml'),(2,'B','local_yaml');
 INSERT INTO nodes(id,owner_profile,source,type,upstream_name,fp_full,fp_core) VALUES(9007199254740993,2,'subscription','ss','N','f','c')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	p := map[string]any{"profileId": "1", "groupName": "Main", "member": map[string]string{"node": "9007199254740993"}, "position": "tail"}
	var a additionView
	call(t, srv, "POST", "/v1/additions/add", p, 201, &a)
	var conflict Error
	call(t, srv, "POST", "/v1/additions/add", p, 409, &conflict)
	if conflict.Code != "DuplicateAddition" {
		t.Fatal(conflict)
	}
	for _, path := range []string{"/v1/additions", "/v1/profiles/detail"} {
		data := call(t, srv, "GET", path+"?profileId=1", nil, 200, nil)
		if !bytes.Contains(data, []byte(`"member":{"node":"9007199254740993"}`)) {
			t.Fatal(string(data))
		}
	}
	call(t, srv, "GET", "/v1/additions", nil, 400, nil)
	call(t, srv, "POST", "/v1/additions/delete", map[string]ID{"id": a.ID}, 200, nil)
	p["member"] = map[string]string{"node": "55"}
	call(t, srv, "POST", "/v1/additions/add", p, 404, nil)
	p["member"] = map[string]string{"group": "x", "builtin": "DIRECT"}
	call(t, srv, "POST", "/v1/additions/add", p, 400, nil)
}

func TestScanInvalidQuery(t *testing.T) {
	srv, _ := testAPI(t)
	for _, q := range []string{"kind=bad", "icons=1", "kind=all&kind=running"} {
		call(t, srv, "GET", "/v1/apps/scan?"+q, nil, 400, nil)
	}
}

func TestScanOptionsAndTimeout(t *testing.T) {
	srv, _ := testAPI(t)
	srv.scanPrograms = func(ctx context.Context, o apps.ScanOptions) (apps.Result, error) {
		if _, ok := ctx.Deadline(); !ok || o.Kind != "running" || !o.IncludeIcons {
			t.Fatal(o)
		}
		return apps.Result{Supported: true, Apps: []apps.AppEntry{{Name: "Fixture"}}}, nil
	}
	var result apps.Result
	call(t, srv, "GET", "/v1/apps/scan?kind=running&icons=true", nil, 200, &result)
	if !result.Supported || len(result.Apps) != 1 || result.Apps[0].Name != "Fixture" {
		t.Fatal(result)
	}
	srv.scanPrograms = func(context.Context, apps.ScanOptions) (apps.Result, error) {
		return apps.Result{}, context.DeadlineExceeded
	}
	call(t, srv, "GET", "/v1/apps/scan", nil, 504, nil)
}

func TestRuleInvalidIDs(t *testing.T) {
	srv, _ := testAPI(t)
	reject := func(method, path string, body any) {
		t.Helper()
		var e Error
		call(t, srv, method, path, body, 400, &e)
		if e.Code != "InvalidRequest" {
			t.Errorf("%s: %v", path, e)
		}
	}
	for _, id := range []string{"-1", "0"} {
		for _, route := range []string{"proxifier-rules", "rules", "additions"} {
			reject("POST", "/v1/"+route+"/delete", map[string]string{"id": id})
		}
		reject("GET", "/v1/rules?profileId="+id, nil)
		reject("GET", "/v1/additions?profileId="+id, nil)
		reject("POST", "/v1/additions/add", map[string]any{"profileId": id, "groupName": "Main", "member": map[string]string{"builtin": "DIRECT"}, "position": "tail"})
		reject("POST", "/v1/rules/upsert", map[string]string{"profileId": id, "raw": "MATCH,DIRECT", "position": "append"})
	}
	reject("POST", "/v1/proxifier-rules/upsert", map[string]string{"id": "-1", "pattern": "app.exe", "matchKind": "exe_name", "action": "direct"})
	reject("POST", "/v1/rules/upsert", map[string]string{"id": "-1", "raw": "MATCH,DIRECT", "position": "append"})
}

func TestPlanPrivileged(t *testing.T) {
	srv, store := testAPI(t)
	profile, group := int64(9007199254740993), "Main"
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO profiles(id,kind,name) VALUES(?,'library','L')", profile)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, r := range []catalog.ProcessRule{
		{MatchKind: "exe_name", Pattern: "a.exe", Action: "follow_rules", Enabled: true},
		{MatchKind: "exe_path", Pattern: "C:/b.exe", Action: "direct", Children: true, Enabled: true},
		{MatchKind: "name_glob", Pattern: "c*", Action: "reject", Enabled: true},
		{MatchKind: "path_glob", Pattern: "C:/d/*", Action: "direct", Enabled: true},
		{MatchKind: "exe_name", Pattern: "off.exe", Action: "direct"},
		{MatchKind: "exe_name", Pattern: "g.exe", Action: "force_group", TargetProfileID: &profile, TargetGroup: &group, Enabled: true},
	} {
		if _, err := store.SaveProcessRule(t.Context(), r); err != nil {
			t.Fatal(err)
		}
	}
	rules := []session.PrivilegedRule{
		{Kind: "name", Pattern: "a.exe", Action: "core"},
		{Kind: "path", Pattern: "C:/b.exe", Action: "direct", Children: true},
		{Kind: "name-wildcard", Pattern: "c*", Action: "reject"},
		{Kind: "path-wildcard", Pattern: "C:/d/*", Action: "direct"},
		{Kind: "name", Pattern: "g.exe", Action: "group", ProfileID: profile, Group: group},
	}
	call(t, srv, http.MethodPut, "/v1/settings", map[string]any{"processSkipLan": true}, http.StatusOK, nil)
	m := srv.settings.snapshot().managed
	for mode, want := range map[string]session.PrivilegedIntent{
		session.PrivilegedTun:     {Mode: session.PrivilegedTun, Stack: m.TunStack, MTU: m.TunMtu, IPv6: m.IPv6, Rules: rules},
		session.PrivilegedProxify: {Mode: session.PrivilegedProxify, Rules: rules, SkipLAN: true},
		session.PrivilegedTunOnly: {Mode: session.PrivilegedTunOnly, Stack: m.TunStack, MTU: m.TunMtu, IPv6: m.IPv6, Rules: rules, SkipLAN: true},
	} {
		got, err := srv.settings.PlanPrivileged(t.Context(), store, mode)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s = %+v, %v; want %+v", mode, got, err, want)
		}
	}
}
