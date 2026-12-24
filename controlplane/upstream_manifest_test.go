package controlplane

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type upstreamManifest struct {
	Schema    int `json:"schema"`
	Toolchain struct {
		Go     string `json:"go"`
		Source string `json:"source"`
	} `json:"toolchain"`
	Engines map[string]struct {
		Repository string `json:"repository"`
		Tag        string `json:"tag"`
		Commit     string `json:"commit"`
		License    string `json:"license"`
		Build      struct {
			Entry string            `json:"entry"`
			Env   map[string]string `json:"env"`
			Flags []string          `json:"flags"`
		} `json:"build"`
		Artifacts map[string]struct {
			File   string `json:"file"`
			SHA256 string `json:"sha256"`
		} `json:"artifacts"`
	} `json:"engines"`
}

func readUpstreamManifest(t *testing.T) upstreamManifest {
	t.Helper()
	data, err := os.ReadFile("upstream-manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	delete(raw, "comment")
	trimmed, _ := json.Marshal(raw)
	var m upstreamManifest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("manifest: %v", err)
	}
	if m.Schema != 1 {
		t.Fatalf("schema = %d", m.Schema)
	}
	return m
}

// Android's Xray and embedded mihomo are built through Go modules, not from
// the manifest's sources; they are the same releases.
func TestAndroidEnginesMatchTheManifest(t *testing.T) {
	m := readUpstreamManifest(t)
	for name, mod := range map[string][2]string{
		"mihomo": {"../core/go.mod", "github.com/metacubex/mihomo"},
		"xray":   {"../plugins/xray/go.mod", "github.com/xtls/xray-core"},
	} {
		b, err := os.ReadFile(mod[0])
		if err != nil {
			t.Fatal(err)
		}
		// A tag that is no Go version of the module (Xray's v26.12.22) stands
		// in go.mod as its commit's pseudo-version.
		e := m.Engines[name]
		if !regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(mod[1]) + ` (` + regexp.QuoteMeta(e.Tag) + `|v\S+-` + e.Commit[:12] + `)(\s|$)`).Match(b) {
			t.Errorf("%s does not require %s %s (%s)", mod[0], mod[1], e.Tag, e.Commit)
		}
	}
}

// The manifest is the one record of which upstream engines MimoX ships;
// CI builds them from the same repository, tag, commit and flags, so the
// two cannot drift apart.
func TestUpstreamManifestMatchesCI(t *testing.T) {
	m := readUpstreamManifest(t)

	goMod, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if want := regexp.MustCompile(`(?m)^go (\S+?)\r?$`).FindSubmatch(goMod); want == nil || m.Toolchain.Go != string(want[1]) || m.Toolchain.Source != "controlplane/go.mod" {
		t.Fatalf("toolchain = %+v, go.mod says %q", m.Toolchain, want)
	}

	ci, err := os.ReadFile("../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(ci), "go build -mod=readonly -trimpath -o \"$output\" \"$entry\"") {
		t.Fatal("CI no longer builds the stock engines with -mod=readonly -trimpath; update the manifest with it")
	}
	stockBuild := regexp.MustCompile(`(?m)^[ \t]*stock_build ([^ ]+) ([^ ]+) ([^ ]+) ([^ ]+) `)
	builds := stockBuild.FindAllStringSubmatch(string(ci), -1)
	if len(builds) != len(m.Engines) {
		t.Fatalf("CI builds %d stock engines, the manifest lists %d", len(builds), len(m.Engines))
	}
	hex := regexp.MustCompile(`^[0-9a-f]+$`)
	licenses := map[string]string{"mihomo": "GPL-3.0", "xray": "MPL-2.0"}
	for name, e := range m.Engines {
		found := false
		for _, b := range builds {
			if b[1] == e.Repository {
				found = true
				if b[2] != e.Tag || b[3] != e.Commit || b[4] != e.Build.Entry {
					t.Errorf("%s: CI builds %s %s %s, manifest says %s %s %s", name, b[2], b[3], b[4], e.Tag, e.Commit, e.Build.Entry)
				}
			}
		}
		if !found {
			t.Errorf("%s: CI does not build %s", name, e.Repository)
		}
		if len(e.Commit) != 40 || !hex.MatchString(e.Commit) {
			t.Errorf("%s: commit %q is not a full SHA-1", name, e.Commit)
		}
		if e.License != licenses[name] {
			t.Errorf("%s: license %q, want %q", name, e.License, licenses[name])
		}
		if e.Build.Env["CGO_ENABLED"] != "0" || strings.Join(e.Build.Flags, " ") != "-mod=readonly -trimpath" {
			t.Errorf("%s: build %+v differs from CI", name, e.Build)
		}
		for target, a := range e.Artifacts {
			if a.File == "" || (strings.HasPrefix(target, "windows/") != strings.HasSuffix(a.File, ".exe")) {
				t.Errorf("%s %s: file %q", name, target, a.File)
			}
			if a.SHA256 != "" && (len(a.SHA256) != 64 || !hex.MatchString(a.SHA256)) {
				t.Errorf("%s %s: sha256 %q is not lowercase hex SHA-256", name, target, a.SHA256)
			}
		}
		if _, ok := e.Artifacts["windows/amd64"]; !ok {
			t.Errorf("%s: no windows/amd64 artifact", name)
		}
	}
}

// The release build of the engines reads everything from the manifest: a
// version, commit or Go release written into the workflow would let the
// two drift. Pinned hashes are enforced by the workflow and by
// tools/build_desktop.ps1 -VerifyChecksums.
func TestUpstreamEngineWorkflowBuildsFromTheManifest(t *testing.T) {
	m := readUpstreamManifest(t)
	for name, e := range m.Engines {
		targets := slices.Sorted(func(yield func(string) bool) {
			for target := range e.Artifacts {
				if !yield(target) {
					return
				}
			}
		})
		if want := []string{"darwin/arm64", "linux/amd64", "linux/arm64", "windows/amd64"}; !slices.Equal(targets, want) {
			t.Errorf("%s builds %v, want %v", name, targets, want)
		}
	}

	data, err := os.ReadFile("../.github/workflows/build-upstream-engines.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		On struct {
			Dispatch struct {
				Inputs map[string]struct {
					Type    string `yaml:"type"`
					Default any    `yaml:"default"`
				} `yaml:"inputs"`
			} `yaml:"workflow_dispatch"`
		} `yaml:"on"`
		Env  map[string]string         `yaml:"env"`
		Jobs map[string]map[string]any `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(data, &wf); err != nil {
		t.Fatalf("workflow: %v", err)
	}
	var triggers struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(data, &triggers); err != nil || len(triggers.On) != 1 || triggers.On["workflow_dispatch"] == nil {
		t.Errorf("triggers %v (%v): the engine build runs only when a maintainer starts it", triggers.On, err)
	}
	if in := wf.On.Dispatch.Inputs["require_pinned"]; in.Type != "boolean" || in.Default != false {
		t.Errorf("require_pinned input = %+v, want a boolean defaulting to false", in)
	}
	if wf.Env["MANIFEST"] != "controlplane/upstream-manifest.json" {
		t.Errorf("workflow reads %q, not the manifest", wf.Env["MANIFEST"])
	}
	for _, job := range []string{"plan", "build", "collect"} {
		if wf.Jobs[job] == nil {
			t.Errorf("workflow has no %s job", job)
		}
	}
	text := string(data)
	for _, read := range []string{".toolchain.go", ".build.flags", ".build.env", ".build.entry", ".commit", ".tag", ".repository",
		".artifacts", "GOTOOLCHAIN: local", "SHA256SUMS.txt", "upstream-manifest.pinned.json", "MISMATCH", "REQUIRE_PINNED"} {
		if !strings.Contains(text, read) {
			t.Errorf("workflow no longer has %q", read)
		}
	}
	written := []string{m.Toolchain.Go}
	for _, e := range m.Engines {
		written = append(written, e.Repository, e.Tag, e.Commit, e.Commit[:12])
	}
	for _, literal := range written {
		if strings.Contains(text, literal) {
			t.Errorf("workflow hard-codes %q; read it from the manifest", literal)
		}
	}

	script, err := os.ReadFile("../tools/build_desktop.ps1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), "if (($pin -and $pin -ne $hash) -or ($VerifyChecksums -and -not $pin)) { $bad += $artifact.file }") {
		t.Error("build_desktop.ps1 no longer refuses a mismatching pin, or an empty one under -VerifyChecksums")
	}
}
