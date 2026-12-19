package tools

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/metacubex/mihomo/adapter"
)

// A proxy that cannot be built, and one that answers nothing, both -1.
func TestDelayFailures(t *testing.T) {
	proxies := []map[string]any{
		{"name": "bad", "type": "nope"},
		{"name": "dead", "type": "socks5", "server": "127.0.0.1", "port": 1},
		{"name": "fronted", "type": "direct", "dialer-proxy": "gone"},
		{"name": "loop", "type": "direct", "dialer-proxy": "loop"},
	}
	for _, name := range []string{"bad", "dead", "fronted", "loop", "missing", ""} {
		r := Call(Request{Method: "delay", URL: "http://127.0.0.1:1/", TimeoutMs: 1500, Target: name, Proxies: proxies})
		if r.Error != "" || r.Delays[name] != -1 {
			t.Fatalf("%q: %+v", name, r)
		}
	}
}

// connectProxy is an HTTP proxy that notes where it is asked to connect.
func connectProxy(t *testing.T, seen *[]string) (spec map[string]any, addr string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*seen = append(*seen, r.Host)
		up, err := net.Dial("tcp", r.Host)
		if err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
		down, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			up.Close()
			return
		}
		go func() { io.Copy(up, buf); up.Close() }()
		io.Copy(down, up)
		down.Close()
	}))
	t.Cleanup(srv.Close)
	addr = srv.Listener.Addr().String()
	return map[string]any{"type": "http", "server": "127.0.0.1", "port": float64(srv.Listener.Addr().(*net.TCPAddr).Port)}, addr
}

// The request goes to the front, from there to the node, and from there out.
func TestDelayThroughAFront(t *testing.T) {
	out := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	defer out.Close()
	var atFront, atNode []string
	front, _ := connectProxy(t, &atFront)
	node, nodeAddr := connectProxy(t, &atNode)
	front["name"], node["name"], node["dialer-proxy"] = "front", "node", "front"
	r := Call(Request{Method: "delay", URL: out.URL, TimeoutMs: 3000, Target: "node", Proxies: []map[string]any{node, front}})
	if r.Delays["node"] <= 0 {
		t.Fatalf("%+v", r)
	}
	if len(atFront) == 0 || atFront[0] != nodeAddr || len(atNode) == 0 || atNode[0] != out.Listener.Addr().String() {
		t.Fatalf("front %v, node %v", atFront, atNode)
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

func TestParseExit(t *testing.T) {
	h := http.Header{}
	for k, v := range map[string]string{"cf-meta-ip": "203.0.113.9", "country": "BR", "colo": "GRU", "city": "S\xe3o Paulo", "latitude": "-23.5", "longitude": "-46.6"} {
		h.Set(k, v)
	}
	want := Response{Country: "BR", ExitIP: "203.0.113.9", Colo: "GRU", City: "São Paulo", Lat: -23.5, Lon: -46.6}
	if r := parseExit(h, ""); !reflect.DeepEqual(r, want) {
		t.Fatalf("%+v", r)
	}
	h.Set("latitude", "NaN")
	if r := parseExit(h, ""); r.Lat != 0 || r.Lon != 0 {
		t.Fatalf("%+v", r)
	}
	if r := parseExit(http.Header{}, "fl=12f34\nip=203.0.113.9\ncolo=NRT\nloc=JP\n"); !reflect.DeepEqual(r, Response{Country: "JP", ExitIP: "203.0.113.9", Colo: "NRT"}) {
		t.Fatalf("%+v", r)
	}
}
