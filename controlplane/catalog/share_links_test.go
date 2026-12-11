package catalog

import (
	"strings"
	"testing"
)

func TestParseShareLinksReadsOwnNodeSchemesAndReportsBadLines(t *testing.T) {
	text := strings.Join([]string{
		"socks5://dXNlcjpwYXNz@s.invalid:1080#Socks",
		"https://u:p@h.invalid:443#Web",
		"anytls://secret@a.invalid:443?sni=x.invalid&insecure=1#Any",
		"wg://key@w.invalid:51820?publickey=pub&address=10.0.0.2/32,fd00::2/128&reserved=1,2,3#WG",
		"wg://key@w.invalid:51820#NoPeer",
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
		if n.Name != w.name || n.Type != w.kind || subscriptionText(n.Spec[w.key]) != w.value {
			t.Errorf("node %d: %s %s %v", i, n.Name, n.Type, n.Spec)
		}
	}
	if _, _, err := ParseShareLinks("proxies: []"); err == nil {
		t.Fatal("a YAML document is not a share link")
	}
}

func TestImportOwnNodesDoesNotDuplicateAndPicksOnRequest(t *testing.T) {
	s := openTestStore(t)
	nodes, _, err := ParseShareLinks("ss://aes-128-gcm:synthetic@s.invalid:8388#SS")
	if err != nil {
		t.Fatal(err)
	}
	lib, first, err := s.ImportOwnNodes(t.Context(), nodes, false)
	if err != nil {
		t.Fatal(err)
	}
	again, second, err := s.ImportOwnNodes(t.Context(), nodes, true)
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
