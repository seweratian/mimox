package session

import (
	"errors"
	"slices"
	"strings"
	"time"
)

// ErrDeploymentChanged indicates a runtime query crossed a deployment change.
var ErrDeploymentChanged = errors.New("the live deployment changed")

// ErrProxyNotFound indicates that the named proxy is absent from this deployment.
var ErrProxyNotFound = errors.New("proxy is not present in the live deployment")

// ErrConnectionNotFound indicates that the connection ID is no longer active.
var ErrConnectionNotFound = errors.New("connection is not present in the live deployment")

// ErrDNSDisabled is a DNS query on an engine whose profile has no DNS section.
var ErrDNSDisabled = errors.New("the DNS section is disabled")

// RuleInfo is one rule the engine runs, in its matching order.
type RuleInfo struct {
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Payload  string `json:"payload"`
	Proxy    string `json:"proxy"`
	Size     int    `json:"size"` // GEOIP/GEOSITE entries, else -1
	Disabled bool   `json:"disabled,omitempty"`
	HitCount uint64 `json:"hitCount,omitempty"`
}

// RuleProvider is one rule set (规则集) the engine matches with.
type RuleProvider struct {
	Name        string `json:"name"`
	VehicleType string `json:"vehicleType"` // "http", "file" or "inline"
	RuleCount   int    `json:"ruleCount"`
	// UpdatedAt is when its rules were last loaded; zero when they never were.
	UpdatedAt time.Time `json:"updatedAt,omitzero"`
}

// ErrProviderNotFound is a provider the live deployment does not have.
var ErrProviderNotFound = errors.New("provider is not present in the live deployment")

// ErrUpdateInFlight is a manual provider update that has not answered yet.
var ErrUpdateInFlight = errors.New("the provider update is still running")

// DNSRecord is one resource record of a DNS answer.
type DNSRecord struct {
	Name string `json:"name"`
	Type uint16 `json:"type"`
	TTL  uint32 `json:"ttl"`
	Data string `json:"data"`
}

// DNSResult is the engine's answer to one DNS query, through its own
// resolver, cache and nameserver policy.
type DNSResult struct {
	Rcode      int         `json:"rcode"`
	Answer     []DNSRecord `json:"answer,omitempty"`
	Authority  []DNSRecord `json:"authority,omitempty"`
	Additional []DNSRecord `json:"additional,omitempty"`
}

// ProxyGroup is the live selection and member list returned by an engine.
type ProxyGroup struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Current string   `json:"current"`
	Options []string `json:"options"`
	Fixed   string   `json:"fixed,omitempty"`
}

// OrderProxyGroups orders live proxy groups by the deployment's declared YAML
// GroupOrder first, followed by any extra runtime-only groups (such as
// Mihomo's synthetic GLOBAL) in deterministic alphabetical order.
func OrderProxyGroups(groups []ProxyGroup, order []string) []ProxyGroup {
	if len(groups) <= 1 {
		return groups
	}
	rank := make(map[string]int, len(order))
	for i, name := range order {
		if _, exists := rank[name]; !exists {
			rank[name] = i
		}
	}
	out := slices.Clone(groups)
	slices.SortFunc(out, func(a, b ProxyGroup) int {
		ra, oka := rank[a.Name]
		rb, okb := rank[b.Name]
		switch {
		case oka && okb:
			if ra < rb {
				return -1
			}
			if ra > rb {
				return 1
			}
			return 0
		case oka:
			return -1
		case okb:
			return 1
		default:
			return strings.Compare(a.Name, b.Name)
		}
	})
	return out
}

// ConnectionInfo describes one active proxied connection reported by an engine.
type ConnectionInfo struct {
	ID              string   `json:"id"`
	Network         string   `json:"network"`
	Type            string   `json:"type"`
	Host            string   `json:"host"`
	DestinationIP   string   `json:"destinationIP"`
	DestinationPort string   `json:"destinationPort"`
	SourceIP        string   `json:"sourceIP"`
	SourcePort      string   `json:"sourcePort"`
	ProcessPath     string   `json:"processPath"`
	LAN             bool     `json:"lan,omitempty"` // from another device, through LAN sharing
	Chains          []string `json:"chains"`
	Rule            string   `json:"rule"`
	RulePayload     string   `json:"rulePayload"`
	Upload          Counter  `json:"upload"`
	Download        Counter  `json:"download"`
	Start           string   `json:"start"`
	// ProcessProxy: one of the user's program rules decided this flow.
	ProcessProxy bool `json:"processProxy,omitempty"`
}

// ConnectionsSnapshot is a point-in-time list of active connections and byte totals.
type ConnectionsSnapshot struct {
	DeploymentID  string           `json:"deploymentId"`
	UploadTotal   Counter          `json:"uploadTotal"`
	DownloadTotal Counter          `json:"downloadTotal"`
	Connections   []ConnectionInfo `json:"connections"`
}

// TrafficSnapshot is a single throughput sample in bytes per second.
type TrafficSnapshot struct {
	DeploymentID string  `json:"deploymentId"`
	Up           Counter `json:"up"`
	Down         Counter `json:"down"`
}

// MemorySnapshot is what the mihomo process holds in memory, in bytes.
type MemorySnapshot struct {
	DeploymentID string  `json:"deploymentId"`
	InUse        Counter `json:"inUse"`
}

// ActiveDeployment returns the last confirmed active view without disk or
// adapter I/O. It is safe to sample inside a catalog transaction.
func (c *Coordinator) ActiveDeployment() *DeploymentView {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.state.Active == nil || c.journalFault != nil || c.state.Status != Active && !(c.state.Status == Degraded && c.state.Resources.Core.Observed == ResourceOn) {
		return nil
	}
	return view(c.state.Active)
}

// HasActiveDeployment reports whether a runtime query still belongs to the
// generation that admitted it, even if a failed switch restored the same ID.
func (c *Coordinator) HasActiveDeployment(id string, generation Counter) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return (c.state.Status == Active || c.state.Status == Degraded && c.state.Resources.Core.Observed == ResourceOn) && c.journalFault == nil && c.state.Generation == generation &&
		c.state.Active != nil && c.state.Active.ID == id
}

// ExitLocation is where the traffic of a node leaves, as Cloudflare sees it.
// The city and coordinates are those its database gives the exit IP; both
// coordinates are zero when unknown.
type ExitLocation struct {
	Country, IP, Colo, City string
	Lat, Lon                float64
}
