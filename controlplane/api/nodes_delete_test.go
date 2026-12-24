package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/session"
)

// heldDriver can hold Prepare open (a start in progress) and lose sight of
// the running engine (a degraded session).
type heldDriver struct {
	testDriver
	hold chan struct{}
	lost atomic.Bool
}

func (d *heldDriver) Prepare(ctx context.Context, c session.Candidate) (session.Deployment, error) {
	if d.hold != nil {
		<-d.hold
	}
	return d.testDriver.Prepare(ctx, c)
}

func (d *heldDriver) Observe(ctx context.Context) (session.Observation, error) {
	if d.lost.Load() {
		return session.Observation{}, context.DeadlineExceeded
	}
	return d.testDriver.Observe(ctx)
}

func submitStart(t *testing.T, s *Server, store *catalog.Store, profile ID, requestID string) session.Request {
	t.Helper()
	epoch, err := store.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	state, err := s.coordinator.Inspect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	request := session.Request{ClientID: "test", RequestID: requestID, CatalogEpoch: session.Counter(epoch),
		ExpectedGeneration: state.Generation, Command: "start", Payload: session.Payload{ProfileID: session.Counter(profile)}}
	call(t, s, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	return request
}

func startAndWait(t *testing.T, s *Server, store *catalog.Store, profile ID, requestID string) {
	t.Helper()
	if receipt := getTerminal(t, s, submitStart(t, s, store, profile, requestID)); receipt.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", receipt)
	}
}

func ownNode(t *testing.T, s *Server, name string, pick bool) createdNode {
	t.Helper()
	spec := realityNode()
	spec["name"] = name
	var created createdNode
	call(t, s, http.MethodPost, "/v1/library/node", map[string]any{"mihomoSpec": spec, "pick": pick}, http.StatusCreated, &created)
	return created
}

func deleteStatus(t *testing.T, s *Server, id ID) (int, string) {
	t.Helper()
	data, _ := json.Marshal(map[string]any{"nodeId": id})
	r := httptest.NewRequest(http.MethodPost, "/v1/nodes/delete", bytes.NewReader(data))
	r.Header.Set("Authorization", "Bearer test-token")
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, r)
	var fault Error
	_ = json.Unmarshal(rec.Body.Bytes(), &fault)
	return rec.Code, fault.Code
}

func TestDeleteRefusesNodesTheRunningPlanUses(t *testing.T) {
	s, store := testAPI(t)
	setCoordinator(t, s, store, &testDriver{}, session.State{})
	used := ownNode(t, s, "Used", true)
	spare := ownNode(t, s, "Spare", false)
	var preview previewView
	call(t, s, http.MethodPost, "/v1/compile/preview", ProfileRequest{ProfileID: used.LibraryID}, http.StatusOK, &preview)
	call(t, s, http.MethodPost, "/v1/selections/set", map[string]any{"profileId": used.LibraryID, "group": preview.Groups[0],
		"member": map[string]any{"node": used.NodeID}}, http.StatusOK, nil)
	startAndWait(t, s, store, used.LibraryID, "start")

	if code, fault := deleteStatus(t, s, used.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
		t.Fatalf("a picked node of the running library: %d %s", code, fault)
	}
	if code, _ := deleteStatus(t, s, spare.NodeID); code != http.StatusOK {
		t.Fatalf("an idle own node is deletable while running: %d", code)
	}

	// Unpicked after the start, the node is still what the running group
	// selects.
	ownNode(t, s, "Other", true)
	call(t, s, http.MethodDelete, "/v1/library/picks/"+idText(used.NodeID), nil, http.StatusOK, nil)
	if code, fault := deleteStatus(t, s, used.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
		t.Fatalf("a node a running group selects: %d %s", code, fault)
	}
}

func TestDeleteRefusesNodesAnotherRunningProfileAdds(t *testing.T) {
	s, store := testAPI(t)
	setCoordinator(t, s, store, &testDriver{}, session.State{})
	node := ownNode(t, s, "Shared", false)
	sub := "proxies:\n  - {name: Up, type: ss, server: up.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
		"proxy-groups:\n  - {name: G, type: select, proxies: [Up]}\nrules: [\"MATCH,G\"]\n"
	var profile Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Sub", "content": []byte(sub)}, http.StatusCreated, &profile)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO group_additions(profile_id,group_name,member) VALUES(?,?,?)`,
			int64(profile.ID), "G", `{"node":`+idText(node.NodeID)+`}`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	startAndWait(t, s, store, profile.ID, "start")
	if code, fault := deleteStatus(t, s, node.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
		t.Fatalf("a node another running profile adds: %d %s", code, fault)
	}
}

func TestDeleteRefusesWhileTheSessionIsUnsettled(t *testing.T) {
	s, store := testAPI(t)
	driver := &heldDriver{hold: make(chan struct{})}
	setCoordinator(t, s, store, driver, session.State{})
	node := ownNode(t, s, "Edge", true)
	spare := ownNode(t, s, "Spare", false)

	request := submitStart(t, s, store, node.LibraryID, "start")
	if code, fault := deleteStatus(t, s, spare.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
		t.Fatalf("delete during a start: %d %s", code, fault)
	}
	close(driver.hold)
	if receipt := getTerminal(t, s, request); receipt.Status != session.Succeeded {
		t.Fatalf("start failed: %+v", receipt)
	}
	driver.lost.Store(true)
	if state, _ := s.coordinator.Inspect(t.Context()); state.Status != session.Degraded {
		t.Fatalf("want a degraded session, got %s", state.Status)
	}
	if code, fault := deleteStatus(t, s, spare.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
		t.Fatalf("delete while degraded: %d %s", code, fault)
	}
	driver.lost.Store(false)
}

// A start and a delete that race never leave a running plan on a node
// that was deleted.
func TestDeleteAndStartRace(t *testing.T) {
	for round := range 20 {
		s, store := testAPI(t)
		setCoordinator(t, s, store, &testDriver{}, session.State{})
		edge := ownNode(t, s, "Edge", true)
		ownNode(t, s, "Keep", true)
		epoch, _ := store.Epoch(t.Context())
		request := session.Request{ClientID: "race", RequestID: "start", CatalogEpoch: session.Counter(epoch), Command: "start",
			Payload: session.Payload{ProfileID: session.Counter(edge.LibraryID)}}
		var wg sync.WaitGroup
		var deleted int
		wg.Add(2)
		go func() {
			defer wg.Done()
			data, _ := json.Marshal(request)
			r := httptest.NewRequest(http.MethodPost, "/v1/session/submit", bytes.NewReader(data))
			r.Header.Set("Authorization", "Bearer test-token")
			s.ServeHTTP(httptest.NewRecorder(), r)
		}()
		go func() {
			defer wg.Done()
			deleted, _ = deleteStatus(t, s, edge.NodeID)
		}()
		wg.Wait()
		receipt := getTerminal(t, s, request)
		if deleted == http.StatusOK && receipt.Status == session.Succeeded && receipt.Active != nil && receipt.Active.Selections["节点选择"] == "Edge" {
			t.Fatalf("round %d: the started plan runs the deleted node: %+v", round, receipt.Active)
		}
		if deleted != http.StatusOK && deleted != http.StatusConflict {
			t.Fatalf("round %d: delete answered %d", round, deleted)
		}
	}
}

func TestDeleteLeavesNoReferences(t *testing.T) {
	s, store := testAPI(t)
	node := ownNode(t, s, "Edge", true)
	keep := ownNode(t, s, "Keep", true)
	lib, id := int64(node.LibraryID), int64(node.NodeID)
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": node.LibraryID, "soloNode": node.NodeID}, http.StatusOK, nil)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		for _, q := range []string{
			`INSERT INTO selections(profile_id,group_name,member,fixed) VALUES(?,'G','{"node":` + idText(node.NodeID) + `}',0)`,
			`INSERT INTO group_additions(profile_id,group_name,member) VALUES(?,'G','{"node":` + idText(node.NodeID) + `}')`,
			`INSERT INTO borrow_group_map(profile_id,source_profile_id,group_name,mode,member_ids_json,user_set)
                VALUES(?,?1,'G','pick','[` + idText(keep.NodeID) + `,` + idText(node.NodeID) + `]',1)`,
		} {
			if _, err := tx.ExecContext(t.Context(), q, lib); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	call(t, s, http.MethodPost, "/v1/nodes/delete", map[string]any{"nodeId": node.NodeID}, http.StatusOK, nil)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		var refs int
		var members string
		if err := tx.QueryRowContext(t.Context(), `SELECT
                (SELECT count(*) FROM profiles WHERE solo_node=?1) +
                (SELECT count(*) FROM library_picks WHERE node_id=?1) +
                (SELECT count(*) FROM selections WHERE json_extract(member,'$.node')=?1) +
                (SELECT count(*) FROM group_additions WHERE json_extract(member,'$.node')=?1) +
                (SELECT count(*) FROM borrow_group_map b, json_each(b.member_ids_json) j WHERE j.value=?1)`, id).Scan(&refs); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT member_ids_json FROM borrow_group_map WHERE profile_id=?`, lib).Scan(&members); err != nil {
			return err
		}
		if refs != 0 || members != "["+idText(keep.NodeID)+"]" {
			t.Errorf("references left: %d, borrow members %s", refs, members)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// A deployment the catalog has moved past may still hold any node, so a
// delete is refused until the session runs the current plan again.
func TestDeleteRefusesWhileTheDeploymentIsStale(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, s *Server, store *catalog.Store, lib, used, spare ID){
		"pick removed": func(t *testing.T, s *Server, _ *catalog.Store, _, used, _ ID) {
			call(t, s, http.MethodDelete, "/v1/library/picks/"+idText(used), nil, http.StatusOK, nil)
		},
		"remark changed": func(t *testing.T, s *Server, _ *catalog.Store, _, used, _ ID) {
			call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": used, "remark": "Renamed"}, http.StatusOK, nil)
		},
		"addition added": func(t *testing.T, _ *Server, store *catalog.Store, lib, _, spare ID) {
			sqlExec(t, store, `INSERT INTO group_additions(profile_id,group_name,member) VALUES(?,'节点选择',?)`, int64(lib), `{"node":`+idText(spare)+`}`)
		},
		"profile no longer compiles": func(t *testing.T, _ *Server, store *catalog.Store, _, used, _ ID) {
			sqlExec(t, store, `UPDATE nodes SET mihomo_spec='{not json' WHERE id=?`, int64(used))
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, store := testAPI(t)
			setCoordinator(t, s, store, &testDriver{}, session.State{})
			used := ownNode(t, s, "Used", true)
			spare := ownNode(t, s, "Spare", false)
			idle := ownNode(t, s, "Idle", false)
			startAndWait(t, s, store, used.LibraryID, "start")
			change(t, s, store, used.LibraryID, used.NodeID, spare.NodeID)
			if code, fault := deleteStatus(t, s, idle.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
				t.Fatalf("delete against a stale deployment: %d %s", code, fault)
			}
		})
	}
}

func TestDeleteRefusesAfterABorrowPickChange(t *testing.T) {
	s, store := testAPI(t)
	setCoordinator(t, s, store, &testDriver{}, session.State{})
	idle := ownNode(t, s, "Idle", false)
	var borrower, lender Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Borrower", "content": []byte(
		"proxies:\n  - {name: Up, type: ss, server: up.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
			"  - {name: Up2, type: ss, server: up2.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
			"proxy-groups:\n  - {name: G, type: select, proxies: [Up]}\nrules: [\"MATCH,G\"]\n")}, http.StatusCreated, &borrower)
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Lender", "content": []byte(
		"proxies:\n  - {name: L, type: ss, server: l.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
			"proxy-groups:\n  - {name: LG, type: select, proxies: [L]}\nrules: [\"MATCH,LG\"]\n")}, http.StatusCreated, &lender)
	sqlExec(t, store, `UPDATE profiles SET rule_source=? WHERE id=?`, "borrow:"+idText(lender.ID), int64(borrower.ID))
	startAndWait(t, s, store, borrower.ID, "start")
	call(t, s, http.MethodPost, "/v1/profiles/delete", ProfileRequest{ProfileID: lender.ID}, http.StatusConflict, nil)
	if code, _ := deleteStatus(t, s, ownNode(t, s, "Other", false).NodeID); code != http.StatusOK {
		t.Fatalf("an unused node is deletable while the deployment is current: %d", code)
	}
	up := detailOf(t, s, borrower.ID).Nodes[0].ID
	call(t, s, http.MethodPost, "/v1/borrow/set", map[string]any{"profileId": borrower.ID, "sourceProfileId": lender.ID,
		"group": "LG", "mode": "pick", "nodeIds": []ID{up}}, http.StatusOK, nil)
	if code, fault := deleteStatus(t, s, idle.NodeID); code != http.StatusConflict || fault != "ProfileInUse" {
		t.Fatalf("delete after a borrow pick change: %d %s", code, fault)
	}
}

func sqlExec(t *testing.T, store *catalog.Store, query string, args ...any) {
	t.Helper()
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDeleteBorrowCleanupEdgesAndRollback(t *testing.T) {
	s, store := testAPI(t)
	node := ownNode(t, s, "Edge", true)
	keep := ownNode(t, s, "Keep", false)
	lib := int64(node.LibraryID)
	for group, members := range map[string]any{"Null": nil, "Empty": "[]", "Other": "[" + idText(keep.NodeID) + "]", "Mixed": "[" + idText(node.NodeID) + "," + idText(node.NodeID) + "]"} {
		sqlExec(t, store, `INSERT INTO borrow_group_map(profile_id,source_profile_id,group_name,mode,member_ids_json) VALUES(?,?,?,'pick',?)`, lib, lib, group, members)
	}
	call(t, s, http.MethodPost, "/v1/profiles/update", map[string]any{"profileId": node.LibraryID, "soloNode": node.NodeID}, http.StatusOK, nil)
	borrow := func() map[string]any {
		out := map[string]any{}
		if err := store.Write(t.Context(), func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(t.Context(), `SELECT group_name, member_ids_json FROM borrow_group_map`)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var group string
				var members sql.NullString
				if err := rows.Scan(&group, &members); err != nil {
					return err
				}
				out[group] = nil
				if members.Valid {
					out[group] = members.String
				}
			}
			return rows.Err()
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	before := borrow()

	// A failure at the last statement rolls back every cleanup before it.
	sqlExec(t, store, `CREATE TRIGGER refuse_delete BEFORE DELETE ON nodes BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	call(t, s, http.MethodPost, "/v1/nodes/delete", map[string]any{"nodeId": node.NodeID}, http.StatusInternalServerError, nil)
	d := detailOf(t, s, node.LibraryID)
	if fmt.Sprint(borrow()) != fmt.Sprint(before) || len(d.Nodes) == 0 {
		t.Fatalf("a failed delete changed the catalog: %v", borrow())
	}
	var solo sql.NullInt64
	_ = store.Write(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT solo_node FROM profiles WHERE id=?`, lib).Scan(&solo)
	})
	if !solo.Valid || solo.Int64 != int64(node.NodeID) {
		t.Fatalf("a failed delete cleared the solo node: %v", solo)
	}
	sqlExec(t, store, `DROP TRIGGER refuse_delete`)

	call(t, s, http.MethodPost, "/v1/nodes/delete", map[string]any{"nodeId": node.NodeID}, http.StatusOK, nil)
	after := borrow()
	want := map[string]any{"Null": nil, "Empty": "[]", "Other": "[" + idText(keep.NodeID) + "]", "Mixed": "[]"}
	if fmt.Sprint(after) != fmt.Sprint(want) {
		t.Fatalf("borrow members after delete: %v, want %v", after, want)
	}
}

func TestCleanUpDeletesTheRemovedNodesTheSessionDoesNotUse(t *testing.T) {
	s, store := testAPI(t)
	setCoordinator(t, s, store, &testDriver{}, session.State{})
	const yaml = "proxies:\n  - {name: Up, type: ss, server: up.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
		"  - {name: Held, type: ss, server: held.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
		"  - {name: Gone, type: ss, server: gone.invalid, port: 443, cipher: aes-128-gcm, password: synthetic}\n" +
		"proxy-groups:\n  - {name: G, type: select, proxies: [Up]}\nrules: [\"MATCH,G\"]\n"
	var sub Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", map[string]any{"name": "Sub", "content": []byte(yaml)}, http.StatusCreated, &sub)
	ids := map[string]ID{}
	for _, n := range detailOf(t, s, sub.ID).Nodes {
		ids[n.Name] = n.ID
	}
	call(t, s, http.MethodPost, "/v1/library/picks", map[string]any{"nodeId": ids["Held"]}, http.StatusOK, nil)
	if err := store.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE nodes SET stale=1 WHERE upstream_name IN ('Held','Gone')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cleanUp := func() (out struct{ Deleted, InUse int }) {
		t.Helper()
		call(t, s, http.MethodPost, "/v1/nodes/cleanup", ProfileRequest{ProfileID: sub.ID}, http.StatusOK, &out)
		return out
	}

	// The running library holds the one it picked.
	var lib libraryView
	call(t, s, http.MethodPost, "/v1/library/ensure", nil, http.StatusOK, &lib)
	startAndWait(t, s, store, lib.LibraryID, "start")
	if got := cleanUp(); got.Deleted != 1 || got.InUse != 1 {
		t.Fatalf("while running: %+v", got)
	}
	left := detailOf(t, s, sub.ID).Nodes
	if len(left) != 2 || left[0].ID != ids["Up"] || left[1].ID != ids["Held"] {
		t.Fatalf("the current and the used node stay: %+v", left)
	}

	call(t, s, http.MethodPost, "/v1/nodes/cleanup", ProfileRequest{ProfileID: 999}, http.StatusNotFound, nil)
}
