package remote

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCheckListenRefusesWildcardAndPublicUnlessAllowed(t *testing.T) {
	for _, addr := range []string{"192.168.1.1:8443", "10.0.0.1:1", "172.16.5.5:443", "127.0.0.1:0", "[::1]:8443",
		"[fd00::1]:8443", "[fe80::1]:8443", "169.254.1.1:8443", "[::ffff:192.168.1.1]:8443"} {
		if _, err := CheckListen(addr, false); err != nil {
			t.Errorf("%s refused: %v", addr, err)
		}
	}
	for _, addr := range []string{"0.0.0.0:8443", "[::]:8443", "8.8.8.8:8443", "[2001:db8::1]:8443", "172.32.0.1:8443", "100.64.0.1:8443"} {
		if _, err := CheckListen(addr, false); err == nil {
			t.Errorf("%s accepted without --remote-allow-public", addr)
		}
		if _, err := CheckListen(addr, true); err != nil {
			t.Errorf("%s refused with --remote-allow-public: %v", addr, err)
		}
	}
	for _, addr := range []string{"", "router.lan:8443", "192.168.1.1", "192.168.1.1:99999", "[fe80::1%eth0]:8443", "192.168.1.1:x"} {
		if _, err := CheckListen(addr, true); err == nil {
			t.Errorf("malformed %q accepted", addr)
		}
	}
}

func TestCertificateIsCreatedReusedAndReissuedForANewAddress(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "remote")
	lan := netip.MustParseAddr("192.168.1.1")
	now := time.Now()
	cert, fp, err := LoadOrCreateCert(dir, lan, now)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(cert.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	if len(fp) != 64 || fp != strings.ToLower(fp) || fp != Fingerprint(leaf.Raw) {
		t.Fatalf("fingerprint %q", fp)
	}
	if len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(lan.AsSlice()) {
		t.Fatalf("SAN %v", leaf.IPAddresses)
	}
	if years := leaf.NotAfter.Sub(now).Hours() / 24 / 365; years < 9.9 {
		t.Fatalf("valid for %.1f years", years)
	}
	if runtime.GOOS != "windows" {
		for _, name := range []string{"cert.pem", "key.pem"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode %v, %v", name, info.Mode(), err)
			}
		}
	}
	_, again, err := LoadOrCreateCert(dir, lan, now.Add(time.Hour))
	if err != nil || again != fp {
		t.Fatalf("reloaded fingerprint %q, %v; want stable %q", again, err, fp)
	}
	_, moved, err := LoadOrCreateCert(dir, netip.MustParseAddr("192.168.2.1"), now)
	if err != nil || moved == fp {
		t.Fatalf("a new listen address kept the certificate: %q, %v", moved, err)
	}
}

func TestPinnedClientRejectsAnyOtherCertificate(t *testing.T) {
	cert, fp, err := LoadOrCreateCert(t.TempDir(), netip.MustParseAddr("127.0.0.1"), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })}
	go func() { _ = srv.Serve(tls.NewListener(ln, TLSConfig(cert))) }()
	t.Cleanup(func() { _ = srv.Close() })
	get := func(pin string, maxVersion uint16) error {
		client := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
			InsecureSkipVerify: true, MaxVersion: maxVersion,
			VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
				if len(raw) == 0 || Fingerprint(raw[0]) != pin {
					return errors.New("certificate fingerprint mismatch")
				}
				return nil
			},
		}}}
		res, err := client.Get("https://" + ln.Addr().String() + "/")
		if err == nil {
			res.Body.Close()
		}
		return err
	}
	if err := get(fp, 0); err != nil {
		t.Fatalf("pinned client failed: %v", err)
	}
	if err := get(strings.Repeat("0", 64), 0); err == nil {
		t.Fatal("a wrong fingerprint connected")
	}
	if err := get(fp, tls.VersionTLS11); err == nil {
		t.Fatal("TLS 1.1 was accepted")
	}
}

func TestTokensKeepOnlySaltedHashesAndRevokeAtOnce(t *testing.T) {
	dir := t.TempDir()
	tokens, err := OpenTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	info, secret, err := tokens.Issue("Phone", Operator, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(secret) < 43 || info.Role != Operator || info.ID == "" {
		t.Fatalf("issued %+v %q", info, secret)
	}
	_, other, err := tokens.Issue("Laptop", Admin, now)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(secret)) || bytes.Contains(data, []byte(other)) {
		t.Fatal("a token was written in clear")
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(filepath.Join(dir, "tokens.json")); st.Mode().Perm() != 0o600 {
			t.Fatalf("tokens.json mode %v", st.Mode())
		}
	}
	reopened, err := OpenTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reopened.Authenticate(secret); !ok || got.ID != info.ID || got.Role != Operator {
		t.Fatalf("reopened authenticate = %+v %v", got, ok)
	}
	for _, bad := range []string{"", secret + "x", strings.ToUpper(secret)} {
		if _, ok := reopened.Authenticate(bad); ok {
			t.Fatalf("%q authenticated", bad)
		}
	}
	if found, err := reopened.Revoke(info.ID); !found || err != nil {
		t.Fatalf("revoke = %v %v", found, err)
	}
	if _, ok := reopened.Authenticate(secret); ok {
		t.Fatal("a revoked token still authenticates")
	}
	if _, ok := reopened.Authenticate(other); !ok {
		t.Fatal("revoking one token dropped another")
	}
	if found, _ := reopened.Revoke(info.ID); found {
		t.Fatal("revoked twice")
	}
	for _, name := range []string{"", "a\nb", strings.Repeat("x", 65)} {
		if _, _, err := reopened.Issue(name, Admin, now); !errors.Is(err, ErrInvalidName) {
			t.Errorf("name %q: %v", name, err)
		}
	}
	if _, _, err := reopened.Issue("x", Role("root"), now); !errors.Is(err, ErrInvalidRole) {
		t.Errorf("role root: %v", err)
	}
}

func TestRolesAreOrdered(t *testing.T) {
	if !Admin.Allows(Operator) || !Operator.Allows(Readonly) || Readonly.Allows(Operator) || Operator.Allows(Admin) ||
		Role("").Allows(Readonly) || Admin.Allows(Role("")) {
		t.Fatal("role order is wrong")
	}
}

func TestLimiterLocksOutAPeerAfterRepeatedFailures(t *testing.T) {
	l := NewLimiter()
	now := time.Now()
	for i := 0; i < maxFailures-1; i++ {
		l.Fail("10.0.0.2", now)
	}
	if l.Blocked("10.0.0.2", now) != 0 {
		t.Fatal("blocked too early")
	}
	l.Fail("10.0.0.2", now)
	if l.Blocked("10.0.0.2", now) == 0 || l.Blocked("10.0.0.3", now) != 0 {
		t.Fatal("lockout is not per peer")
	}
	if l.Blocked("10.0.0.2", now.Add(lockout+time.Second)) != 0 {
		t.Fatal("lockout does not end")
	}
	for i := 0; i < maxPeers+10; i++ {
		l.Fail(netip.AddrFrom4([4]byte{10, 1, byte(i >> 8), byte(i)}).String(), now)
	}
	if len(l.peers) > maxPeers {
		t.Fatalf("limiter holds %d peers", len(l.peers))
	}
}
