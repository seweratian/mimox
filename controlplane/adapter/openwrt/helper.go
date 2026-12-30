package openwrt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/openwrt/flow"
	"github.com/seweratian/mimox/controlplane/session"
)

// The gateway helper protocol (v1) lets an unprivileged mimoxd drive the
// nftables table through mimox-gateway, which alone runs as root. One
// connection carries one newline-terminated JSON request and its reply.
// A request names one of five operations and carries only a GatewaySpec,
// which the helper normalizes again; never shell, paths or rule text.
const (
	HelperProtocol   = 1
	advancedProtocol = 2
	maxHelperMessage = 64 << 10
	helperTimeout    = 30 * time.Second
)

const (
	opCapabilities = "capabilities"
	opObserve      = "observe"
	opApply        = "apply"
	opRelease      = "release"
	opRepair       = "repair"
)

type helperRequest struct {
	Deployment string         `json:"deployment,omitempty"`
	Schedule   *flow.Schedule `json:"schedule,omitempty"`
	Version    int            `json:"v"`
	Op         string         `json:"op"`
	Spec       GatewaySpec    `json:"spec"`
	// Deployed and Requested are Observe's arguments: whether a deployment
	// is active (so a dropped table is reloaded) and whether it is wanted.
	Sockets   bool `json:"sockets,omitempty"`
	Deployed  bool `json:"deployed,omitempty"`
	Requested bool `json:"requested,omitempty"`
	// Action is Repair's restoreOriginal or keepCurrent.
	Action string `json:"action,omitempty"`
}

type helperResponse struct {
	Forward   string               `json:"forward,omitempty"`
	Version   int                  `json:"v"`
	Sockets   map[int][]string     `json:"sockets,omitempty"`
	Supported bool                 `json:"supported,omitempty"`
	Fact      session.ResourceFact `json:"fact"`
	// Kind classifies Error: conflict, unsupported, invalid or failed.
	Kind  string `json:"kind,omitempty"`
	Error string `json:"error,omitempty"`
}

// readMessage reads one newline-terminated JSON value of bounded size,
// rejecting unknown fields.
func readMessage(r io.Reader, v any) error {
	line, err := bufio.NewReader(io.LimitReader(r, maxHelperMessage+1)).ReadBytes('\n')
	if err != nil {
		if len(line) > maxHelperMessage {
			return errors.New("helper message exceeds size limit")
		}
		return fmt.Errorf("read helper message: %w", err)
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		return fmt.Errorf("decode helper message: %w", err)
	}
	// One value per line: anything after it but whitespace, even a stray
	// closing bracket that More would not report, is refused.
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return errors.New("helper message has trailing data")
	}
	return nil
}

func writeMessage(w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > maxHelperMessage {
		return errors.New("helper message exceeds size limit")
	}
	// A short write is not a failure to io.Writer's callers here: a socket
	// may take a message in pieces, and each piece must follow.
	for data = append(data, '\n'); len(data) > 0; {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// HelperClient is the capture adapter of an unprivileged mimoxd: every
// operation goes to the mimox-gateway helper over its Unix socket. A helper
// that is not running makes the gateway unavailable, not the daemon fail.
type HelperClient struct {
	spec GatewaySpec
	dial func(context.Context) (net.Conn, error)
}

var (
	_ session.CaptureAdapter  = (*HelperClient)(nil)
	_ session.CaptureTargeter = (*HelperClient)(nil)
)

// NewHelperClient validates spec and addresses the helper at socketPath.
func NewHelperClient(socketPath string, spec GatewaySpec) (*HelperClient, error) {
	if socketPath == "" {
		return nil, errors.New("gateway helper socket path is required")
	}
	normal, err := spec.Normalize()
	if err != nil {
		return nil, fmt.Errorf("gateway spec: %w", err)
	}
	return &HelperClient{spec: normal, dial: func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socketPath)
	}}, nil
}

// Spec returns the normalized takeover intent.
func (c *HelperClient) Spec() GatewaySpec { return c.spec }

// errHelperDown marks a helper that could not be reached at all.
var errHelperDown = errors.New("the MimoX gateway helper is not reachable")

// Keep the exact v1 handshake for basic redirection. Never downgrade
// a policy-routing request to a helper that cannot confirm ownership.
func (s GatewaySpec) protocol() int {
	if s.Flow {
		if len(s.DomainPins) > 32 || len(s.DomainRules) > 32 {
			return 7
		}
		return 6
	}
	if s.Tun || s.TProxyPort != 0 {
		return advancedProtocol
	}
	return HelperProtocol
}
func (c *HelperClient) call(ctx context.Context, req helperRequest) (helperResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, helperTimeout)
	defer cancel()
	conn, err := c.dial(ctx)
	if err != nil {
		return helperResponse{}, fmt.Errorf("%w: %v", errHelperDown, err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	req.Version, req.Spec = c.spec.protocol(), c.spec
	if err := writeMessage(conn, req); err != nil {
		return helperResponse{}, fmt.Errorf("%w: %v", errHelperDown, err)
	}
	var resp helperResponse
	if err := readMessage(conn, &resp); err != nil {
		// A refused peer is closed without a reply.
		return helperResponse{}, fmt.Errorf("%w: %v", errHelperDown, err)
	}
	if resp.Version != req.Version {
		return helperResponse{}, fmt.Errorf("gateway helper speaks protocol %d, want %d", resp.Version, req.Version)
	}
	return resp, nil
}

// result turns a reply into the fact and error the session expects.
func result(resp helperResponse) (session.ResourceFact, error) {
	switch resp.Kind {
	case "":
		return resp.Fact, nil
	case "conflict":
		return resp.Fact, fmt.Errorf("%w: %s", ErrConflict, resp.Error)
	case "unsupported":
		return resp.Fact, fmt.Errorf("%w: %s", ErrUnsupported, resp.Error)
	}
	return resp.Fact, fmt.Errorf("gateway helper: %s", resp.Error)
}

func helperDown(requested bool) session.ResourceFact {
	return reason(session.ResourceFact{Requested: requested, Observed: session.ResourceUnavailable, Owner: session.OwnerNone},
		"HelperUnavailable", "gateway", "cannot reach mimox-gateway; check the helper and its socket and directory permissions")
}

func (c *HelperClient) Capabilities() session.Capabilities {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resp, err := c.call(ctx, helperRequest{Op: opCapabilities})
	return session.Capabilities{CaptureSupported: err == nil && resp.Kind == "" && resp.Supported}
}

// CaptureTarget matches Adapter.CaptureTarget for the same spec.
func (c *HelperClient) CaptureTarget(session.Deployment) string {
	return c.spec.target()
}

func (c *HelperClient) Observe(ctx context.Context, deployment *session.Deployment, requested bool) (session.ResourceFact, error) {
	var id string
	if c.spec.Flow && deployment != nil {
		id = deployment.ID
	}
	resp, err := c.call(ctx, helperRequest{Op: opObserve, Deployment: id, Deployed: deployment != nil, Requested: requested})
	if errors.Is(err, errHelperDown) {
		return helperDown(requested), nil
	}
	if err != nil {
		return unknown(requested, "HelperFailed", "the gateway helper gave an unusable reply"), err
	}
	return result(resp)
}

func (c *HelperClient) Apply(ctx context.Context, d session.Deployment) (session.ResourceFact, error) {
	var id string
	if c.spec.Flow {
		id = d.ID
	}
	return c.change(ctx, helperRequest{Op: opApply, Deployment: id}, true)
}

func (c *HelperClient) Release(ctx context.Context) (session.ResourceFact, error) {
	return c.change(ctx, helperRequest{Op: opRelease}, false)
}

func (c *HelperClient) Repair(ctx context.Context, action string) (session.ResourceFact, error) {
	return c.change(ctx, helperRequest{Op: opRepair, Action: action}, false)
}

// change runs an operation that must not silently succeed without the
// helper: an unreachable helper is an error.
func (c *HelperClient) change(ctx context.Context, req helperRequest, requested bool) (session.ResourceFact, error) {
	resp, err := c.call(ctx, req)
	if errors.Is(err, errHelperDown) {
		return helperDown(requested), err
	}
	if err != nil {
		return unknown(requested, "HelperFailed", "the gateway helper gave an unusable reply"), err
	}
	return result(resp)
}

// EngineSockets reads only peer-child socket facts.
func (c *HelperClient) EngineSockets(pid int) []string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := c.call(ctx, helperRequest{Op: opObserve, Sockets: true})
	if err != nil || reply.Kind != "" {
		return nil
	}
	return reply.Sockets[pid]
}

// FlowUpdate can only refresh a lease for the current applied deployment.
// Slot numbers are fixed; no executable, program, ifindex or port crosses RPC.
func (c *HelperClient) FlowUpdate(ctx context.Context, id string, udp, tcp [128]uint8, lease int) (string, error) {
	pins := resolvePins(ctx, c.spec, func(ctx context.Context, host string, ip netip.Addr) int64 {
		return queryPin(ctx, host, ip, c.spec.DomainRules)
	})
	resp, err := c.call(ctx, helperRequest{Op: opApply, Deployment: id, Schedule: &flow.Schedule{UDP: udp, TCP: tcp, Lease: lease, Pins: pins}})
	if err != nil {
		return "", err
	}
	_, err = result(resp)
	return resp.Forward, err
}
