// Package wire holds the local API's request and error types. It depends
// only on session's protocol types, so thin clients such as mimoxctl can use
// it without linking the server, its database or its script engine.
package wire

import "github.com/seweratian/mimox/controlplane/session"

const (
	// MaxSourceBytes limits an imported subscription payload.
	MaxSourceBytes = 32 << 20
	// MaxArchiveBytes limits an uploaded ZIP or sealed archive.
	MaxArchiveBytes = (256 + 8) << 20
)

// ID is a signed 64-bit identifier encoded as a decimal JSON string.
type ID = session.Counter

// Error is the stable non-success envelope returned by the local API.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// Reason names the cause where clients word it (session.ReasonOf).
	Reason string `json:"reason,omitempty"`
}

// Error implements error.
func (e Error) Error() string {
	if e.Reason != "" {
		return e.Code + " (" + e.Reason + "): " + e.Message
	}
	return e.Code + ": " + e.Message
}

// ImportRequest supplies exactly one URL or a local file's contents.
// UserAgent, for a URL only, is sent on the first download and kept for
// later updates; empty means the default.
type ImportRequest struct {
	Name      string `json:"name,omitempty"`
	URL       string `json:"url,omitempty"`
	Content   []byte `json:"content,omitempty"`
	UserAgent string `json:"userAgent,omitempty"`
}

// ProfileRequest references an existing source.
type ProfileRequest struct {
	ProfileID ID `json:"profileId"`
}

// RelayMigrationRequest previews or saves the relay migration of a
// profile's source; Name names the new profile a save creates.
type RelayMigrationRequest struct {
	ProfileID ID     `json:"profileId"`
	Name      string `json:"name,omitempty"`
}

// DelayRequest tests one proxy or the selected path of a policy group.
type DelayRequest struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	TimeoutMS int    `json:"timeoutMs,omitempty"`
}

// ModeRequest selects the tunnel mode: rule, global or direct.
type ModeRequest struct {
	Mode string `json:"mode"`
}

// ModeResponse reports the saved mode and whether the running session took it.
type ModeResponse struct {
	Mode         string `json:"mode"`
	AppliedLive  bool   `json:"appliedLive"`
	DeploymentID string `json:"deploymentId,omitempty"`
}

// BackupExportRequest optionally seals the exported ZIP.
type BackupExportRequest struct {
	Passphrase string `json:"passphrase,omitempty"`
}

// BackupImportRequest supplies a ZIP or sealed backup and its optional passphrase.
type BackupImportRequest struct {
	Data       []byte `json:"data"`
	Passphrase string `json:"passphrase,omitempty"`
}

// ResultRequest retrieves a durable receipt for a client request.
type ResultRequest struct {
	ClientID     string `json:"clientId"`
	RequestID    string `json:"requestId"`
	CatalogEpoch ID     `json:"catalogEpoch"`
}

// ShutdownResponse acknowledges POST /v1/daemon/shutdown; the daemon then
// releases its session and resources and exits.
type ShutdownResponse struct {
	Accepted bool `json:"accepted"`
}

// RemoteTokenRequest asks the local POST /v1/remote/tokens for a role token.
type RemoteTokenRequest struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

// RemoteToken is an issued token's metadata, without the token.
type RemoteToken struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Role      string `json:"role"`
	CreatedAt string `json:"createdAt"`
}

// RemoteTokenResponse is the only answer that carries a token in clear, with
// what a client needs to pin the listener.
type RemoteTokenResponse struct {
	RemoteToken
	Token      string `json:"token"`
	CertSHA256 string `json:"certSha256"`
	Listen     string `json:"listen"`
	DeviceName string `json:"deviceName"`
}

// CatalogEpochHeader states the catalog a client's IDs come from. A restore
// starts a new epoch and can give an ID to something else, so the daemon
// refuses a request that states another epoch (StaleEpoch) before it changes
// anything. Clients that do not send it are served as before.
const CatalogEpochHeader = "X-Mimox-Catalog-Epoch"
