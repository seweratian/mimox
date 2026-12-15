package main

import (
	"embed"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/api"
)

//go:embed geo/GeoSite.dat geo/geoip.metadb
var geo embed.FS

// Run under the daemon's directory lock, after restore and before serving (and
// before each preflight check). Keep valid user updates; automatically repair
// missing, empty, or corrupted/truncated files with the bundled databases.
func seedGeo(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	for _, name := range []string{"GeoSite.dat", "geoip.metadb"} {
		path := filepath.Join(dir, name)
		if existing, err := os.ReadFile(path); err == nil && api.ValidateGeo(name, existing) == nil {
			continue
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
