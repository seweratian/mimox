package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Request is the file-based call protocol used by the Android `:core` process
// for standalone offline delay probes (controlplane/adapter/androidhost/probe.go).
type Request struct {
	Method string `json:"method"` // "delay"

	// delay: proxies (mihomo specs) tested without a running core
	Proxies     []map[string]any `json:"proxies,omitempty"`
	URL         string           `json:"url,omitempty"`
	TimeoutMs   int              `json:"timeoutMs,omitempty"`
	Concurrency int              `json:"concurrency,omitempty"`
}

// Response: Error is empty on success.
type Response struct {
	Error string `json:"error,omitempty"`
	// delay: milliseconds by proxy name, -1 failed
	Delays map[string]int `json:"delays,omitempty"`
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
		return Response{Delays: Delays(req.Proxies, req.URL, time.Duration(req.TimeoutMs)*time.Millisecond, req.Concurrency)}
	default:
		return Response{Error: fmt.Sprintf("unknown method %q", req.Method)}
	}
}
