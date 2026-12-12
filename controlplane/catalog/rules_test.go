package catalog

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestProcessRuleEdits(t *testing.T) {
	ctx, s := t.Context(), openTestStore(t)
	profile, _ := seedRefresh(t, s, "https://a.invalid")
	revision := func() string {
		var v string
		if err := s.Read(ctx, func(tx *sql.Tx) error { var err error; v, err = Revision(ctx, tx); return err }); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := revision()
	epoch, _ := s.Epoch(ctx)
	p := ProcessRule{Pattern: " app.exe ", MatchKind: "exe_name", Protocols: "tcp,udp", Action: "direct", Enabled: true}
	a, err := s.SaveProcessRule(ctx, p)
	if err != nil || a.Pattern != "app.exe" {
		t.Fatal(a, err)
	}
	group := "Main"
	p.Action = "force_group"
	p.TargetProfileID = &profile
	p.TargetGroup = &group
	b, err := s.SaveProcessRule(ctx, p)
	if err != nil || b.SortOrder != a.SortOrder+1 {
		t.Fatal(b, err)
	}
	for _, ids := range [][]int64{{a.ID}, {a.ID, a.ID}, {b.ID, 99}} {
		if err := s.ReorderProcessRules(ctx, ids); !errors.Is(err, ErrInvalidEdit) {
			t.Fatal(ids, err)
		}
	}
	if err := s.ReorderProcessRules(ctx, []int64{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	a.Enabled = false
	if updated, err := s.SaveProcessRule(ctx, a); err != nil || updated.SortOrder != 1 {
		t.Fatal(updated, err)
	}
	after, err := s.Snapshot(ctx, profile)
	if err != nil || len(after.ProcessRules) != 2 || after.ProcessRules[0].ID != b.ID || after.ProcessRules[1].Enabled || before == revision() {
		t.Fatal(after.ProcessRules, err)
	}
	if now, err := s.Epoch(ctx); err != nil || now != epoch {
		t.Fatal(now, err)
	}
	if err := s.DeleteProcessRule(ctx, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteProcessRule(ctx, b.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	for _, v := range []string{"", " ", "a,b", "a'b", "a\"b", "a\n", "a\x7f", strings.Repeat("a", 513)} {
		p.Pattern = v
		if _, err := s.SaveProcessRule(ctx, p); !errors.Is(err, ErrInvalidEdit) {
			t.Error(v, err)
		}
	}
	p.Pattern = "ok"
	for _, mutate := range []func(*ProcessRule){
		func(r *ProcessRule) { r.MatchKind = "any" }, func(r *ProcessRule) { r.Action = "core" }, func(r *ProcessRule) { r.Protocols = "icmp" }, func(r *ProcessRule) { r.TargetGroup = nil }, func(r *ProcessRule) { r.TargetProfileID = nil },
	} {
		bad := p
		mutate(&bad)
		if _, err := s.SaveProcessRule(ctx, bad); !errors.Is(err, ErrInvalidEdit) {
			t.Fatal(bad, err)
		}
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<507)
 INSERT INTO proxifier_rules(match_kind,pattern,action) SELECT 'exe_name','x','direct' FROM n`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveProcessRule(ctx, p); !errors.Is(err, ErrInvalidEdit) {
		t.Fatal(err)
	}
}

func TestUserRuleScopeAndSource(t *testing.T) {
	ctx, s := t.Context(), openTestStore(t)
	profile, _ := seedRefresh(t, s, "https://a.invalid")
	var sub int64
	if err := s.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, "SELECT id FROM rules WHERE source='subscription'").Scan(&sub)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserRule(ctx, sub); !errors.Is(err, ErrNotUserRule) {
		t.Fatal(err)
	}
	r := UserRule{ID: sub, Position: "append", Raw: "DOMAIN,a.test,DIRECT", Enabled: true}
	if _, err := s.SaveUserRule(ctx, r); !errors.Is(err, ErrNotUserRule) {
		t.Fatal(err)
	}
	r.ID = 0
	g, err := s.SaveUserRule(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	r.ProfileID = &profile
	a, err := s.SaveUserRule(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	r.Raw = "DOMAIN,b.test,REJECT"
	b, err := s.SaveUserRule(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.ReorderUserRules(ctx, &profile, "append", []int64{b.ID, g.ID}); !errors.Is(err, ErrInvalidEdit) {
		t.Fatal(err)
	}
	if err := s.ReorderUserRules(ctx, &profile, "append", []int64{b.ID, a.ID}); err != nil {
		t.Fatal(err)
	}
	rows, err := s.UserRules(ctx, &profile)
	if err != nil || len(rows) != 2 || rows[0].ID != b.ID {
		t.Fatal(rows, err)
	}
	b.Position = "prepend"
	if _, err := s.SaveUserRule(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUserRule(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(ctx, profile)
	if err != nil || len(snap.Layers.PrependRules) != 1 || snap.Layers.PrependRules[0] != b.Raw || len(snap.Layers.AppendRules) != 1 || len(snap.Layers.Rules) != 1 {
		t.Fatal(snap.Layers, err)
	}
	for _, raw := range []string{"", "MATCH,", "DOMAIN,,DIRECT", "BAD,x,DIRECT", "DOMAIN,x,DIRECT\n", "IP-CIDR,bad,REJECT", "DST-PORT,65536,DIRECT", "DST-PORT,80-10,DIRECT", "AND,((NETWORK,tcp)),DIRECT", "DOMAIN,x,DIRECT,extra"} {
		r.Raw = raw
		if _, err := s.SaveUserRule(ctx, r); !errors.Is(err, ErrInvalidEdit) {
			t.Error(raw, err)
		}
	}
	for _, raw := range []string{"MATCH,DIRECT", "IP-CIDR,10.0.0.0/8,DIRECT,no-resolve", "AND,((NETWORK,tcp),(DOMAIN,test)),DIRECT"} {
		if !ValidUserRule(raw) {
			t.Error(raw)
		}
	}
}

func TestCrossProfileAddition(t *testing.T) {
	ctx, s := t.Context(), openTestStore(t)
	a, _ := seedRefresh(t, s, "https://a.invalid")
	b, _ := seedRefresh(t, s, "https://b.invalid")
	d, err := s.Detail(ctx, b)
	if err != nil || len(d.Nodes) != 1 {
		t.Fatal(err)
	}
	node := d.Nodes[0].ID
	m := Member{Node: &node}
	added, err := s.AddGroupAddition(ctx, a, "Main", m, "head")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddGroupAddition(ctx, a, "Main", m, "tail"); !errors.Is(err, ErrDuplicateAddition) {
		t.Fatal(err)
	}
	snap, err := s.Snapshot(ctx, a)
	if err != nil || len(snap.Additions) != 1 || !snap.Additions[0].Head || *snap.Additions[0].Member.Node != node {
		t.Fatal(snap.Additions, err)
	}
	bad := "UNKNOWN"
	for _, m := range []Member{{}, {Builtin: &bad}, {Node: &node, Group: &bad}} {
		if _, err := s.AddGroupAddition(ctx, a, "Main", m, "tail"); !errors.Is(err, ErrInvalidEdit) {
			t.Fatal(m, err)
		}
	}
	if err := s.DeleteGroupAddition(ctx, added.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGroupAddition(ctx, added.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestReorderRollbackOnSecondUpdate(t *testing.T) {
	ctx, s := t.Context(), openTestStore(t)
	p := ProcessRule{Pattern: "app.exe", MatchKind: "exe_name", Protocols: "tcp", Action: "direct"}
	a, err := s.SaveProcessRule(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.SaveProcessRule(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `CREATE TEMP TRIGGER fail_second BEFORE UPDATE ON proxifier_rules
 WHEN NEW.sort_order=1 BEGIN SELECT RAISE(ABORT,'second update'); END`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReorderProcessRules(ctx, []int64{b.ID, a.ID}); err == nil || !strings.Contains(err.Error(), "second update") {
		t.Fatal(err)
	}
	rows, err := s.ProcessRules(ctx)
	if err != nil || len(rows) != 2 || rows[0].ID != a.ID || rows[1].SortOrder != 1 {
		t.Fatal(rows, err)
	}
}

func TestProcessRuleNameAndTarget(t *testing.T) {
	ctx, s := t.Context(), openTestStore(t)
	profile, _ := seedRefresh(t, s, "https://a.invalid")
	group := "Main"
	p := ProcessRule{Pattern: "app.exe", MatchKind: "exe_name", Protocols: "tcp", Action: "force_group", TargetProfileID: &profile, TargetGroup: &group}
	for _, name := range []string{"a\n", "a\x00", "a\u0085", "a\u2028", "a\u2029", strings.Repeat("a", 513)} {
		p.Name = name
		if _, err := s.SaveProcessRule(ctx, p); !errors.Is(err, ErrInvalidEdit) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	p.Name = strings.Repeat("a", 512)
	saved, err := s.SaveProcessRule(ctx, p)
	if err != nil || saved.TargetProfileID == nil || saved.TargetGroup == nil {
		t.Fatal(saved, err)
	}
	p.ID, p.Name = saved.ID, ""
	for _, action := range []string{"direct", "reject", "follow_rules"} {
		p.Action = action
		updated, err := s.SaveProcessRule(ctx, p)
		if err != nil || updated.TargetProfileID != nil || updated.TargetGroup != nil {
			t.Fatal(action, updated, err)
		}
		rows, err := s.ProcessRules(ctx)
		if err != nil || len(rows) != 1 || rows[0].TargetProfileID != nil || rows[0].TargetGroup != nil {
			t.Fatal(action, rows, err)
		}
	}
}

func TestRulePortBounds(t *testing.T) {
	for _, kind := range []string{"SRC-PORT", "DST-PORT", "IN-PORT"} {
		for ports, want := range map[string]bool{"0": false, "0-80": false, "80/0": false, "1-0": false, "65536": false, "1-65535": true, "1/65535": true} {
			raw := kind + "," + ports + ",DIRECT"
			if ValidUserRule(raw) != want {
				t.Error(raw)
			}
		}
	}
}
