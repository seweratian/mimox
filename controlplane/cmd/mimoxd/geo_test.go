package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeedGeoKeepsUserUpdates(t *testing.T) {
	dir := t.TempDir()
	site, ip := filepath.Join(dir, "GeoSite.dat"), filepath.Join(dir, "geoip.metadb")
	if err := seedGeo(dir); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(site); err != nil || info.Size() == 0 {
		t.Fatal("missing bundled sites")
	}
	if err := os.WriteFile(site, []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(ip, 0); err != nil {
		t.Fatal(err)
	}
	if err := seedGeo(dir); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(site); err != nil || string(data) != "newer" {
		t.Fatal("replaced update")
	}
	if info, err := os.Stat(ip); err != nil || info.Size() == 0 {
		t.Fatal("empty database")
	}
}
