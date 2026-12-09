package controlplane

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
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

// The manifest is the one record of which upstream engines MimoX ships;
// CI builds them from the same repository, tag, commit and flags, so the
// two cannot drift apart.
func TestUpstreamManifestMatchesCI(t *testing.T) {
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
