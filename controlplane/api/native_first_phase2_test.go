package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/internal/catalogtest"
)

func TestPhase2PrimaryGroupAPITriStateFourStatesAndBackup(t *testing.T) {
	const v1YAML = `
proxies:
  - {name: HK-01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: JP-01, type: ss, server: 198.51.100.2, port: 443, cipher: aes-128-gcm, password: p2}
proxy-groups:
  - {name: Z-手动切换, type: select, proxies: [DIRECT, HK-01, JP-01]}
  - {name: A-自动测速, type: url-test, proxies: [HK-01, JP-01], url: https://www.gstatic.com/generate_204, interval: 300}
  - {name: M-负载均衡, type: load-balance, proxies: [HK-01, JP-01], url: https://www.gstatic.com/generate_204, interval: 300}
  - {name: B-漏网之鱼, type: select, proxies: [Z-手动切换, DIRECT]}
rules:
  - MATCH,B-漏网之鱼
`
	const v2MissingYAML = `
proxies:
  - {name: HK-01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: JP-01, type: ss, server: 198.51.100.2, port: 443, cipher: aes-128-gcm, password: p2}
proxy-groups:
  - {name: 新主组, type: select, proxies: [HK-01, JP-01]}
  - {name: B-漏网之鱼, type: select, proxies: [新主组, DIRECT]}
rules:
  - MATCH,B-漏网之鱼
`
	const v3InvalidTypeYAML = `
proxies:
  - {name: HK-01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
  - {name: JP-01, type: ss, server: 198.51.100.2, port: 443, cipher: aes-128-gcm, password: p2}
proxy-groups:
  - {name: Z-手动切换, type: url-test, proxies: [HK-01, JP-01], url: https://www.gstatic.com/generate_204, interval: 300}
  - {name: B-漏网之鱼, type: select, proxies: [Z-手动切换, DIRECT]}
rules:
  - MATCH,B-漏网之鱼
`

	s, store := testAPI(t)

	airport := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(v1YAML)) }))
	defer airport.Close()
	var created Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Airport", URL: airport.URL}, http.StatusCreated, &created)
	pid := strconv.FormatInt(int64(created.ID), 10)

	readPreview := func() previewView {
		t.Helper()
		raw := call(t, s, http.MethodPost, "/v1/compile/preview", json.RawMessage(`{"profileId":`+strconv.Quote(pid)+`}`), http.StatusOK, nil)
		var out previewView
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal preview: %v", err)
		}
		return out
	}

	readProfileListPrimary := func() *string {
		t.Helper()
		raw := call(t, s, http.MethodGet, "/v1/profiles", nil, http.StatusOK, nil)
		var out []profileListView
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		for _, p := range out {
			if p.ID == created.ID {
				return p.PrimaryGroup
			}
		}
		t.Fatalf("profile %s missing from /v1/profiles", pid)
		return nil
	}

	readDetailPrimary := func() *string {
		t.Helper()
		raw := call(t, s, http.MethodGet, "/v1/profiles/detail?profileId="+pid, nil, http.StatusOK, nil)
		var out struct {
			Profile profileMetadataView `json:"profile"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.Profile.PrimaryGroup
	}

	// 1. Newly imported profile: primary_group stays NULL; the preview shows
	// the target of the first MATCH rule as automatic.
	if got := readProfileListPrimary(); got != nil {
		t.Fatalf("new profile /v1/profiles primaryGroup = %q, want nil", *got)
	}
	if got := readDetailPrimary(); got != nil {
		t.Fatalf("new profile /v1/profiles/detail primaryGroup = %q, want nil", *got)
	}
	prev := readPreview()
	if prev.Primary != "B-漏网之鱼" || prev.PrimaryGroup != "B-漏网之鱼" || prev.PrimaryGroupStatus != compiler.PrimaryGroupAuto {
		t.Fatalf("NULL preview = (primary=%q, primaryGroup=%q, status=%q), want B-漏网之鱼 auto", prev.Primary, prev.PrimaryGroup, prev.PrimaryGroupStatus)
	}
	// Offline preview: exact YAML order, no synthetic GLOBAL, normalized types, LoadBalance has empty Current.
	wantOrder := []string{"Z-手动切换", "A-自动测速", "M-负载均衡", "B-漏网之鱼"}
	gotOrder := make([]string, 0, len(prev.PolicyGroups))
	for _, g := range prev.PolicyGroups {
		gotOrder = append(gotOrder, g.Name)
		if g.Name == "GLOBAL" {
			t.Fatalf("offline preview must not synthesize GLOBAL: %+v", prev.PolicyGroups)
		}
		if g.Name == "Z-手动切换" && (g.Type != "Selector" || g.Current != "DIRECT") {
			t.Fatalf("Z-手动切换 should keep DIRECT as default Selector: %+v", g)
		}
		if g.Name == "M-负载均衡" && (g.Type != "LoadBalance" || g.Current != "") {
			t.Fatalf("LoadBalance must have normalized type and empty Current (no fake exit): %+v", g)
		}
		if g.Name == "A-自动测速" && g.Type != "URLTest" {
			t.Fatalf("URLTest type normalization failed: %+v", g)
		}
	}
	if !reflect.DeepEqual(gotOrder, wantOrder) {
		t.Fatalf("offline preview order = %v, want %v", gotOrder, wantOrder)
	}

	// Settings.Plan with nothing saved: the automatic MATCH target is the
	// primary group, GroupOrder matches YAML order.
	cand, err := s.settings.Plan(t.Context(), store, int64(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if cand.PrimaryGroup != "B-漏网之鱼" {
		t.Fatalf("automatic candidate PrimaryGroup = %q, want B-漏网之鱼", cand.PrimaryGroup)
	}
	if !reflect.DeepEqual(cand.GroupOrder, wantOrder) {
		t.Fatalf("candidate GroupOrder = %v, want %v", cand.GroupOrder, wantOrder)
	}

	// 2. Bind primaryGroup via POST /v1/profiles/update.
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(pid)+`,"primaryGroup":"Z-手动切换"}`), http.StatusOK, nil)
	if got := readProfileListPrimary(); got == nil || *got != "Z-手动切换" {
		t.Fatalf("/v1/profiles primaryGroup = %v, want Z-手动切换", got)
	}
	if got := readDetailPrimary(); got == nil || *got != "Z-手动切换" {
		t.Fatalf("/v1/profiles/detail primaryGroup = %v, want Z-手动切换", got)
	}
	prev = readPreview()
	if prev.Primary != "Z-手动切换" || prev.PrimaryGroup != "Z-手动切换" || prev.PrimaryGroupStatus != compiler.PrimaryGroupBound {
		t.Fatalf("bound preview = (primary=%q, primaryGroup=%q, status=%q)", prev.Primary, prev.PrimaryGroup, prev.PrimaryGroupStatus)
	}
	cand, err = s.settings.Plan(t.Context(), store, int64(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if cand.PrimaryGroup != "Z-手动切换" {
		t.Fatalf("bound candidate PrimaryGroup = %q, want Z-手动切换", cand.PrimaryGroup)
	}

	// 3. Tri-state: omitting primaryGroup on profile update preserves the bound value.
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(pid)+`,"name":"Airport Renamed"}`), http.StatusOK, nil)
	if got := readDetailPrimary(); got == nil || *got != "Z-手动切换" {
		t.Fatalf("omitted primaryGroup cleared binding: got %v", got)
	}

	// 4. Tri-state: passing explicit null clears primaryGroup, which returns
	// it to the automatic MATCH target.
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(pid)+`,"primaryGroup":null}`), http.StatusOK, nil)
	if got := readDetailPrimary(); got != nil {
		t.Fatalf("null primaryGroup did not clear binding: got %q", *got)
	}
	prev = readPreview()
	if prev.PrimaryGroup != "B-漏网之鱼" || prev.PrimaryGroupStatus != compiler.PrimaryGroupAuto {
		t.Fatalf("after clear, preview = %q (%q), want B-漏网之鱼 (auto)", prev.PrimaryGroup, prev.PrimaryGroupStatus)
	}

	// 5. Re-bind and verify portable ZIP backup preserves primary_group.
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(pid)+`,"primaryGroup":"Z-手动切换"}`), http.StatusOK, nil)
	backupBytes := call(t, s, http.MethodPost, "/v1/backup/export", BackupExportRequest{Passphrase: "phase2-secret"}, http.StatusOK, nil)
	restoredRoot := t.TempDir()
	restoredStore, err := catalog.OpenStore(t.Context(), filepath.Join(restoredRoot, "restored.db"), filepath.Join(restoredRoot, "data"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = restoredStore.Close() }()
	prepared, err := archive.PrepareRestore(backupBytes, "phase2-secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepared.Apply(t.Context(), restoredStore, archive.Options{}); err != nil {
		t.Fatalf("restore backup: %v", err)
	}
	restoredDetail, err := restoredStore.Detail(t.Context(), int64(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if restoredDetail.Profile.PrimaryGroup == nil || *restoredDetail.Profile.PrimaryGroup != "Z-手动切换" {
		t.Fatalf("portable backup lost primary_group: got %v", restoredDetail.Profile.PrimaryGroup)
	}

	// 6. Subscription refresh removes bound group -> DB preserves value, status becomes "missing".
	if _, err := store.RefreshSubscription(t.Context(), int64(created.ID), catalogtest.Content(v2MissingYAML), catalog.RefreshOptions{Validate: compiler.ValidateSource}); err != nil {
		t.Fatalf("refresh v2MissingYAML: %v", err)
	}
	if got := readDetailPrimary(); got == nil || *got != "Z-手动切换" {
		t.Fatalf("refresh deleting bound group must not clear DB primary_group: got %v", got)
	}
	prev = readPreview()
	if prev.Primary != "" || prev.PrimaryGroup != "Z-手动切换" || prev.PrimaryGroupStatus != compiler.PrimaryGroupMissing {
		t.Fatalf("missing preview = (primary=%q, primaryGroup=%q, status=%q)", prev.Primary, prev.PrimaryGroup, prev.PrimaryGroupStatus)
	}
	cand, err = s.settings.Plan(t.Context(), store, int64(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if cand.PrimaryGroup != "" {
		t.Fatalf("missing primaryGroup must not be passed to Candidate: got %q", cand.PrimaryGroup)
	}

	// 7. Subscription refresh changes bound group type to url-test -> DB preserves value, status becomes "invalid_type".
	if _, err := store.RefreshSubscription(t.Context(), int64(created.ID), catalogtest.Content(v3InvalidTypeYAML), catalog.RefreshOptions{Validate: compiler.ValidateSource}); err != nil {
		t.Fatalf("refresh v3InvalidTypeYAML: %v", err)
	}
	if got := readDetailPrimary(); got == nil || *got != "Z-手动切换" {
		t.Fatalf("refresh changing type must not clear DB primary_group: got %v", got)
	}
	prev = readPreview()
	if prev.Primary != "" || prev.PrimaryGroup != "Z-手动切换" || prev.PrimaryGroupStatus != compiler.PrimaryGroupInvalidType {
		t.Fatalf("invalid_type preview = (primary=%q, primaryGroup=%q, status=%q)", prev.Primary, prev.PrimaryGroup, prev.PrimaryGroupStatus)
	}
	cand, err = s.settings.Plan(t.Context(), store, int64(created.ID))
	if err != nil {
		t.Fatal(err)
	}
	if cand.PrimaryGroup != "" {
		t.Fatalf("invalid_type primaryGroup must not be passed to Candidate: got %q", cand.PrimaryGroup)
	}

	// 8. Failed subscription refresh (invalid YAML) preserves DB primary_group unchanged.
	if _, err := store.RefreshSubscription(t.Context(), int64(created.ID), catalogtest.Content("not: [valid: yaml"), catalog.RefreshOptions{Validate: compiler.ValidateSource}); err == nil {
		t.Fatal("expected invalid refresh to fail")
	}
	if got := readDetailPrimary(); got == nil || *got != "Z-手动切换" {
		t.Fatalf("failed refresh must preserve DB primary_group: got %v", got)
	}
}

func TestPhase2CustomGlobalAndBuiltInTemplateAndBorrowLibrary(t *testing.T) {
	const customGlobalYAML = `
proxies:
  - {name: HK-01, type: ss, server: 198.51.100.1, port: 443, cipher: aes-128-gcm, password: p1}
proxy-groups:
  - {name: GLOBAL, type: select, proxies: [主出口, DIRECT]}
  - {name: 主出口, type: select, proxies: [HK-01, DIRECT]}
rules:
  - MATCH,主出口
`
	s, store := testAPI(t)

	// 1. User-declared GLOBAL is preserved in offline preview; the primary
	// group is the MATCH target, never GLOBAL.
	var created Profile
	call(t, s, http.MethodPost, "/v1/profiles/import", ImportRequest{
		Name:    "CustomGlobal",
		Content: []byte(customGlobalYAML),
	}, http.StatusCreated, &created)
	subPID := strconv.FormatInt(int64(created.ID), 10)
	rawPrev := call(t, s, http.MethodPost, "/v1/compile/preview", json.RawMessage(`{"profileId":`+strconv.Quote(subPID)+`}`), http.StatusOK, nil)
	var subPrev previewView
	if err := json.Unmarshal(rawPrev, &subPrev); err != nil {
		t.Fatal(err)
	}
	if subPrev.PrimaryGroupStatus != compiler.PrimaryGroupAuto || subPrev.Primary != "主出口" {
		t.Fatalf("the primary group must be the MATCH target 主出口: %+v", subPrev)
	}
	if len(subPrev.PolicyGroups) != 2 || subPrev.PolicyGroups[0].Name != "GLOBAL" || subPrev.PolicyGroups[1].Name != "主出口" {
		t.Fatalf("user-declared GLOBAL must remain in declared order in offline preview: %+v", subPrev.PolicyGroups)
	}

	// 2. Built-in library profile with template:bypass_cn binds explicitly to 节点选择.
	libID, _, err := store.ImportOwnNodes(t.Context(), []catalog.SubscriptionNode{{
		Name: "Own-JP",
		Type: "ss",
		Spec: catalog.Config{
			"name": "Own-JP", "type": "ss", "server": "198.51.100.9", "port": 443, "cipher": "aes-128-gcm", "password": "pw",
		},
	}}, true)
	if err != nil {
		t.Fatal(err)
	}
	libPID := strconv.FormatInt(libID, 10)
	rawLibPrev := call(t, s, http.MethodPost, "/v1/compile/preview", json.RawMessage(`{"profileId":`+strconv.Quote(libPID)+`}`), http.StatusOK, nil)
	var libPrev previewView
	if err := json.Unmarshal(rawLibPrev, &libPrev); err != nil {
		t.Fatal(err)
	}
	if libPrev.PrimaryGroup != "节点选择" || libPrev.PrimaryGroupStatus != compiler.PrimaryGroupBound {
		t.Fatalf("built-in library template must bind 节点选择: %+v", libPrev)
	}

	// 3. Library switching to borrow:<subID> shows the lender's MATCH target as automatic,
	//    and supports explicit primaryGroup binding via POST /v1/profiles/update.
	borrowSrc := "borrow:" + subPID
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(libPID)+`,"ruleSource":`+strconv.Quote(borrowSrc)+`}`), http.StatusOK, nil)
	rawBorrowPrev := call(t, s, http.MethodPost, "/v1/compile/preview", json.RawMessage(`{"profileId":`+strconv.Quote(libPID)+`}`), http.StatusOK, nil)
	var borrowPrev previewView
	if err := json.Unmarshal(rawBorrowPrev, &borrowPrev); err != nil {
		t.Fatal(err)
	}
	if borrowPrev.PrimaryGroup != "主出口" || borrowPrev.PrimaryGroupStatus != compiler.PrimaryGroupAuto {
		t.Fatalf("unbound library borrow:* = (%q, %q), want the MATCH target 主出口 (auto)", borrowPrev.PrimaryGroup, borrowPrev.PrimaryGroupStatus)
	}
	// Explicitly bind primaryGroup on library profile.
	call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(libPID)+`,"primaryGroup":"主出口"}`), http.StatusOK, nil)
	rawBoundBorrow := call(t, s, http.MethodPost, "/v1/compile/preview", json.RawMessage(`{"profileId":`+strconv.Quote(libPID)+`}`), http.StatusOK, nil)
	var boundBorrowPrev previewView
	if err := json.Unmarshal(rawBoundBorrow, &boundBorrowPrev); err != nil {
		t.Fatal(err)
	}
	if boundBorrowPrev.PrimaryGroup != "主出口" || boundBorrowPrev.PrimaryGroupStatus != compiler.PrimaryGroupBound {
		t.Fatalf("explicitly bound library borrow:* = (%q, %q), want (主出口, bound)", boundBorrowPrev.PrimaryGroup, boundBorrowPrev.PrimaryGroupStatus)
	}
	// Verify empty string primaryGroup is rejected cleanly with 400.
	rawErr := call(t, s, http.MethodPost, "/v1/profiles/update", json.RawMessage(`{"profileId":`+strconv.Quote(libPID)+`,"primaryGroup":"   "}`), http.StatusBadRequest, nil)
	if !strings.Contains(string(rawErr), "InvalidRequest") || !strings.Contains(string(rawErr), "primary group") {
		t.Fatalf("blank primaryGroup should return InvalidRequest: %s", rawErr)
	}
}
