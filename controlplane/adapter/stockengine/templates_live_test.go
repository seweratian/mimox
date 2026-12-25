package stockengine

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/catalog"
)

// The offline rule templates on real mihomo with the bundled geodata: which
// requests leave through the node, which go direct, and which are refused.
// Every name resolves to loopback, where the direct target listens.
func TestStockEngineRuleTemplates(t *testing.T) {
	const proxied, direct, refused = "proxied", "direct", "refused"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, direct)
	}))
	t.Cleanup(target.Close)
	// The node is an HTTP proxy that answers every tunnel itself.
	exit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\n\r\n")
		if _, err := http.ReadRequest(rw.Reader); err == nil {
			_, _ = io.WriteString(conn, "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n"+proxied)
		}
	}))
	t.Cleanup(exit.Close)
	_, targetPort, err := net.SplitHostPort(target.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(exit.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	proxyPort, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	dns := "dns: {enable: true, nameserver: [" + serveDNS(t, [4]byte{127, 0, 0, 1}) + "]}"

	// The names: an ad, Google, a blocked site, Telegram's own address, a
	// mainland site, an overseas site that is not blocked, and an unknown one.
	hosts := []string{"ad.doubleclick.net", "www.google.com", "twitter.com", "149.154.167.50", "www.baidu.com", "www.debian.org", "mimox-unlisted-name.com"}
	for source, want := range map[string][]string{
		"template:bypass_cn":         {proxied, proxied, proxied, proxied, direct, proxied, proxied},
		"template:bypass_cn_adblock": {refused, proxied, proxied, proxied, direct, proxied, proxied},
		"template:gfw":               {proxied, proxied, proxied, proxied, direct, direct, direct},
		"template:global":            {proxied, proxied, proxied, proxied, proxied, proxied, proxied},
	} {
		t.Run(source, func(t *testing.T) {
			root := t.TempDir()
			store, err := catalog.OpenStore(t.Context(), filepath.Join(root, "catalog.db"), root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			node := catalog.SubscriptionNode{Name: "exit", Type: "http", Spec: catalog.Config{"name": "exit", "type": "http", "server": host, "port": proxyPort}}
			library, _, err := store.AddOwnNode(t.Context(), node, nil, "mihomo", true)
			if err != nil {
				t.Fatal(err)
			}
			rules := &source
			if err := store.PatchProfile(t.Context(), library, catalog.ProfilePatch{RuleSource: &rules}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.SaveOverride(t.Context(), catalog.OverrideSettings{ProfileID: &library, Name: "dns", Kind: "yaml_merge", Content: dns, Enabled: true}); err != nil {
				t.Fatal(err)
			}
			adapter, err := New(t.TempDir(), resolveStockMihomo(t), "", Options{SeedGeo: seedBundledGeo})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = adapter.Stop(context.Background()) })
			cand, _ := liveCompile(t, store, library)
			dep, _ := deployLive(t, adapter, cand)
			client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true,
				Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: net.JoinHostPort(shared.Loopback, strconv.Itoa(dep.MixedPort))})}}
			for i, name := range hosts {
				got := refused
				res, err := client.Get("http://" + net.JoinHostPort(name, targetPort))
				if err == nil {
					body, _ := io.ReadAll(res.Body)
					res.Body.Close()
					if res.StatusCode == http.StatusOK {
						got = string(body)
					}
				}
				if got != want[i] {
					t.Errorf("%s: %s, want %s", name, got, want[i])
				}
			}
		})
	}
}

func seedBundledGeo(dir string) error {
	for _, name := range []string{"GeoSite.dat", "geoip.metadb"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "cmd", "mimoxd", "geo", name))
		if err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
