package catalog

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestParseShareLinksReadsOwnNodeSchemesAndReportsBadLines(t *testing.T) {
	text := strings.Join([]string{
		"socks5://dXNlcjpwYXNz@s.invalid:1080#Socks",
		"https://u:p@h.invalid:443#Web",
		"anytls://secret@a.invalid:443?sni=x.invalid&insecure=1#Any",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32,fd00::2/128&reserved=1,2,3&mtu=1420#WG",
		"wg://" + wgPrivate + "@w.invalid:51820#NoPeer",
		"ss://aes-128-gcm:synthetic@s.invalid:8388#SS",
	}, "\n")
	nodes, warnings, err := ParseShareLinks(text)
	if err != nil {
		t.Fatal(err)
	}
	if len(nodes) != 5 || len(warnings) != 1 || !strings.HasPrefix(warnings[0], "line 5:") {
		t.Fatalf("nodes %d, warnings %v", len(nodes), warnings)
	}
	want := []struct{ name, kind, key, value string }{
		{"Socks", "socks5", "username", "user"},
		{"Web", "http", "tls", "true"},
		{"Any", "anytls", "skip-cert-verify", "true"},
		{"WG", "wireguard", "ipv6", "fd00::2"},
		{"SS", "ss", "cipher", "aes-128-gcm"},
	}
	for i, w := range want {
		n := nodes[i]
		if n.Name != w.name || n.Type != w.kind || YAMLText(n.Spec[w.key]) != w.value {
			t.Errorf("node %d: %s %s %v", i, n.Name, n.Type, n.Spec)
		}
	}
	if _, _, err := ParseShareLinks("proxies: []"); err == nil {
		t.Fatal("a YAML document is not a share link")
	}
}

const (
	wgPrivate = "cHJpdmF0ZS1rZXktZml4dHVyZS0zMi1ieXRlcy0tLS0="
	wgPublic  = "cHVibGljLWtleS1maXh0dXJlLTMyLWJ5dGVzLS0tLS0="
)

func TestWireGuardLinksAreCheckedStrictly(t *testing.T) {
	short := "c2hvcnQta2V5" // "short-key", not 32 bytes
	bad := []string{
		"wg://" + short + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32",
		"wg://not*base64@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + short + "&address=10.0.0.2/32",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&presharedkey=" + short + "&address=10.0.0.2/32",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.300/32",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/33",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=fd00::2/129",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32,10.0.0.3/32",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32&mtu=100",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32&mtu=70000",
		"wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=10.0.0.2/32&mtu=x",
	}
	for _, link := range bad {
		nodes, warnings, _ := ParseShareLinks(link)
		if len(nodes) != 0 || len(warnings) != 1 {
			t.Errorf("accepted %q: %v", link, nodes)
			continue
		}
		for _, secret := range []string{wgPrivate, wgPublic, short, "not*base64"} {
			if strings.Contains(warnings[0], secret) {
				t.Errorf("warning leaks a key: %s", warnings[0])
			}
		}
	}
	nodes, _, err := ParseShareLinks("wg://" + wgPrivate + "@w.invalid:51820?publickey=" + wgPublic + "&address=fd00::2&mtu=1280")
	if err != nil || len(nodes) != 1 || nodes[0].Spec["mtu"] != int64(1280) || nodes[0].Spec["private-key"] != wgPrivate {
		t.Fatalf("a valid link: %v %v", nodes, err)
	}
}

func TestImportOwnNodesDoesNotDuplicateAndPicksOnRequest(t *testing.T) {
	s := openTestStore(t)
	nodes, _, err := ParseShareLinks("ss://aes-128-gcm:synthetic@s.invalid:8388#SS")
	if err != nil {
		t.Fatal(err)
	}
	lib, first, err := s.ImportOwnNodes(t.Context(), nodes, ImportTarget{})
	if err != nil {
		t.Fatal(err)
	}
	again, second, err := s.ImportOwnNodes(t.Context(), nodes, ImportTarget{Pick: true})
	if err != nil {
		t.Fatal(err)
	}
	if again != lib || first[0] != second[0] {
		t.Fatalf("re-import made another node: %v %v", first, second)
	}
	d, err := s.Detail(t.Context(), lib)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.OwnNodes) != 1 || len(d.Nodes) != 1 || d.OwnNodes[0].Source != "user" || !d.OwnNodes[0].InLibrary {
		t.Fatalf("library detail: %+v", d)
	}
}

// A server that changed its certificate hands out a new link for the same
// account: the node must follow it, under the name the user knows.
func TestImportAgainRenewsTheNode(t *testing.T) {
	s := openTestStore(t)
	importLink := func(pin, name string) int64 {
		t.Helper()
		nodes, _, err := ParseShareLinks("trojan://synthetic@s.invalid:443?security=tls&sni=h.invalid&pcs=" + strings.Repeat(pin, 32) + "#" + name)
		if err != nil {
			t.Fatal(err)
		}
		_, ids, err := s.ImportOwnNodes(t.Context(), nodes, ImportTarget{})
		if err != nil {
			t.Fatal(err)
		}
		return ids[0]
	}
	id := importLink("aa", "First")
	if err := s.PatchNode(t.Context(), id, NodePatch{UserPatch: &Config{"udp": false}}); err != nil {
		t.Fatal(err)
	}
	if again := importLink("bb", "Second"); again != id {
		t.Fatalf("another node: %d, not %d", again, id)
	}
	n, err := s.Node(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n.MihomoSpec["fingerprint"] != strings.Repeat("bb", 32) || n.MihomoSpec["name"] != "First" || n.UpstreamName != "First" {
		t.Errorf("not renewed: %v", n.MihomoSpec)
	}
	if n.UserPatch["udp"] != false || !n.NeedsReview {
		t.Errorf("the user's edit: %v, review %v", n.UserPatch, n.NeedsReview)
	}
}

func TestFirstPickMakesTheLibrary(t *testing.T) {
	s := openTestStore(t)
	var nodeID int64
	err := s.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO profiles(kind,name,url) VALUES('subscription','Airport','https://example.invalid/s')`)
		if err != nil {
			return err
		}
		sub, err := res.LastInsertId()
		if err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO nodes(owner_profile,source,type,upstream_name,fp_full,fp_core)
            VALUES(?,'subscription','ss','A','f1','c1')`, sub)
		if err != nil {
			return err
		}
		nodeID, err = res.LastInsertId()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddLibraryPick(t.Context(), nodeID); err != nil {
		t.Fatal(err)
	}
	var libraries, picked int
	err = s.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM profiles WHERE kind='library'`).Scan(&libraries); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM library_picks WHERE node_id=?`, nodeID).Scan(&picked)
	})
	if err != nil {
		t.Fatal(err)
	}
	if libraries != 1 || picked != 1 {
		t.Fatalf("after the first pick: %d libraries, %d picks", libraries, picked)
	}
}

func TestSingleNodeMustBeTheUsersOwn(t *testing.T) {
	s := openTestStore(t)
	lib, err := s.EnsureLibrary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var node int64
	err = s.Write(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `INSERT INTO nodes(owner_profile,source,type,upstream_name,fp_full,fp_core)
            VALUES(?,'subscription','ss','n','f','c') RETURNING id`, lib).Scan(&node)
	})
	if err != nil {
		t.Fatal(err)
	}
	solo := &node
	if err := s.PatchProfile(t.Context(), lib, ProfilePatch{SoloNode: &solo}); !errors.Is(err, ErrInvalidEdit) {
		t.Fatalf("a library node not from the user runs alone: %v", err)
	}
}

func TestShareLinksOfAddressesAndUDPReadBack(t *testing.T) {
	key := "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
	wg := Config{"name": "W", "type": "wireguard", "server": "w.invalid", "port": int64(51820), "private-key": key, "public-key": key, "ip": "10.0.0.2/32", "ipv6": "fd00::2/128", "udp": true}
	exported := ExportShareLink(wg)
	nodes, _, err := ParseShareLinks(exported.Link)
	if err != nil || nodes[0].Spec["ip"] != "10.0.0.2/32" && nodes[0].Spec["ip"] != "10.0.0.2" {
		t.Errorf("%s = %v, %v", exported.Link, nodes, err)
	}
	// A link turns UDP on, so one that is off is not carried.
	for udp, lost := range map[bool][]string{false: {"udp"}, true: {}} {
		socks := Config{"name": "S", "type": "socks5", "server": "s.invalid", "port": int64(1080), "udp": udp}
		if got := ExportShareLink(socks).LostFields; !slices.Equal(got, lost) {
			t.Errorf("udp %v: lost %v", udp, got)
		}
	}
}
