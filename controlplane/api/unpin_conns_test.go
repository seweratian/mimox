package api

import (
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

func TestMergePrivilegedConnectionsEnrichesAndAppendsDirect(t *testing.T) {
	coreConns := []session.ConnectionInfo{
		{
			ID:              "c1",
			Network:         "tcp",
			Host:            "example.com",
			DestinationPort: "443",
			ProcessPath:     `C:\Program Files\MimoX\mimox-svc.exe`,
			Chains:          []string{"HK-01", "Proxy"},
		},
		{
			ID:              "c2",
			Network:         "tcp",
			Host:            "keep.me",
			DestinationPort: "80",
			ProcessPath:     `C:\Apps\curl.exe`,
			Chains:          []string{"DIRECT"},
		},
	}
	svcConns := []session.ConnectionInfo{
		{
			ID:              "svc-1",
			Network:         "tcp",
			Host:            "example.com",
			DestinationPort: "443",
			ProcessPath:     `C:\Program Files\Google\Chrome\Application\chrome.exe`,
			Chains:          []string{"core"},
			Rule:            "PROCESS",
			RulePayload:     "chrome.exe",
			ProcessProxy:    true,
		},
		{
			ID:              "svc-2",
			Network:         "udp",
			DestinationIP:   "8.8.8.8",
			DestinationPort: "53",
			ProcessPath:     `C:\Games\game.exe`,
			Chains:          []string{"DIRECT"},
		},
	}
	merged := mergePrivilegedConnections(coreConns, svcConns)
	if len(merged) != 3 {
		t.Fatalf("len(merged) = %d, want 3: %+v", len(merged), merged)
	}
	if merged[0].ProcessPath != `C:\Program Files\Google\Chrome\Application\chrome.exe` {
		t.Fatalf("core conn was not enriched: %+v", merged[0])
	}
	if merged[0].Rule != "PROCESS" || merged[0].RulePayload != "chrome.exe" { // the engine names no rule for a forced group
		t.Fatalf("forced flow has no rule: %+v", merged[0])
	}
	if !merged[0].ProcessProxy || merged[1].ProcessProxy || merged[2].ProcessProxy {
		t.Fatalf("flows of the process proxy: %+v", merged)
	}
	if merged[1].ProcessPath != `C:\Apps\curl.exe` {
		t.Fatalf("existing process path should stay intact: %+v", merged[1])
	}
	if merged[2].ProcessPath != `C:\Games\game.exe` || merged[2].Chains[0] != "DIRECT" {
		t.Fatalf("direct helper flow should be appended: %+v", merged[2])
	}
}
