package controlplane

import (
	"os"
	"runtime"
	"testing"
)

// Only the OpenWrt build recognizes the official releases; every build
// recognizes the shared manifest's artifacts and nothing else.
func TestVerifiedTag(t *testing.T) {
	host := runtime.GOOS + "/" + runtime.GOARCH
	if digest := pins["mihomo"].Artifacts[host].SHA256; digest != "" && VerifiedTag("mihomo", digest) != pins["mihomo"].Tag {
		t.Error("the manifest's own artifact is not recognized")
	}
	data, err := os.ReadFile("openwrt-engines.json")
	if err != nil {
		t.Fatal(err)
	}
	if digest := readPins(data)["mihomo"].Artifacts[host].SHA256; digest != "" {
		want := ""
		if releasePins != nil {
			want = pins["mihomo"].Tag
		}
		if got := VerifiedTag("mihomo", digest); got != want {
			t.Errorf("official release = %q, want %q", got, want)
		}
		if VerifiedTag("xray", digest) != "" {
			t.Error("a digest is recognized for another engine")
		}
	}
	if VerifiedTag("mihomo", "") != "" || VerifiedTag("mihomo", "00") != "" {
		t.Error("an unknown digest is recognized")
	}
}
