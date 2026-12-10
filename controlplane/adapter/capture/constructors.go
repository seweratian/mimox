package capture

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"

	"github.com/seweratian/mimox/controlplane/adapter/command"
)

// NewMac builds the macOS adapter over networksetup. The services come from
// an existing receipt, so a release restores exactly what was captured even
// if the network services changed meanwhile; otherwise from discovery.
func NewMac(dataDir string, runner command.Runner) (*Adapter, error) {
	if _, err := runner.LookPath(NetworkSetup); err != nil {
		return Unavailable(dataDir, "networksetup is not available; use the local proxy port directly")
	}
	services := receiptServices(dataDir)
	if len(services) == 0 {
		var err error
		ctx, cancel := context.WithTimeout(context.Background(), networksetupTimeout)
		defer cancel()
		if services, err = DiscoverNetworkServices(ctx, runner); err != nil {
			return Unavailable(dataDir, "no usable macOS network service: "+err.Error())
		}
	}
	return NewWithSchema(dataDir, NetworkSetupStore{Runner: runner, Services: services}, NetworkSetupSchema(services))
}

// NewDesktop builds the Linux desktop adapter, or an unavailable one with the
// reason on a headless host or an unsupported desktop.
func NewDesktop(dataDir string, env func(string) string, runner command.Runner) (*Adapter, error) {
	store, schema, why := DetectDesktop(context.Background(), env, runner)
	if store == nil {
		return Unavailable(dataDir, why)
	}
	return NewWithSchema(dataDir, store, schema)
}

// receiptServices returns the network services named by the receipt's
// original snapshot. An unreadable receipt yields none; loadReceipt reports
// it later against the discovered schema.
func receiptServices(dataDir string) []string {
	data, err := os.ReadFile(filepath.Join(dataDir, "session", "sysproxy-receipt.json"))
	if err != nil {
		return nil
	}
	var r struct {
		Original map[string]json.RawMessage `json:"original"`
	}
	if json.Unmarshal(data, &r) != nil {
		return nil
	}
	seen := map[string]bool{}
	var services []string
	for field := range r.Original {
		if service, _ := splitMacField(field); service != "" && !seen[service] {
			seen[service] = true
			services = append(services, service)
		}
	}
	sort.Strings(services)
	return services
}
