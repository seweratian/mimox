//go:build mimox_openwrt

package stockengine

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

func TestStackSupportFromBuildTags(t *testing.T) {
	const head = "Mihomo Meta v1.19.35 linux amd64 with go1.27.4 unknown time\n"
	for _, tc := range []struct {
		version, stack string
		ok             bool
	}{
		{head, "system", true},
		{head, "gvisor", false},
		{head, "mixed", false},
		{head + "Use tags: with_gvisor\n", "gvisor", true},
		{head + "Use tags: with_low_memory, with_gvisor\n", "mixed", true},
		{head + "Use tags: no_fake_tcp\n", "gvisor", false},
		{"some fork 1.0\n", "gvisor", true}, // decided by the readback
	} {
		if err := verifyStackSupport([]byte(tc.version), tc.stack); (err == nil) != tc.ok {
			t.Errorf("%q %s: %v", tc.version, tc.stack, err)
		}
	}
}

func TestTUNReadbackBeforeTakeover(t *testing.T) {
	body := ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer server.Close()
	d := session.Deployment{ControllerAddr: strings.TrimPrefix(server.URL, "http://")}
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{`{"tun":{"enable":true,"device":"mx-tun","stack":"gVisor"}}`, true},
		{`{"tun":{"enable":false,"device":"mx-tun","stack":"gVisor"}}`, false},
		{`{"tun":{"enable":true,"device":"Meta","stack":"gVisor"}}`, false},
		{`{"tun":{"enable":true,"device":"mx-tun","stack":"System"}}`, false}, // no silent fallback
		{`{}`, false},
	} {
		body = tc.body
		err := verifyGatewayInbound(t.Context(), d, &shared.Gateway{Tun: true, Stack: "gvisor"})
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.body, err)
		}
	}
	if err := verifyGatewayInbound(t.Context(), session.Deployment{}, &shared.Gateway{}); err != nil {
		t.Fatal("a gateway without TUN must not be asked:", err)
	}
}
