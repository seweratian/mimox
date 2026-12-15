package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/seweratian/mimox/controlplane/api"
)

func TestSeedGeoKeepsValidUserUpdatesAndHealsCorruptFiles(t *testing.T) {
	dir := t.TempDir()
	site, ip := filepath.Join(dir, "GeoSite.dat"), filepath.Join(dir, "geoip.metadb")
	if err := seedGeo(dir); err != nil {
		t.Fatal(err)
	}
	bundledSite, err := os.ReadFile(site)
	if err != nil || len(bundledSite) == 0 || api.ValidateGeo("GeoSite.dat", bundledSite) != nil {
		t.Fatalf("bundled GeoSite.dat invalid: len=%d err=%v", len(bundledSite), err)
	}
	bundledIP, err := os.ReadFile(ip)
	if err != nil || len(bundledIP) == 0 || api.ValidateGeo("geoip.metadb", bundledIP) != nil {
		t.Fatalf("bundled geoip.metadb invalid: len=%d err=%v", len(bundledIP), err)
	}

	// Valid user update is preserved.
	validUpdate := []byte{10, 9, 10, 2, 'C', 'N', 18, 3, 18, 1, 'a'}
	if err := os.WriteFile(site, validUpdate, 0600); err != nil {
		t.Fatal(err)
	}
	// Truncated / empty geoip.metadb is repaired.
	if err := os.Truncate(ip, 0); err != nil {
		t.Fatal(err)
	}
	if err := seedGeo(dir); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(site); err != nil || !bytes.Equal(data, validUpdate) {
		t.Fatal("replaced valid user update")
	}
	if data, err := os.ReadFile(ip); err != nil || !bytes.Equal(data, bundledIP) {
		t.Fatal("failed to repair empty geoip.metadb")
	}

	// Non-zero corrupted/truncated GeoSite.dat and geoip.metadb are automatically repaired.
	if err := os.WriteFile(site, []byte("<html>502 Bad Gateway</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ip, bundledIP[:64], 0600); err != nil {
		t.Fatal(err)
	}
	if err := seedGeo(dir); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(site); err != nil || !bytes.Equal(data, bundledSite) {
		t.Fatal("failed to heal corrupted non-zero GeoSite.dat")
	}
	if data, err := os.ReadFile(ip); err != nil || !bytes.Equal(data, bundledIP) {
		t.Fatal("failed to heal truncated non-zero geoip.metadb")
	}
}
