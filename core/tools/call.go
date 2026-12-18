package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Request is the file-based call protocol used by the Android `:core` process
// for standalone offline delay and exit-location probes (controlplane/adapter/androidhost/probe.go).
type Request struct {
	Method string `json:"method"` // "delay" or "exit"

	// The proxy Target among Proxies (mihomo specs) is tested without a
	// running core, dialling through the fronts it names there.
	Proxies     []map[string]any `json:"proxies,omitempty"`
	Target      string           `json:"target,omitempty"`
	URL         string           `json:"url,omitempty"`
	TimeoutMs   int              `json:"timeoutMs,omitempty"`
}

// Response: Error is empty on success.
type Response struct {
	Error string `json:"error,omitempty"`
	// delay: milliseconds by proxy name, -1 failed
	Delays map[string]int `json:"delays,omitempty"`
	// exit: observed egress country (ISO-3166 alpha-2), IP and Cloudflare
	// colo (IATA code)
	Country string `json:"country,omitempty"`
	ExitIP  string `json:"exitIp,omitempty"`
	Colo    string `json:"colo,omitempty"`
	// where a database puts the exit IP
	City string  `json:"city,omitempty"`
	Lat  float64 `json:"lat,omitempty"`
	Lon  float64 `json:"lon,omitempty"`
}

// CallFiles reads a Request from inPath and writes the Response to outPath.
func CallFiles(inPath, outPath string) error {
	buf, err := os.ReadFile(inPath)
	if err != nil {
		return err
	}
	var req Request
	resp := Response{}
	if err := json.Unmarshal(buf, &req); err != nil {
		resp.Error = fmt.Sprintf("bad request: %v", err)
	} else {
		resp = Call(req)
	}
	out, err := json.Marshal(resp)
	if err != nil {
		return err
	}
	return os.WriteFile(outPath, out, 0o600)
}

// Call dispatches one request.
func Call(req Request) Response {
	switch req.Method {
	case "delay":
		if req.URL == "" {
			req.URL = "https://www.gstatic.com/generate_204"
		}
		if req.TimeoutMs <= 0 {
			req.TimeoutMs = 5000
		}
		return Response{Delays: map[string]int{req.Target: Delay(req.Proxies, req.Target, req.URL, time.Duration(req.TimeoutMs)*time.Millisecond)}}
	case "exit":
		if req.TimeoutMs <= 0 {
			req.TimeoutMs = 8000
		}
		r, err := ExitLocation(req.Proxies, req.Target, time.Duration(req.TimeoutMs)*time.Millisecond)
		if err != nil {
			return Response{Error: err.Error()}
		}
		return r
	default:
		return Response{Error: fmt.Sprintf("unknown method %q", req.Method)}
	}
}
