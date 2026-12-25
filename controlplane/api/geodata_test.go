package api

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestGeoPublishedFiles(t *testing.T) {
	if os.Getenv("MIMOX_GEODATA_LIVE") != "1" {
		t.Skip("set MIMOX_GEODATA_LIVE=1 to verify the published databases")
	}
	srv, _ := testAPI(t)
	call(t, srv, "POST", "/v1/geodata/update", map[string]string{}, 200, nil)
	for _, f := range srv.geoFiles() {
		if !f.Valid || f.Size == 0 {
			t.Fatalf("invalid %s", f.Name)
		}
		t.Log(f.Name, f.Size, f.SHA256)
	}
	b, err := readGeo(filepath.Join(srv.geoDir(), "geoip.metadb"))
	if err != nil {
		t.Fatal(err)
	}
	db, err := openGeoIP(b)
	if err != nil {
		t.Fatal(err)
	}
	for _, ip := range []string{"8.8.8.8", "2001:4860:4860::8888"} {
		code, err := db.country(netip.MustParseAddr(ip))
		if err != nil || len(code) != 2 {
			t.Fatalf("lookup %s: %q %v", ip, code, err)
		}
		t.Log(ip, code)
	}
	call(t, srv, "POST", "/v1/profiles/import", ImportRequest{Name: "sample", Content: []byte(privateFixture)}, 201, nil)
	var result struct{ Country, IPFamily string }
	call(t, srv, "POST", "/v1/nodes/location", map[string]string{"nodeId": "1"}, 200, &result)
	if result.IPFamily != "v4" || len(result.Country) != 2 {
		t.Fatalf("unexpected node location %+v", result)
	}
}

func TestGeoVerifiedPublication(t *testing.T) {
	srv, _ := testAPI(t)
	good := []byte{10, 9, 10, 2, 'C', 'N', 18, 3, 18, 1, 'a'}
	body := good
	validSum := true
	srv.geoFetch = func(_ context.Context, name string, max int64) ([]byte, error) {
		if strings.HasSuffix(name, ".sha256sum") {
			if !validSum {
				return []byte(strings.Repeat("0", 64)), nil
			}
			return fmt.Appendf(nil, "%x  %s\n", sha256.Sum256(body), strings.TrimSuffix(name, ".sha256sum")), nil
		}
		return body, nil
	}
	req := map[string]string{"name": "GeoSite.dat"}
	call(t, srv, "POST", "/v1/geodata/update", req, 200, nil)
	path := filepath.Join(srv.geoDir(), "GeoSite.dat")
	check := func() {
		data, err := os.ReadFile(path)
		if err != nil || string(data) != string(good) {
			t.Fatalf("previous file damaged: %x %v", data, err)
		}
	}
	check()
	validSum = false
	body = append(append([]byte{}, good...), good...)
	call(t, srv, "POST", "/v1/geodata/update", req, 502, nil)
	check()
	validSum = true
	call(t, srv, "POST", "/v1/geodata/update", map[string]string{}, 502, nil)
	check()
	body = []byte("<html>")
	call(t, srv, "POST", "/v1/geodata/update", req, 502, nil)
	check()
	call(t, srv, "POST", "/v1/geodata/update", map[string]string{"name": "../settings.json"}, 400, nil)
	srv.geoBusy.Store(true)
	call(t, srv, "POST", "/v1/geodata/update", req, 409, nil)
	call(t, srv, "GET", "/v1/geodata/status", nil, 200, nil)
}

func TestGeoIPDecoderLimits(t *testing.T) {
	for _, b := range [][]byte{{}, {32, 0}, {32, 1, 32, 0}, {255, 255, 255, 255}, {31, 4, 255, 255, 255}} {
		d := decoder{b: b, budget: 128}
		if _, _, ok := d.read(0, 0); ok {
			t.Fatalf("accepted %x", b)
		}
	}
	// One 24-bit node with both branches pointing to a two-letter string.
	b := append([]byte{0, 0, 17, 0, 0, 17}, make([]byte, 16)...)
	b = append(b, 66, 'u', 's')
	b = append(b, []byte("\xab\xcd\xefMaxMind.com")...)
	b = append(b, 227)
	for k, n := range map[string]byte{"node_count": 1, "record_size": 24, "ip_version": 4} {
		b = append(b, 64+byte(len(k)))
		b = append(b, k...)
		b = append(b, 161, n)
	}
	db, err := openGeoIP(b)
	if err != nil {
		t.Fatal(err)
	}
	if code, err := db.country(netip.MustParseAddr("1.2.3.4")); err != nil || code != "US" {
		t.Fatalf("country = %q %v", code, err)
	}
	for i := 0; i < len(b); i++ {
		if _, err := openGeoIP(b[:i]); err == nil {
			t.Fatalf("accepted truncation %d", i)
		}
	}
}

// bundledGeo is an engine that ships the databases.
type bundledGeo struct {
	RuntimeReader
	restore func() error
}

func (b bundledGeo) RestoreGeo() error { return b.restore() }

func TestGeoUpdateHealsCorruptLocalAndUsesActiveProxy(t *testing.T) {
	srv, store := openPersistenceServer(t)
	good := []byte{10, 9, 10, 2, 'C', 'N', 18, 3, 18, 1, 'a'}
	if err := os.MkdirAll(srv.geoDir(), 0700); err != nil {
		t.Fatal(err)
	}
	sitePath := filepath.Join(srv.geoDir(), "GeoSite.dat")
	if err := os.WriteFile(sitePath, []byte("corrupt-partial-geosite"), 0600); err != nil {
		t.Fatal(err)
	}
	srv.geoFetch = func(_ context.Context, _ string, _ int64) ([]byte, error) {
		return nil, fmt.Errorf("dial github.com: i/o timeout")
	}
	srv.runtime = bundledGeo{restore: func() error { return os.WriteFile(sitePath, good, 0600) }}

	// When local GeoSite.dat is corrupt and GitHub is unreachable, update heals from bundled copy.
	var res struct {
		RestoredBundled bool `json:"restoredBundled"`
	}
	call(t, srv, "POST", "/v1/geodata/update", map[string]string{"name": "GeoSite.dat"}, 200, &res)
	if !res.RestoredBundled {
		t.Fatal("expected restoredBundled=true")
	}
	if data, err := os.ReadFile(sitePath); err != nil || string(data) != string(good) {
		t.Fatalf("GeoSite.dat not healed: %x %v", data, err)
	}

	// Once local file is valid, a failed online update still reports 502 instead of silently succeeding.
	call(t, srv, "POST", "/v1/geodata/update", map[string]string{"name": "GeoSite.dat"}, 502, nil)

	// activeLocalProxy returns nil when idle and 127.0.0.1:<mixedPort> when live.
	if got := srv.activeLocalProxy(t.Context()); got != nil {
		t.Fatalf("idle proxy = %v, want nil", got)
	}
	_ = store
	sub := importFixtureProfile(t, srv, "GeoSub")
	submitAndWait(t, srv, session.Request{
		ClientID: "geo", RequestID: "start-1", Command: "start",
		Payload: session.Payload{ProfileID: sub},
	})
	if got := srv.activeLocalProxy(t.Context()); got == nil || got.String() != "http://127.0.0.1:12000" {
		t.Fatalf("live proxy = %v, want http://127.0.0.1:12000", got)
	}
}
