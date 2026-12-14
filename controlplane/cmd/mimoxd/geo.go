package main

import (
	"embed"
	"errors"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

//go:embed geo/GeoSite.dat geo/geoip.metadb
var geo embed.FS

// Run under the daemon's directory lock, after restore and before serving.
// Keep user updates. A zero-length file can remain from an interrupted fetch.
func seedGeo(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, name := range []string{"GeoSite.dat", "geoip.metadb"} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err == nil && info.Size() > 0 {
			continue
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		b, err := geo.ReadFile("geo/" + name)
		if err != nil {
			return err
		}
		if err := localhost.WritePrivate(path, b); err != nil {
			return err
		}
	}
	return nil
}
