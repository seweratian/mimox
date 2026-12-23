// Command mimoxctl connects to the private local daemon.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

const (
	maxSource   = wire.MaxSourceBytes
	maxBackup   = wire.MaxArchiveBytes
	maxResponse = 32 << 20
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "mimoxctl:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("mimoxctl", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dataDir := flags.String("data-dir", "", "data directory of the local daemon")
	rpcUser := flags.String("rpc-user", "", "OpenWrt rpcd: switch to the service user before connecting; backups use fd 3")
	epoch := flags.String("epoch", "", "catalog epoch the IDs come from; refused if a restore replaced that catalog")
	flags.Usage = func() { fmt.Fprint(stderr, usage()) }
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() < 1 {
		flags.Usage()
		return errors.New("a command is required")
	}
	cmd, rest, err := findCommand(flags.Args())
	if err != nil {
		flags.Usage()
		return err
	}
	var archive *os.File
	if *rpcUser != "" {
		if err := assumeRPCUser(*rpcUser); err != nil {
			return fmt.Errorf("rpc user: %w", err)
		}
		if strings.HasPrefix(cmd.name, "backup ") {
			// rpcd opens the single ACL-protected staging file. Do not reopen
			// its path or grant the daemon access to the staging directory.
			archive = os.NewFile(3, "rpcd backup")
			if archive == nil {
				return errors.New("missing rpcd backup descriptor")
			}
			defer archive.Close()
			info, err := archive.Stat()
			if err != nil || !info.Mode().IsRegular() {
				return errors.New("rpcd backup must be a regular file")
			}
		}
	}
	if *dataDir == "" {
		*dataDir, err = localhost.DefaultDataDir()
		if err != nil {
			return err
		}
	}
	ctl, err := localhost.Connect(*dataDir)
	if err != nil {
		return err
	}
	defer ctl.Close()
	if *epoch != "" {
		ctl.Header = http.Header{}
		ctl.Header.Set(wire.CatalogEpochHeader, *epoch)
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	return cmd.execute(ctx, cli{client: ctl, out: stdout, archive: archive}, rest)
}

type cli struct {
	archive *os.File
	client  *localhost.Client
	out     io.Writer
}

func parsePrivilegedMode(mode string) (*session.PrivilegedChoice, error) {
	switch mode {
	case session.PrivilegedOff, session.PrivilegedTun, session.PrivilegedTunOnly, session.PrivilegedProxify:
		return &session.PrivilegedChoice{Mode: mode}, nil
	default:
		return nil, fmt.Errorf("invalid privileged mode %q (expected off, tun, tun_only or proxify)", mode)
	}
}

func (c cli) connect(ctx context.Context, args []string) error {
	payload, err := deployPayload(args)
	if err != nil {
		return err
	}
	data, err := c.request(ctx, http.MethodGet, "/v1/session/inspect", nil, maxResponse)
	if err != nil {
		return err
	}
	var snap session.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read session snapshot: %w", err)
	}
	action := "start"
	if snap.Active != nil {
		action = "switch"
	}
	return c.submitSnapshot(ctx, action, payload, snap)
}

// deployPayload reads the arguments of a command that runs a profile.
func deployPayload(args []string) (session.Payload, error) {
	wrong := func(why string) (session.Payload, error) {
		return session.Payload{}, fmt.Errorf("%w: %s", errUsage, why)
	}
	var p session.Payload
	for i := 0; i < len(args); i++ {
		mode, privileged := strings.CutPrefix(args[i], "--privileged=")
		if args[i] == "--privileged" {
			if i++; i == len(args) {
				return wrong("--privileged requires a mode")
			}
			mode, privileged = args[i], true
		}
		switch {
		case privileged:
			if p.Privileged != nil {
				return wrong("duplicate --privileged")
			}
			choice, err := parsePrivilegedMode(mode)
			if err != nil {
				return wrong(err.Error())
			}
			p.Privileged = choice
		case args[i] == "--sysproxy":
			if p.SystemProxy != nil {
				return wrong("duplicate --sysproxy")
			}
			p.SystemProxy = new(true)
		case strings.HasPrefix(args[i], "-") || p.ProfileID != 0:
			return wrong("unexpected option or argument")
		default:
			id, err := profileID(args[i])
			if err != nil {
				return wrong(err.Error())
			}
			p.ProfileID = id
		}
	}
	if p.ProfileID == 0 {
		return wrong("profile ID is required")
	}
	return p, nil
}

func (c cli) inspect(data []byte) error {
	var snapshot session.Snapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("read session snapshot: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Session: %s  generation %d\n", snapshot.Status, snapshot.Generation)
	if snapshot.Active != nil {
		fmt.Fprintf(&b, "Profile: %d  deployment %s  mixed port %d\n", snapshot.Active.ProfileID, snapshot.Active.ID, snapshot.Active.MixedPort)
	}
	if f := snapshot.Fault; f != nil {
		fmt.Fprintf(&b, "Fault: %s at %s: %s\n", f.Code, f.Stage, f.Message)
	}
	writeResource(&b, "Core", snapshot.Resources.Core)
	if !snapshot.Capabilities.SystemProxySupported {
		b.WriteString("System proxy: unsupported on this platform\n")
	} else {
		writeResource(&b, "System proxy", snapshot.Resources.SystemProxy)
	}
	if p := snapshot.Capabilities.Privileged; p != nil {
		fmt.Fprintf(&b, "Privileged service: available %t", p.ServiceAvailable)
		if p.ServiceVersion != "" {
			fmt.Fprintf(&b, "  version %s", p.ServiceVersion)
		}
		fmt.Fprintf(&b, "  tun %t  proxify %t  ndis %t", p.TunSupported, p.ProxifierSupported, p.NdisAvailable)
		if p.Reason != "" {
			fmt.Fprintf(&b, "  reason %s", p.Reason)
		}
		b.WriteByte('\n')
	}
	if snapshot.Resources.Privileged != nil {
		writeResource(&b, "Privileged", *snapshot.Resources.Privileged)
	}
	_, err := io.WriteString(c.out, b.String())
	return err
}

func (c cli) connections(data []byte) error {
	var snap session.ConnectionsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read connections snapshot: %w", err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Connections: %d  upload %d B  download %d B\n", len(snap.Connections), snap.UploadTotal, snap.DownloadTotal)
	for _, conn := range snap.Connections {
		target := conn.Host
		if target == "" {
			target = conn.DestinationIP
		}
		if conn.DestinationPort != "" {
			target += ":" + conn.DestinationPort
		}
		fmt.Fprintf(&b, "  %s  %s  %s  rule=%s  chains=[%s]  up=%d  down=%d\n",
			conn.ID, conn.Network, target, conn.Rule, strings.Join(conn.Chains, " -> "), conn.Upload, conn.Download)
	}
	_, err := io.WriteString(c.out, b.String())
	return err
}

func (c cli) traffic(data []byte) error {
	var snap session.TrafficSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read traffic snapshot: %w", err)
	}
	_, err := fmt.Fprintf(c.out, "Traffic: up %d B/s  down %d B/s\n", snap.Up, snap.Down)
	return err
}

func writeResource(b *strings.Builder, name string, f session.ResourceFact) {
	fmt.Fprintf(b, "%s: %s  owner %s  requested %t", name, f.Observed, f.Owner, f.Requested)
	if f.Target != "" {
		fmt.Fprintf(b, "  target %s", f.Target)
	}
	b.WriteByte('\n')
	if r := f.Reason; r != nil {
		fmt.Fprintf(b, "  %s: %s", r.Code, r.Message)
		if len(r.Fields) > 0 {
			fmt.Fprintf(b, " [%s]", strings.Join(r.Fields, ", "))
		}
		b.WriteByte('\n')
	}
}

func importRequest(value string) (wire.ImportRequest, error) {
	if u, err := url.Parse(value); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		if u.Hostname() == "" {
			return wire.ImportRequest{}, errors.New("subscription URL requires a host")
		}
		return wire.ImportRequest{URL: value}, nil
	}
	body, err := readFile(value, maxSource)
	if err != nil {
		return wire.ImportRequest{}, err
	}
	base := filepath.Base(value)
	name := strings.TrimSuffix(base, filepath.Ext(base))
	if name == "" {
		name = base
	}
	return wire.ImportRequest{Name: name, Content: body}, nil
}

func profileID(raw string) (wire.ID, error) {
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != raw {
		return 0, errors.New("profile ID must be a positive decimal integer")
	}
	return wire.ID(n), nil
}

func backupArgs(args []string, stdin io.Reader) (path, pass string, err error) {
	if len(args) == 0 {
		return "", "", errUsage
	}
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	fromStdin := flags.Bool("passphrase-stdin", false, "read the exact backup passphrase from stdin")
	flags.StringVar(&pass, "passphrase", "", "backup passphrase")
	if err := flags.Parse(args[1:]); err != nil {
		return "", "", errors.New("invalid backup options")
	}
	if flags.NArg() != 0 || strings.HasPrefix(args[0], "-") {
		return "", "", errUsage
	}
	if *fromStdin {
		if flags.NFlag() != 1 {
			return "", "", errors.New("choose only one passphrase source")
		}
		data, err := io.ReadAll(io.LimitReader(stdin, 4097))
		if err != nil || len(data) == 0 || len(data) > 4096 {
			return "", "", errors.New("invalid passphrase input")
		}
		pass = string(data)
	}
	return args[0], pass, nil
}

func readFile(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Join(errors.New("input must be a regular file"), f.Close())
	}
	data, err := readLimit(f, limit)
	return data, errors.Join(err, f.Close())
}

func readLimit(src io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(src, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("message size exceeds limit")
	}
	return data, nil
}

func (c cli) submit(ctx context.Context, action string, payload session.Payload) error {
	data, err := c.request(ctx, http.MethodGet, "/v1/session/inspect", nil, maxResponse)
	if err != nil {
		return err
	}
	var snap session.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read session snapshot: %w", err)
	}
	return c.submitSnapshot(ctx, action, payload, snap)
}

func (c cli) submitSnapshot(ctx context.Context, action string, payload session.Payload, snap session.Snapshot) error {
	var clientID, requestID [16]byte
	if _, err := rand.Read(clientID[:]); err != nil {
		return err
	}
	if _, err := rand.Read(requestID[:]); err != nil {
		return err
	}
	request := session.Request{ClientID: hex.EncodeToString(clientID[:]), RequestID: hex.EncodeToString(requestID[:]),
		CatalogEpoch: snap.CatalogEpoch, ExpectedGeneration: snap.Generation, Command: action, Payload: payload}
	data, err := c.request(ctx, http.MethodPost, "/v1/session/submit", request, maxResponse)
	if err != nil {
		return err
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var receipt session.Receipt
		if err := json.Unmarshal(data, &receipt); err != nil {
			return fmt.Errorf("read session receipt: %w", err)
		}
		if receipt.RequestID != request.RequestID || receipt.ClientID != request.ClientID {
			return errors.New("daemon returned a receipt for another request")
		}
		switch receipt.Status {
		case session.Accepted:
		case session.Succeeded, session.Failed:
			if err := c.print(data); err != nil {
				return err
			}
			if receipt.Failure != nil {
				return receipt.Failure
			}
			if receipt.Status == session.Failed {
				return errors.New("daemon reported a failed session command")
			}
			return nil
		default:
			return errors.New("daemon returned an unknown receipt status")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
		data, err = c.request(ctx, http.MethodPost, "/v1/session/result",
			wire.ResultRequest{ClientID: request.ClientID, RequestID: request.RequestID, CatalogEpoch: request.CatalogEpoch}, maxResponse)
		if err != nil {
			return err
		}
	}
}

func (c cli) show(ctx context.Context, method, path string, payload any) error {
	body, err := c.request(ctx, method, path, payload, maxResponse)
	if err != nil {
		return err
	}
	return c.print(body)
}

func (c cli) print(body []byte) error {
	if !json.Valid(body) {
		return errors.New("daemon returned invalid JSON")
	}
	_, err := c.out.Write(append(bytes.TrimSpace(body), '\n'))
	return err
}

func (c cli) request(ctx context.Context, method, path string, payload any, limit int64) ([]byte, error) {
	response, err := c.client.Do(ctx, method, path, payload)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		limit = 16 << 10
	}
	data, err := readLimit(response.Body, limit)
	if err = errors.Join(err, response.Body.Close()); err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure wire.Error
		if json.Unmarshal(data, &failure) == nil && failure.Code != "" && failure.Message != "" {
			return nil, failure
		}
		return nil, fmt.Errorf("daemon returned HTTP %d", response.StatusCode)
	}
	return data, nil
}
