package api

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/archive"
	"github.com/seweratian/mimox/controlplane/session"
)

type transferStub func(*http.Request) *http.Response

func (f transferStub) RoundTrip(r *http.Request) (*http.Response, error) { return f(r), nil }
func upstream(status int, b string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(b)), ContentLength: -1}
}
func cloudInput() davInput {
	return davInput{URL: "https://cloud.example.org/dav", Username: "private-user-123", Password: "private-password-456", Passphrase: "backup-secret-789", Name: "my backup.mimoxbak"}
}

func TestWebDAVSafeCollection(t *testing.T) {
	for _, raw := range []string{"http://dav.example.org", "https://user:pass@dav.example.org", "https://localhost", "https://[::1]", "https://10.0.0.1", "https://dav.example.org/%2e%2e/", "https://dav.example.org/?q=x", "https://dav.example.org/#fragment", "https://dav.example.org:99999"} {
		if davBase(raw) != nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, name := range []string{"../a.mimoxbak", "b%2fa.mimoxbak", "a.zip", "a\\b.mimoxbak", "a?x.mimoxbak", ".mimoxbak"} {
		if backupName(name) {
			t.Errorf("accepted %s", name)
		}
	}
	for _, raw := range []string{"::ffff:127.0.0.1", "::", "fc00::1", "fe80::1", "2002:7f00:1::", "2001:db8::1", "64:ff9b::a00:1", "169.254.169.254", "100.64.1.2", "168.63.129.16", "198.18.0.1", "192.168.1.1", "240.1.1.1"} {
		if transferIP(netip.MustParseAddr(raw)) {
			t.Errorf("allowed %s", raw)
		}
	}
	public := netip.MustParseAddr("8.8.8.8")
	ips := []netip.Addr{public, netip.MustParseAddr("127.0.0.1")}
	var dialed string
	dial := checkedDial(func(context.Context, string, string) ([]netip.Addr, error) { return ips, nil }, func(_ context.Context, _, address string) (net.Conn, error) {
		dialed = address
		return nil, errTransfer
	})
	_, _ = dial(t.Context(), "tcp", "cloud.example.org:443")
	if dialed != "" {
		t.Fatal("dialed mixed DNS answer")
	}
	ips = ips[:1]
	_, _ = dial(t.Context(), "tcp", "cloud.example.org:443")
	if dialed != "8.8.8.8:443" {
		t.Fatal("hostname was not pinned")
	}
}

// Behind TUN the system answers with fake addresses. The engine knows where
// the name really leads, and that must still be a public address.
func TestTransferLooksPastFakeAddresses(t *testing.T) {
	srv, store := testAPI(t)
	setCoordinator(t, srv, store, &testDriver{}, session.State{})
	system := []netip.Addr{netip.MustParseAddr("198.18.0.7")}
	real, asked := "8.8.8.8", 0
	srv.runtime = diagnosticsStub{dns: func(_ context.Context, _, name, qtype string) (session.DNSResult, error) {
		asked++
		if name != "cloud.example.org" || qtype != "A" {
			return session.DNSResult{}, nil
		}
		return session.DNSResult{Answer: []session.DNSRecord{{Type: 5, Data: "edge.example.org."}, {Type: 1, Data: real}}}, nil
	}}
	lookup := srv.lookupTransfer(func(context.Context, string, string) ([]netip.Addr, error) { return system, nil })
	dialed := func() (address string) {
		_, _ = checkedDial(lookup, func(_ context.Context, _, to string) (net.Conn, error) {
			address = to
			return nil, errTransfer
		})(t.Context(), "tcp", "cloud.example.org:443")
		return address
	}
	if got := dialed(); got != "" || asked != 0 {
		t.Fatalf("without a session: dialed %q after %d engine queries", got, asked)
	}

	var profile Profile
	call(t, srv, http.MethodPost, "/v1/profiles/import", ImportRequest{Name: "Fixture", Content: []byte("proxies: []\nproxy-groups: [{name: Main, type: select, proxies: [DIRECT]}]\nrules: [\"MATCH,Main\"]\n")}, http.StatusCreated, &profile)
	request := session.Request{ClientID: "tun", RequestID: "start", Command: "start", Payload: session.Payload{ProfileID: profile.ID}}
	call(t, srv, http.MethodPost, "/v1/session/submit", request, http.StatusAccepted, nil)
	if ready := getTerminal(t, srv, request); ready.Active == nil {
		t.Fatalf("session did not start: %+v", ready)
	}
	if got := dialed(); got != "8.8.8.8:443" {
		t.Fatalf("behind a fake address dialed %q", got)
	}
	real = "192.168.1.1"
	if got := dialed(); got != "" {
		t.Fatalf("a private address behind a fake one was dialed: %q", got)
	}
	asked, system = 0, []netip.Addr{netip.MustParseAddr("1.1.1.1")}
	if got := dialed(); got != "1.1.1.1:443" || asked != 0 {
		t.Fatalf("a real answer went past the engine: dialed %q after %d queries", got, asked)
	}
}

func TestWebDAVListAndTest(t *testing.T) {
	srv, _ := testAPI(t)
	in := cloudInput()
	depth := "0"
	srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
		user, pass, ok := r.BasicAuth()
		if !ok || user != in.Username || pass != in.Password || r.Method != "PROPFIND" || r.Header.Get("Depth") != depth || r.URL.Path != "/dav/" {
			t.Fatal("unexpected DAV request")
		}
		var b strings.Builder
		b.WriteString(`<d:multistatus xmlns:d="DAV:">`)
		for _, href := range []string{"/dav/", "/dav/a%20b.mimoxbak", "/dav/a%20b.mimoxbak", "/dav/nested/b.mimoxbak", "/dav/other.zip", "https://other.example.org/dav/out.mimoxbak", "/elsewhere/a.mimoxbak"} {
			b.WriteString("<d:response><d:href>" + href + "</d:href><d:propstat><d:prop/><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>")
		}
		return upstream(207, b.String()+"</d:multistatus>")
	})
	call(t, srv, "POST", "/v1/webdav/test", in, 200, nil)
	depth = "1"
	var out struct{ Names []string }
	call(t, srv, "POST", "/v1/webdav/list", in, 200, &out)
	if !slices.Equal(out.Names, []string{"a b.mimoxbak"}) {
		t.Fatal(out.Names)
	}
}

func TestWebDAVTransferGuards(t *testing.T) {
	srv, _ := testAPI(t)
	in := cloudInput()
	in.Passphrase = " "
	for _, path := range []string{"upload", "restore"} {
		call(t, srv, "POST", "/v1/webdav/"+path, in, 400, nil)
	}
	in = cloudInput()
	for _, tc := range []struct {
		status, want int
		body         string
	}{
		{302, 502, in.Password}, {401, 502, in.Password}, {207, 502, "<bad/>"}, {207, 413, strings.Repeat("a", metadataLimit+1)},
	} {
		srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
			if r.URL.Host != "cloud.example.org" {
				t.Fatal("followed redirect")
			}
			resp := upstream(tc.status, tc.body)
			resp.Header.Set("Location", "https://elsewhere.example.org/")
			return resp
		})
		data := call(t, srv, "POST", "/v1/webdav/list", in, tc.want, nil)
		if bytes.Contains(data, []byte(in.Password)) {
			t.Fatal("leaked upstream content")
		}
	}
	srv.transferTransport = transferStub(func(*http.Request) *http.Response {
		resp := upstream(200, "")
		resp.ContentLength = MaxArchiveBytes + 1
		return resp
	})
	call(t, srv, "POST", "/v1/webdav/restore", in, 413, nil)
}

func TestWebDAVEncryptedRoundTrip(t *testing.T) {
	srv, store, plain, before := restoreFixture(t)
	in := cloudInput()
	remote := plain
	srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
		if r.URL.Path != "/dav/"+in.Name {
			t.Fatal("wrong path")
		}
		if r.Method == "PUT" {
			var err error
			remote, err = io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			return upstream(201, "")
		}
		return upstream(200, string(remote))
	})
	call(t, srv, "POST", "/v1/webdav/restore", in, 422, nil)
	call(t, srv, "POST", "/v1/webdav/upload", in, 200, nil)
	data, err := archive.Open(remote, in.Passphrase)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range z.File {
		rd, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(rd)
		rd.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{in.Password, in.Username, in.Passphrase, in.URL} {
			if bytes.Contains(content, []byte(secret)) {
				t.Fatal("credential in archive")
			}
		}
	}
	wrong := in
	wrong.Passphrase = "wrong"
	if status, code := send(srv, "POST", "/v1/webdav/restore", wrong); status != 422 || code != "BadPassphrase" {
		t.Fatal(status, code)
	}
	assertRestoreState(t, store, srv.settings, 23333, 2, before)
	call(t, srv, "POST", "/v1/webdav/restore", in, 200, nil)
	assertRestoreState(t, store, srv.settings, 23333, 2, before+1)
}

func TestWebDAVRestoreCrash(t *testing.T) {
	for _, point := range []string{"journaled", "committed"} {
		t.Run(point, func(t *testing.T) {
			srv, _, plain, before := restoreFixture(t)
			in := cloudInput()
			sealed, err := archive.Seal(plain, in.Passphrase)
			if err != nil {
				t.Fatal(err)
			}
			srv.transferTransport = transferStub(func(*http.Request) *http.Response { return upstream(200, string(sealed)) })
			store, settings := startAt(t, killedAt(t, srv, point, func() {
				call(t, srv, "POST", "/v1/webdav/restore", in, 200, nil)
			}))
			if point == "journaled" {
				assertRestoreState(t, store, settings, 23333, 2, before)
			} else {
				assertRestoreState(t, store, settings, 21212, 1, before+1)
			}
		})
	}
}

func TestDavCreatesOnlyMissingUploadCollection(t *testing.T) {
	srv, _ := testAPI(t)
	input := cloudInput()
	var steps []string
	srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
		steps = append(steps, r.Method+" "+r.URL.Path)
		if r.Method == "MKCOL" {
			if r.Body != nil {
				t.Fatal("MKCOL has a body")
			}
			return upstream(201, "")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || !strings.HasPrefix(string(body), "MIMOXBK1") {
			t.Fatal("missing encrypted body")
		}
		if len(steps) == 1 {
			return upstream(409, "")
		}
		return upstream(201, "")
	})
	call(t, srv, "POST", "/v1/webdav/upload", input, 200, nil)
	put := "PUT /dav/" + input.Name
	if !slices.Equal(steps, []string{put, "MKCOL /dav/", put}) {
		t.Fatal(steps)
	}
}
