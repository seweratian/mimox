// Package winsvc drives the privileged mimox-svc helper (protocol v6) over its
// restricted named pipe (Windows) or socket (Linux, macOS) without importing core/ or using cgo.
package winsvc

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/session"
)

const (
	// ProtocolVersion is the mimox-svc JSON line protocol version this adapter requires.
	ProtocolVersion = "6"
	maxReplyBytes   = 1 << 20
	maxRules        = 512
)

// DefaultPipeName is where mimox-svc listens: a named pipe, or a socket,
// that only the installing user may open. Empty where it does not exist.
var DefaultPipeName = map[string]string{
	"windows": `\\.\pipe\mimox-svc`,
	"linux":   "/run/mimox-svc.sock",
	"darwin":  "/var/run/mimox-svc.sock",
}[runtime.GOOS]

// Structured transport / capability errors.
var (
	ErrServiceNotInstalled = errors.New("mimox-svc is not installed or not running")
	ErrAccessDenied        = errors.New("access denied to mimox-svc")
	ErrUnsupportedPlatform = errors.New("mimox-svc is unavailable on this platform")
)

// Request is one JSON line sent to mimox-svc (protocol v6).
type Request struct {
	Cmd   string      `json:"cmd"`
	Tun   *TunRequest `json:"tun,omitempty"`
	Rules []Rule      `json:"rules,omitempty"`
	// ExpectedRunID makes the command conditional, checked atomically by
	// the service: "" requires it to be idle, any other value that it runs
	// that run. A mismatch answers CodeOwnershipConflict and changes nothing.
	ExpectedRunID *string `json:"expected_run_id,omitempty"`
	// RunID is the ID MimoX chose for the run start or proxify creates.
	RunID string `json:"run_id,omitempty"`
}

// CodeOwnershipConflict is the service's answer to a command whose
// ExpectedRunID no longer names what it runs.
const CodeOwnershipConflict = "OwnershipConflict"

// TunRequest carries whitelisted TUN or process-proxy parameters for mimox-svc.
type TunRequest struct {
	CorePort int    `json:"core_port"`
	User     string `json:"user"`
	Pass     string `json:"pass"`
	Rules    []Rule `json:"rules"`
	Stack    string `json:"stack,omitempty"`
	MTU      int    `json:"mtu,omitempty"`
	IPv6     bool   `json:"ipv6,omitempty"`
	Only     bool   `json:"only,omitempty"`
	SkipLAN  bool   `json:"skip_lan,omitempty"`
}

// Rule is one per-program routing rule sent to mimox-svc.
type Rule struct {
	Kind     string `json:"kind"`
	Pattern  string `json:"pattern"`
	Action   string `json:"action"`
	Port     int    `json:"port,omitempty"` // of the action group
	Children bool   `json:"children,omitempty"`
}

// SvcConn is one active flow reported by mimox-svc's "conns" command.
type SvcConn struct {
	Process string    `json:"process"`
	Path    string    `json:"path,omitempty"`
	Host    string    `json:"host"`
	Network string    `json:"network"`
	Rule    string    `json:"rule"`
	Payload string    `json:"payload,omitempty"`
	Target  string    `json:"target"`
	Up      int64     `json:"up"`
	Down    int64     `json:"down"`
	Start   time.Time `json:"start"`
}

// Response is one JSON line returned by mimox-svc (protocol v6).
type Response struct {
	OK      bool             `json:"ok"`
	Error   string           `json:"error,omitempty"`
	Code    string           `json:"code,omitempty"`
	Running bool             `json:"running"`
	Rules   int              `json:"rules"`
	Stopped string           `json:"stopped,omitempty"`
	Version string           `json:"version,omitempty"`
	Build   string           `json:"build,omitempty"`
	Proxify bool             `json:"proxify,omitempty"`
	Stats   map[string]int64 `json:"stats,omitempty"`
	Only    bool             `json:"only,omitempty"`
	Conns   []SvcConn        `json:"conns,omitempty"`
	Ndis    bool             `json:"ndis,omitempty"`
	// Groups: rules may name a policy group's listener. A v6 service of
	// 3.0.x cannot, and refuses such a rule.
	Groups bool `json:"groups,omitempty"`
	// SkipLAN: the service knows TunRequest.SkipLAN; an older v6 one
	// ignores it.
	SkipLAN bool `json:"skip_lan,omitempty"`
	// RunID and CorePort name the current run.
	RunID    string `json:"run_id,omitempty"`
	CorePort int    `json:"core_port,omitempty"`
}

// Transport opens one request/response connection to the privileged service.
type Transport interface {
	Dial(ctx context.Context) (io.ReadWriteCloser, error)
}

// Client executes one protocol v6 command against mimox-svc.
type Client interface {
	Call(ctx context.Context, req Request) (Response, error)
}

// LineClient speaks the mimox-svc JSON line protocol over a Transport.
type LineClient struct {
	Transport Transport
}

// Call sends one JSON line request and reads one JSON line response.
func (c LineClient) Call(ctx context.Context, req Request) (Response, error) {
	if c.Transport == nil {
		return Response{}, ErrUnsupportedPlatform
	}
	conn, err := c.Transport.Dial(ctx)
	if err != nil {
		return Response{}, err
	}
	var closeOnce sync.Once
	closeConn := func() { closeOnce.Do(func() { _ = conn.Close() }) }
	defer closeConn()
	if deadline, ok := ctx.Deadline(); ok {
		if d, ok := conn.(interface{ SetDeadline(time.Time) error }); ok {
			_ = d.SetDeadline(deadline)
		}
	}

	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			closeConn()
		case <-done:
		}
	}()

	payload, err := json.Marshal(req)
	if err != nil {
		return Response{}, fmt.Errorf("encode mimox-svc request: %w", err)
	}
	if _, err := conn.Write(append(payload, '\n')); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Response{}, ctxErr
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return Response{}, context.DeadlineExceeded
		}
		return Response{}, fmt.Errorf("write mimox-svc request: %w", err)
	}
	line, err := bufio.NewReader(io.LimitReader(conn, maxReplyBytes+1)).ReadBytes('\n')
	if err != nil && len(line) == 0 {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return Response{}, ctxErr
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return Response{}, context.DeadlineExceeded
		}
		return Response{}, fmt.Errorf("read mimox-svc reply: %w", err)
	}
	if len(line) > maxReplyBytes {
		return Response{}, errors.New("mimox-svc reply exceeds size limit")
	}
	line = bytes.TrimSpace(line)
	var out Response
	if err := json.Unmarshal(line, &out); err != nil {
		return Response{}, fmt.Errorf("decode mimox-svc reply: %w", err)
	}
	return out, nil
}

var (
	accountRe   = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	controlChar = regexp.MustCompile(`[\x00-\x1f\x7f]`)
)

// ValidateIntent checks structured privileged capture intent before talking to mimox-svc.
func ValidateIntent(intent session.PrivilegedIntent) error {
	switch intent.Mode {
	case session.PrivilegedOff, session.PrivilegedTun, session.PrivilegedTunOnly, session.PrivilegedProxify:
	default:
		return fmt.Errorf("unsupported privileged mode %q", intent.Mode)
	}
	switch intent.Stack {
	case "", "mixed", "gvisor", "system":
	default:
		return fmt.Errorf("unsupported TUN stack %q", intent.Stack)
	}
	if intent.MTU != 0 && (intent.MTU < 1280 || intent.MTU > 9000) {
		return fmt.Errorf("TUN MTU %d out of range 1280..9000", intent.MTU)
	}
	if len(intent.Rules) > maxRules {
		return fmt.Errorf("too many privileged rules (max %d)", maxRules)
	}
	for i, r := range intent.Rules {
		switch r.Kind {
		case "name", "path", "name-wildcard", "path-wildcard":
		default:
			return fmt.Errorf("rule %d: unsupported kind %q", i, r.Kind)
		}
		p := strings.TrimSpace(r.Pattern)
		if p == "" || len(p) > 512 || controlChar.MatchString(p) {
			return fmt.Errorf("rule %d: invalid pattern", i)
		}
		switch r.Action {
		case "core", "group", "direct", "reject":
		default:
			return fmt.Errorf("rule %d: unsupported action %q", i, r.Action)
		}
	}
	return nil
}

// buildRules puts the listeners of d in the place of policy groups. The
// programs of a group d does not have are refused: they are never sent out
// another way than the one chosen for them.
func buildRules(user []session.PrivilegedRule, d session.Deployment) []Rule {
	out := make([]Rule, 0, len(user))
	for _, r := range user {
		rule := Rule{Kind: r.Kind, Pattern: strings.TrimSpace(r.Pattern), Action: r.Action, Children: r.Children}
		if r.Action == "group" {
			if rule.Port = d.GroupPort(r); rule.Port == 0 {
				rule.Action = "reject"
			}
		}
		out = append(out, rule)
	}
	return out
}
