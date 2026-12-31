// Package controlplane exposes the audited engine pins to product hosts.
package controlplane

import (
	_ "embed"
	"encoding/json"
	"runtime"
)

//go:embed upstream-manifest.json
var manifest []byte

type pin struct {
	Tag       string
	Artifacts map[string]struct{ SHA256 string }
}

var pins = readPins(manifest)

// releasePins are official upstream releases a platform accepts besides its
// own builds; only the OpenWrt build has any.
var releasePins map[string]pin

func readPins(data []byte) map[string]pin {
	var doc struct{ Engines map[string]pin }
	if err := json.Unmarshal(data, &doc); err != nil {
		panic(err)
	}
	return doc.Engines
}

// EngineVersions reports the targets specified by the upstream manifest.
func EngineVersions() map[string]string {
	return map[string]string{"mihomo": pins["mihomo"].Tag, "xray": pins["xray"].Tag}
}

// VerifiedTag returns a version only for an exact host artifact match.
func VerifiedTag(name, digest string) string {
	for _, p := range []pin{pins[name], releasePins[name]} {
		if digest != "" && p.Artifacts[runtime.GOOS+"/"+runtime.GOARCH].SHA256 == digest {
			return p.Tag
		}
	}
	return ""
}
