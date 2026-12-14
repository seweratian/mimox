package api

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateVersions(t *testing.T) {
	for _, tc := range []struct {
		tag, current string
		want         bool
	}{
		{"v3.10.0", "3.9.9+300", true}, {"v3.0.0", "v3.0.0-rc.2", true},
		{"v3.0.0", "3.0.0+301", false}, {"v2.9.9", "3.0.0", false},
		{"3.0.1-rc.1", "3.0.0", false}, {"../v4.0.0", "3.0.0", false},
	} {
		if newerStable(tc.tag, tc.current) != tc.want {
			t.Error(tc)
		}
	}
}

func TestUpdateCheckAndVerifiedDownload(t *testing.T) {
	srv, store := testAPI(t)
	const payload = "verified-installer"
	in := updateInput{Current: "3.0.0+300", Tag: "v3.1.0", Name: "MimoX-3.1.0-setup.exe", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))}
	metadata := fmt.Sprintf(`{"tag_name":"v3.1.0","body":"notes","assets":[
 {"name":%q,"state":"uploaded","digest":"sha256:%s","size":%d,"browser_download_url":"https://evil.example.org/"},
 {"name":"unsigned.apk","state":"uploaded","size":1},
 {"name":"../unsafe.zip","state":"uploaded","size":1,"digest":"sha256:%s"}]}`, in.Name, in.SHA256, len(payload), in.SHA256)
	body := payload
	location := "https://release-assets.githubusercontent.com/file?signed=yes"
	downloads := 0
	srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
		if r.Header.Get("Authorization") != "" {
			t.Fatal("forwarded control token")
		}
		switch r.URL.String() {
		case latestRelease:
			return upstream(200, metadata)
		case "https://github.com/seweratian/mimox/releases/download/v3.1.0/" + in.Name:
			downloads++
			resp := upstream(302, "")
			resp.Header.Set("Location", location)
			return resp
		case "https://release-assets.githubusercontent.com/file?signed=yes":
			return upstream(200, body)
		default:
			t.Fatalf("unexpected request %v", r.URL)
			return nil
		}
	})
	var info releaseInfo
	call(t, srv, "POST", "/v1/update/check", updateInput{Current: in.Current}, 200, &info)
	if !info.Available || info.Tag != in.Tag || len(info.Assets) != 1 || info.Assets[0].SHA256 != in.SHA256 {
		t.Fatalf("%+v", info)
	}
	const path = "/v1/update/download"
	changed := in
	changed.SHA256 = strings.Repeat("0", 64)
	call(t, srv, "POST", path, changed, 409, nil)
	if downloads != 0 {
		t.Fatal("downloaded untrusted selection")
	}
	if got := call(t, srv, "POST", path, in, 200, nil); string(got) != payload {
		t.Fatalf("payload %q", got)
	}
	for _, body = range []string{"X" + payload[1:], payload[:len(payload)-1], payload + "!"} {
		got := call(t, srv, "POST", path, in, 502, nil)
		if bytes.Contains(got, []byte(body)) || !bytes.Contains(got, []byte("VerificationFailed")) {
			t.Fatalf("unverified response %s", got)
		}
	}
	for _, location = range []string{"http://release-assets.githubusercontent.com/file", "https://evil.example.org/file", "https://user@release-assets.githubusercontent.com/file"} {
		call(t, srv, "POST", path, in, 502, nil)
	}
	if paths, err := filepath.Glob(filepath.Join(store.DataDir(), ".update-*")); err != nil || len(paths) > 0 {
		t.Fatalf("staged artifacts %v %v", paths, err)
	}
}

func TestUpdateMetadataGuards(t *testing.T) {
	srv, _ := testAPI(t)
	in := updateInput{Current: "3.0.0"}
	const path = "/v1/update/check"
	for _, tc := range []struct {
		status, want int
		body         string
	}{
		{404, 200, ""}, {403, 502, ""}, {200, 502, `{"tag_name":"v4.0.0","draft":true}`},
		{200, 502, `{"tag_name":"v4.0.0","prerelease":true}`}, {200, 413, strings.Repeat("x", metadataLimit+1)},
	} {
		srv.transferTransport = transferStub(func(*http.Request) *http.Response { return upstream(tc.status, tc.body) })
		call(t, srv, "POST", path, in, tc.want, nil)
	}
	srv.transferBusy.Store(true)
	call(t, srv, "POST", path, in, 409, nil)
	call(t, srv, "POST", "/v1/webdav/test", cloudInput(), 409, nil)
}

func TestBetaUpdateChannel(t *testing.T) {
	srv, _ := testAPI(t)
	list := `[{"tag_name":"v3.0.0-beta.10","prerelease":true},{"tag_name":"v3.0.0-beta.9","prerelease":true},{"tag_name":"v3.1.0-beta.1","prerelease":true},{"tag_name":"v3.0.0-beta.11","prerelease":true,"draft":true}]`
	srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
		if r.URL.String() != releasesURL {
			t.Fatal(r.URL)
		}
		return upstream(200, list)
	})
	check := func(want string) {
		var info releaseInfo
		call(t, srv, "POST", "/v1/update/check", updateInput{Current: "3.0.0-beta.4"}, 200, &info)
		if !info.Available || info.Tag != want {
			t.Fatalf("unexpected update: %+v", info)
		}
	}
	check("v3.0.0-beta.10")
	list = strings.TrimSuffix(list, "]") + `,{"tag_name":"v3.0.0"}]`
	check("v3.0.0")
	if newerRelease("v3.0.1-beta.1", "3.0.0") {
		t.Fatal("stable switched to beta")
	}
}

func TestUpdatePlatformAssetFiltering(t *testing.T) {
	srv, _ := testAPI(t)
	digest := strings.Repeat("a", 64)
	list := fmt.Sprintf(`[
  {"tag_name":"v3.0.0-beta.13","prerelease":true,"assets":[
    {"name":"MimoX-3.0.0-beta.13-windows-x64-setup.exe","state":"uploaded","size":100,"digest":"sha256:%s"}
  ]},
  {"tag_name":"v3.0.0-beta.12","prerelease":true,"assets":[
    {"name":"MimoX-3.0.0-beta.12-android-arm64-v8a.apk","state":"uploaded","size":100,"digest":"sha256:%s"},
    {"name":"MimoX-3.0.0-beta.12-windows-x64-setup.exe","state":"uploaded","size":100,"digest":"sha256:%s"}
  ]}
]`, digest, digest, digest)
	srv.transferTransport = transferStub(func(r *http.Request) *http.Response {
		if r.URL.String() != releasesURL {
			t.Fatalf("unexpected url %s", r.URL)
		}
		return upstream(200, list)
	})

	// Android on beta.10 skips Windows-only beta.13 and selects beta.12.
	var info releaseInfo
	call(t, srv, "POST", "/v1/update/check", updateInput{Current: "3.0.0-beta.10", Platform: "android"}, 200, &info)
	if !info.Available || info.Tag != "v3.0.0-beta.12" {
		t.Fatalf("android beta.10 expected beta.12, got %+v", info)
	}

	// Android already on beta.12 is NOT trapped by Windows-only beta.13, and still gets a non-empty tag.
	info = releaseInfo{}
	call(t, srv, "POST", "/v1/update/check", updateInput{Current: "3.0.0-beta.12", Platform: "android"}, 200, &info)
	if info.Available || info.Tag == "" {
		t.Fatalf("android beta.12 expected up-to-date with tag, got %+v", info)
	}

	// Windows on beta.12 still sees Windows-only beta.13.
	info = releaseInfo{}
	call(t, srv, "POST", "/v1/update/check", updateInput{Current: "3.0.0-beta.12", Platform: "windows"}, 200, &info)
	if !info.Available || info.Tag != "v3.0.0-beta.13" {
		t.Fatalf("windows beta.12 expected beta.13, got %+v", info)
	}

	// Unknown platform is rejected cleanly.
	call(t, srv, "POST", "/v1/update/check", updateInput{Current: "3.0.0-beta.12", Platform: "plan9"}, 400, nil)
}
