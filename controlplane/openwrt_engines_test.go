package controlplane

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The official releases OpenWrt accepts are the same upstream version as the
// shared manifest, and must carry the tag they are listed for.
func TestOpenWrtEnginesMatchTheManifest(t *testing.T) {
	data, err := os.ReadFile("openwrt-engines.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Schema  int    `json:"schema"`
		Comment string `json:"comment"`
		Engines map[string]struct {
			Tag       string   `json:"tag"`
			Commit    string   `json:"commit"`
			Tags      []string `json:"tags"`
			Artifacts map[string]struct {
				URL           string `json:"url"`
				ArchiveSHA256 string `json:"archiveSha256"`
				SHA256        string `json:"sha256"`
			} `json:"artifacts"`
		} `json:"engines"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatal(err)
	}
	release, stock := doc.Engines["mihomo"], readUpstreamManifest(t).Engines["mihomo"]
	if doc.Schema != 1 || len(doc.Engines) != 1 || release.Tag != stock.Tag || release.Commit != stock.Commit {
		t.Fatalf("schema %d, mihomo %s %s; the manifest says %s %s", doc.Schema, release.Tag, release.Commit, stock.Tag, stock.Commit)
	}
	if !slices.Contains(release.Tags, "with_gvisor") {
		t.Error("the releases are listed for with_gvisor")
	}
	digest := regexp.MustCompile(`^[0-9a-f]{64}$`)
	for _, target := range []string{"linux/amd64", "linux/arm64"} {
		a := release.Artifacts[target]
		if !digest.MatchString(a.SHA256) || !digest.MatchString(a.ArchiveSHA256) || a.SHA256 == stock.Artifacts[target].SHA256 {
			t.Errorf("%s: digests %q %q", target, a.SHA256, a.ArchiveSHA256)
		}
		if !strings.HasPrefix(a.URL, strings.TrimSuffix(stock.Repository, ".git")+"/releases/download/"+release.Tag+"/") {
			t.Errorf("%s: url %q", target, a.URL)
		}
	}
	if len(release.Artifacts) != 2 {
		t.Errorf("%d targets", len(release.Artifacts))
	}
}
