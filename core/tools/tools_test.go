package tools

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/metacubex/mihomo/adapter"
)

// A proxy that cannot be built, and one that answers nothing, both -1.
func TestDelaysFailures(t *testing.T) {
	r := Call(Request{Method: "delay", URL: "http://127.0.0.1:1/", TimeoutMs: 1500, Proxies: []map[string]any{
		{"name": "bad", "type": "nope"},
		{"name": "dead", "type": "socks5", "server": "127.0.0.1", "port": 1},
	}})
	if r.Error != "" || r.Delays["bad"] != -1 || r.Delays["dead"] != -1 || len(r.Delays) != 2 {
		t.Fatalf("%+v", r)
	}
}

// A working proxy (a direct one, to a local server) gets its delay.
func TestDelaysOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer srv.Close()
	r := Call(Request{Method: "delay", URL: srv.URL, TimeoutMs: 3000, Proxies: []map[string]any{{"name": "d", "type": "direct"}}})
	if r.Error != "" || r.Delays["d"] <= 0 {
		t.Fatalf("%+v", r)
	}
}

// JSON numbers reach the delay tool as float64; a whole hop-interval must
// still build (mihomo would read float64 30 as "3E+01").
func TestDelaysJSONNumbers(t *testing.T) {
	var m map[string]any
	if err := json.Unmarshal([]byte(`{"name":"h","type":"hysteria2","server":"example.com","port":443,"password":"p","ports":"20000-30000","hop-interval":30}`), &m); err != nil {
		t.Fatal(err)
	}
	if _, err := adapter.ParseProxy(m); err == nil {
		t.Fatal("expected the raw float64 map to fail; mihomo behaviour changed?")
	}
	if _, err := adapter.ParseProxy(wholeNumbersToInt(m).(map[string]any)); err != nil {
		t.Fatalf("normalized map: %v", err)
	}
	if v := wholeNumbersToInt(1.5); v != 1.5 {
		t.Fatalf("fraction changed: %v", v)
	}
	// Values > 2^31-1 (e.g. AmneziaWG uint32 H1..H4) must stay int64 so 32-bit
	// Android (armeabi-v7a) does not overflow int.
	if v, ok := wholeNumbersToInt(float64(3000000000)).(int64); !ok || v != 3000000000 {
		t.Fatalf("expected int64(3000000000), got %T(%v)", v, v)
	}
}

func TestParseCloudflareTrace(t *testing.T) {
	c, ip, colo := ParseCloudflareTrace("fl=12f34\nh=www.cloudflare.com\nip=203.0.113.9\ncolo=nrt\nloc=jp\n")
	if c != "JP" || ip != "203.0.113.9" || colo != "NRT" {
		t.Fatalf("got country=%q ip=%q colo=%q", c, ip, colo)
	}
	c, ip, colo = ParseCloudflareTrace("ip=not-an-ip\nloc=XX\ncolo=N1T\n")
	if c != "" || ip != "" || colo != "" {
		t.Fatalf("expected invalid values ignored, got country=%q ip=%q colo=%q", c, ip, colo)
	}
}
