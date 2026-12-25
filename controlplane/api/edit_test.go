package api

import (
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
)

const editedYAML = `proxies:
- {name: JP, type: ss, server: jp.example.invalid, port: 443, cipher: aes-128-gcm, password: p}
- {name: US, type: ss, server: us.example.invalid, port: 443, cipher: aes-128-gcm, password: p}
proxy-groups:
- {name: Main, type: select, proxies: [JP, US]}
rules: ["MATCH,Main"]
`

func localProfile(t *testing.T, store *catalog.Store) (int64, map[string]any) {
	t.Helper()
	id, _, err := store.CreateLocalYAML(t.Context(), "local", []byte(editedYAML), catalog.RefreshOptions{Validate: compiler.ValidateSource})
	if err != nil {
		t.Fatal(err)
	}
	return id, map[string]any{"profileId": strconv.FormatInt(id, 10)}
}

// An edited source keeps the nodes it still has, with what the user did to
// them, and is refused when it is broken or was replaced meanwhile.
func TestProfileYAMLEdit(t *testing.T) {
	s, store := testAPI(t)
	id, body := localProfile(t, store)
	var source struct {
		profileYAMLView
		UnreachableRules int `json:"unreachableRules"`
	}
	call(t, s, http.MethodPost, "/v1/profiles/yaml", body, http.StatusOK, &source)
	if string(source.Content) != editedYAML || source.Revision == "" {
		t.Fatalf("source = %+v", source)
	}
	before, err := store.Snapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	us := before.Nodes[1].ID
	call(t, s, http.MethodPost, "/v1/nodes/update", map[string]any{"nodeId": ID(us), "remark": "mine"}, http.StatusOK, nil)
	epoch, err := store.Epoch(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteSelection(t.Context(), id, "Main", epoch, &catalog.Selection{Member: catalog.Member{Node: &us}}); err != nil {
		t.Fatal(err)
	}

	save := func(content string, status int) string {
		t.Helper()
		return string(call(t, s, http.MethodPost, "/v1/profiles/yaml/save", map[string]any{
			"profileId": ID(id), "revision": source.Revision, "content": []byte(content)}, status, nil))
	}
	for content, want := range map[string]string{
		"proxies: [\n":               "line",
		"trojan://p@h.invalid:443#a": "YAML",
	} {
		if got := save(content, http.StatusUnprocessableEntity); !strings.Contains(got, want) {
			t.Errorf("%q refused with %s, want %q in it", content, got, want)
		}
	}
	edited := strings.Replace(strings.Replace(editedYAML, "- {name: JP", "- {name: SG", 1), "[JP, US]", "[SG, US]", 1)
	save(edited, http.StatusOK)
	after, err := store.Snapshot(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range after.Nodes {
		if n.UpstreamName == "US" && (n.ID != us || n.Remark == nil || *n.Remark != "mine") {
			t.Errorf("US lost its identity: %+v", n)
		}
	}
	if chosen := after.Selections["Main"].Member.Node; chosen == nil || *chosen != us {
		t.Errorf("choice = %+v", after.Selections)
	}
	if got := save(editedYAML, http.StatusConflict); !strings.Contains(got, "SourceChanged") {
		t.Errorf("an edit of the replaced text: %s", got)
	}
	call(t, s, http.MethodPost, "/v1/profiles/yaml", body, http.StatusOK, &source)
	if string(source.Content) != edited || source.UnreachableRules != 0 {
		t.Errorf("saved source = %s, %d unreachable", source.Content, source.UnreachableRules)
	}
	// Rules after MATCH are saved, and counted for the editor.
	late := strings.Replace(edited, `"MATCH,Main"`, `"MATCH,Main", "DOMAIN,late.example,DIRECT"`, 1)
	if got := save(late, http.StatusOK); got != `{"unreachableRules":1}`+"\n" {
		t.Errorf("saving a rule after MATCH = %q", got)
	}
}

// A test run answers with the console and the failure of the script being
// edited, after the profile's other overrides, and stores nothing.
func TestOverrideTestRun(t *testing.T) {
	s, store := testAPI(t)
	id, _ := localProfile(t, store)
	stored := func(name, content string) (saved struct{ ID ID }) {
		t.Helper()
		call(t, s, http.MethodPost, "/v1/overrides/upsert", map[string]any{"profileId": ID(id), "name": name, "kind": "script",
			"content": content, "enabled": name != "off", "priority": "0"}, http.StatusOK, &saved)
		return saved
	}
	stored("first", `function main(c) { console.log("first"); c["log-level"] = "error"; return c }`)
	off := stored("off", `function main(c) { console.log("stored"); return c }`)
	type answer struct {
		Output []string
		Error  *string
	}
	run := func(fields map[string]any, status int) (out answer) {
		t.Helper()
		body := map[string]any{"profileId": ID(id), "name": "draft", "priority": "0"}
		for k, v := range fields {
			body[k] = v
		}
		call(t, s, http.MethodPost, "/v1/overrides/test", body, status, &out)
		return out
	}
	got := run(map[string]any{"content": `function main(c, name) { console.log(c["log-level"], name); return c }`}, http.StatusOK)
	if got.Error != nil || len(got.Output) != 1 || got.Output[0] != "error local" {
		t.Errorf("draft = %+v", got)
	}
	got = run(map[string]any{"content": `function main(c) { console.log("a"); throw new Error("oops") }`}, http.StatusOK)
	if got.Error == nil || !strings.Contains(*got.Error, "oops") || len(got.Output) != 1 {
		t.Errorf("failed draft = %+v", got)
	}
	if got = run(map[string]any{"id": off.ID}, http.StatusOK); got.Error != nil || len(got.Output) != 1 || got.Output[0] != "stored" {
		t.Errorf("stored text = %+v", got)
	}
	run(nil, http.StatusBadRequest)
	run(map[string]any{"id": "999"}, http.StatusNotFound)
	snap, err := store.Snapshot(t.Context(), id)
	if err != nil || len(snap.Overrides) != 1 {
		t.Errorf("overrides after the runs = %+v, %v", snap.Overrides, err)
	}
}
