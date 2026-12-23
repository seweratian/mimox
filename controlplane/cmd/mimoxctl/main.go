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

const commands = `Usage: mimoxctl [--data-dir DIR] COMMAND

  profile import FILE_OR_URL
  profile list
  profile groups PROFILE_ID
  profile select PROFILE_ID GROUP MEMBER
  profile delay PROFILE_ID NAME
  profile detail PROFILE_ID
  profile delete PROFILE_ID
  profile refresh PROFILE_ID
  profile solo PROFILE_ID NODE_ID|off
  node archive NODE_ID
  node delete NODE_ID
  node place NODE_ID COUNTRY [CITY LATITUDE LONGITUDE]
  node place NODE_ID auto
  node locate PROFILE_ID NODE_ID [--refresh]
  node try-xray PROFILE_ID NODE_ID
  settings get
  settings set FILE|-
  compile preview PROFILE_ID
  status [--json]
  connect PROFILE_ID [--sysproxy] [--privileged=off|tun|tun_only|proxify]
  privileged set off|tun|tun_only|proxify
  session start PROFILE_ID [--sysproxy] [--privileged=off|tun|tun_only|proxify]
  session switch PROFILE_ID [--sysproxy] [--privileged=off|tun|tun_only|proxify]
  session sysproxy on|off
  session sysproxy repair --action restore|keep
  session privileged set off|tun|tun_only|proxify
  session select GROUP MEMBER
  session mode rule|global|direct
  session stop
  session inspect [--json]
  session proxies
  session connections [--json]
  session close-connection ID|--all
  session traffic [--json]
  session delay NAME URL [--timeout-ms MILLISECONDS]
  backup export FILE [--passphrase VALUE | --passphrase-stdin]
  backup import FILE [--passphrase VALUE | --passphrase-stdin]
  remote status [--json]
  remote pair --role admin|operator|readonly [--name LABEL] [--addr HOST:PORT] [--json]
  remote tokens [--json]
  remote revoke TOKEN_ID
`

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
	flags.Usage = func() { fmt.Fprint(stderr, commands) }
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
	command := flags.Args()
	if command[0] != "status" && command[0] != "connect" && len(command) < 2 {
		flags.Usage()
		return errors.New("a command and subcommand are required")
	}
	var archive *os.File
	if *rpcUser != "" {
		if err := assumeRPCUser(*rpcUser); err != nil {
			return fmt.Errorf("rpc user: %w", err)
		}
		if command[0] == "backup" {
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
		var err error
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
	c := cli{client: ctl, out: stdout, archive: archive}
	if command[0] == "status" {
		return c.execute(ctx, "session", "inspect", command[1:])
	}
	if command[0] == "connect" {
		return c.connect(ctx, command[1:])
	}
	return c.execute(ctx, command[0], command[1], command[2:])
}

type cli struct {
	archive *os.File
	client  *localhost.Client
	out     io.Writer
}

func (c cli) execute(ctx context.Context, group, action string, args []string) error {
	switch group + "/" + action {
	case "profile/groups", "profile/select", "profile/delay":
		if len(args) != map[string]int{"groups": 1, "select": 3, "delay": 2}[action] {
			return errors.New("invalid profile command arguments")
		}
		id, err := profileID(args[0])
		if err != nil {
			return err
		}
		if action == "delay" {
			return c.show(ctx, http.MethodPost, "/v1/session/delay", map[string]any{"profileId": id, "name": args[1]})
		}
		if action == "select" {
			return c.choose(ctx, id, args[1], args[2])
		}
		view, err := c.policy(ctx, id)
		if err != nil {
			return err
		}
		data, err := json.Marshal(view)
		if err != nil {
			return err
		}
		return c.print(data)
	case "profile/list":
		if len(args) != 0 {
			return errors.New("usage: profile list")
		}
		return c.show(ctx, http.MethodGet, "/v1/profiles", nil)
	case "profile/import":
		if len(args) != 1 {
			return errors.New("usage: profile import FILE_OR_URL")
		}
		input, err := importRequest(args[0])
		if err != nil {
			return err
		}
		return c.show(ctx, http.MethodPost, "/v1/profiles/import", input)
	case "profile/detail", "profile/delete", "profile/refresh", "compile/preview":
		if len(args) != 1 {
			return fmt.Errorf("usage: %s %s PROFILE_ID", group, action)
		}
		id, err := profileID(args[0])
		if err != nil {
			return err
		}
		path := "/v1/profiles/refresh"
		if group == "compile" {
			path = "/v1/compile/preview"
		} else if action == "detail" {
			query := url.Values{"profileId": {strconv.FormatInt(int64(id), 10)}}
			return c.show(ctx, http.MethodGet, "/v1/profiles/detail?"+query.Encode(), nil)
		} else if action == "delete" {
			path = "/v1/profiles/delete"
		}
		return c.show(ctx, http.MethodPost, path, wire.ProfileRequest{ProfileID: id})
	case "node/archive", "node/delete":
		if len(args) != 1 {
			return fmt.Errorf("usage: node %s NODE_ID", action)
		}
		id, err := profileID(args[0])
		if err != nil {
			return err
		}
		return c.show(ctx, http.MethodPost, "/v1/nodes/"+action, map[string]any{"nodeId": id})
	case "profile/solo":
		return c.solo(ctx, args)
	case "node/place":
		return c.place(ctx, args)
	case "node/locate", "node/try-xray":
		return c.probeNode(ctx, action, args)
	case "settings/get":
		if len(args) != 0 {
			return errors.New("usage: settings get")
		}
		return c.show(ctx, http.MethodGet, "/v1/settings", nil)
	case "settings/set":
		if len(args) != 1 {
			return errors.New("usage: settings set FILE")
		}
		var data []byte
		var err error
		if args[0] == "-" {
			data, err = readLimit(os.Stdin, 1<<20)
		} else {
			data, err = readFile(args[0], 1<<20)
		}
		if err != nil {
			return err
		}
		data = bytes.TrimSpace(data)
		if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
			return errors.New("settings file must contain one JSON object")
		}
		return c.show(ctx, http.MethodPut, "/v1/settings", json.RawMessage(data))
	case "session/inspect":
		switch {
		case len(args) == 0:
			return c.inspect(ctx)
		case len(args) == 1 && args[0] == "--json":
			return c.show(ctx, http.MethodGet, "/v1/session/inspect", nil)
		}
		return errors.New("usage: session inspect [--json]")
	case "session/mode":
		if len(args) != 1 {
			return errors.New("usage: session mode rule|global|direct")
		}
		return c.show(ctx, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: args[0]})
	case "session/proxies":
		if len(args) != 0 {
			return errors.New("usage: session proxies")
		}
		return c.show(ctx, http.MethodGet, "/v1/session/proxies", nil)
	case "session/connections":
		switch {
		case len(args) == 0:
			return c.connections(ctx)
		case len(args) == 1 && args[0] == "--json":
			return c.show(ctx, http.MethodGet, "/v1/session/connections", nil)
		}
		return errors.New("usage: session connections [--json]")
	case "session/close-connection":
		if len(args) != 1 || strings.TrimSpace(args[0]) == "" {
			return errors.New("usage: session close-connection ID|--all")
		}
		if args[0] == "--all" {
			return c.show(ctx, http.MethodDelete, "/v1/session/connections", nil)
		}
		id := args[0]
		if id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
			return errors.New("invalid connection ID")
		}
		return c.show(ctx, http.MethodDelete, "/v1/session/connections/"+url.PathEscape(id), nil)
	case "session/traffic":
		switch {
		case len(args) == 0:
			return c.traffic(ctx)
		case len(args) == 1 && args[0] == "--json":
			return c.show(ctx, http.MethodGet, "/v1/session/traffic", nil)
		}
		return errors.New("usage: session traffic [--json]")
	case "remote/status", "remote/pair", "remote/tokens", "remote/revoke":
		return c.remote(ctx, action, args)
	case "session/delay":
		const usage = "usage: session delay NAME URL [--timeout-ms MILLISECONDS]"
		if len(args) < 2 {
			return errors.New(usage)
		}
		request := wire.DelayRequest{Name: args[0], URL: args[1]}
		flags := flag.NewFlagSet("session delay", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.IntVar(&request.TimeoutMS, "timeout-ms", 0, "delay test timeout in milliseconds")
		if err := flags.Parse(args[2:]); err != nil || flags.NArg() != 0 {
			return errors.New(usage)
		}
		return c.show(ctx, http.MethodPost, "/v1/session/delay", request)
	case "session/start", "session/switch":
		id, sysproxy, priv, err := sessionDeployArgs(args)
		if err != nil {
			return fmt.Errorf("usage: session %s PROFILE_ID [--sysproxy] [--privileged=off|tun|tun_only|proxify]: %w", action, err)
		}
		return c.submit(ctx, action, session.Payload{ProfileID: id, SystemProxy: sysproxy, Privileged: priv})
	case "privileged/set":
		return c.setPrivilegedArgs(ctx, args)
	case "session/privileged":
		if len(args) >= 1 && args[0] == "set" {
			return c.setPrivilegedArgs(ctx, args[1:])
		}
		return errors.New("usage: session privileged set off|tun|tun_only|proxify")
	case "session/sysproxy":
		if len(args) == 1 && (args[0] == "on" || args[0] == "off") {
			enabled := args[0] == "on"
			return c.submit(ctx, "setSystemProxy", session.Payload{SystemProxy: &enabled})
		}
		if len(args) == 3 && args[0] == "repair" && args[1] == "--action" {
			action := ""
			switch args[2] {
			case "restore":
				action = "restoreOriginal"
			case "keep":
				action = "keepCurrent"
			default:
				return errors.New("usage: session sysproxy repair --action restore|keep")
			}
			return c.submit(ctx, "repairSystemProxy", session.Payload{Action: action})
		}
		return errors.New("usage: session sysproxy on|off|repair --action restore|keep")
	case "session/select":
		if len(args) != 2 {
			return errors.New("usage: session select GROUP MEMBER")
		}
		return c.choose(ctx, 0, args[0], args[1])
	case "session/stop":
		if len(args) != 0 {
			return errors.New("usage: session stop")
		}
		return c.submit(ctx, action, session.Payload{})
	case "backup/export", "backup/import":
		path, pass, err := backupArgs(args, os.Stdin)
		if err != nil {
			return err
		}
		if action == "import" {
			var data []byte
			if c.archive != nil {
				data, err = readLimit(c.archive, maxBackup)
			} else {
				data, err = readFile(path, maxBackup)
			}
			if err != nil {
				return err
			}
			return c.show(ctx, http.MethodPost, "/v1/backup/import", wire.BackupImportRequest{Data: data, Passphrase: pass})
		}
		data, err := c.request(ctx, http.MethodPost, "/v1/backup/export", wire.BackupExportRequest{Passphrase: pass}, maxBackup)
		if err != nil {
			return err
		}
		if c.archive != nil {
			if _, err := c.archive.Write(data); err != nil {
				return err
			}
		} else if err := localhost.WritePrivate(path, data); err != nil {
			return err
		}
		out, err := json.Marshal(struct {
			Path string `json:"path"`
		}{path})
		if err != nil {
			return err
		}
		return c.print(out)
	default:
		return fmt.Errorf("unknown command %q", group+" "+action)
	}
}

func parsePrivilegedMode(mode string) (*session.PrivilegedChoice, error) {
	switch mode {
	case session.PrivilegedOff, session.PrivilegedTun, session.PrivilegedTunOnly, session.PrivilegedProxify:
		return &session.PrivilegedChoice{Mode: mode}, nil
	default:
		return nil, fmt.Errorf("invalid privileged mode %q (expected off, tun, tun_only or proxify)", mode)
	}
}

func (c cli) setPrivilegedArgs(ctx context.Context, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: privileged set off|tun|tun_only|proxify")
	}
	intent, err := parsePrivilegedMode(args[0])
	if err != nil {
		return err
	}
	return c.submit(ctx, "set_privileged", session.Payload{Privileged: intent})
}

func (c cli) connect(ctx context.Context, args []string) error {
	id, sysproxy, priv, err := sessionDeployArgs(args)
	if err != nil {
		return fmt.Errorf("usage: connect PROFILE_ID [--sysproxy] [--privileged=off|tun|tun_only|proxify]: %w", err)
	}
	data, err := c.request(ctx, http.MethodGet, "/v1/session/inspect", nil, maxResponse)
	if err != nil {
		return err
	}
	var snap session.Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read session snapshot: %w", err)
	}
	cmd := "start"
	if snap.Active != nil {
		cmd = "switch"
	}
	return c.submit(ctx, cmd, session.Payload{ProfileID: id, SystemProxy: sysproxy, Privileged: priv})
}

func sessionDeployArgs(args []string) (wire.ID, *bool, *session.PrivilegedChoice, error) {
	var raw string
	requested := false
	var priv *session.PrivilegedChoice
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--sysproxy" {
			if requested {
				return 0, nil, nil, errors.New("duplicate --sysproxy")
			}
			requested = true
			continue
		}
		if mode, ok := strings.CutPrefix(arg, "--privileged="); ok {
			if priv != nil {
				return 0, nil, nil, errors.New("duplicate --privileged")
			}
			parsed, err := parsePrivilegedMode(mode)
			if err != nil {
				return 0, nil, nil, err
			}
			priv = parsed
			continue
		}
		if arg == "--privileged" {
			if priv != nil {
				return 0, nil, nil, errors.New("duplicate --privileged")
			}
			if i+1 >= len(args) {
				return 0, nil, nil, errors.New("--privileged requires a mode")
			}
			i++
			parsed, err := parsePrivilegedMode(args[i])
			if err != nil {
				return 0, nil, nil, err
			}
			priv = parsed
			continue
		}
		if strings.HasPrefix(arg, "-") || raw != "" {
			return 0, nil, nil, errors.New("unexpected option or argument")
		}
		raw = arg
	}
	if raw == "" {
		return 0, nil, nil, errors.New("profile ID is required")
	}
	id, err := profileID(raw)
	if err != nil {
		return 0, nil, nil, err
	}
	if !requested {
		return id, nil, priv, nil
	}
	enabled := true
	return id, &enabled, priv, nil
}

func (c cli) inspect(ctx context.Context) error {
	data, err := c.request(ctx, http.MethodGet, "/v1/session/inspect", nil, maxResponse)
	if err != nil {
		return err
	}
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
	_, err = io.WriteString(c.out, b.String())
	return err
}

func (c cli) connections(ctx context.Context) error {
	data, err := c.request(ctx, http.MethodGet, "/v1/session/connections", nil, maxResponse)
	if err != nil {
		return err
	}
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
	_, err = io.WriteString(c.out, b.String())
	return err
}

func (c cli) traffic(ctx context.Context) error {
	data, err := c.request(ctx, http.MethodGet, "/v1/session/traffic", nil, maxResponse)
	if err != nil {
		return err
	}
	var snap session.TrafficSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return fmt.Errorf("read traffic snapshot: %w", err)
	}
	_, err = fmt.Fprintf(c.out, "Traffic: up %d B/s  down %d B/s\n", snap.Up, snap.Down)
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
		return "", "", errors.New("usage: backup <export|import> FILE [--passphrase VALUE | --passphrase-stdin]")
	}
	flags := flag.NewFlagSet("backup", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	fromStdin := flags.Bool("passphrase-stdin", false, "read the exact backup passphrase from stdin")
	flags.StringVar(&pass, "passphrase", "", "backup passphrase")
	if err := flags.Parse(args[1:]); err != nil {
		return "", "", errors.New("invalid backup options")
	}
	if flags.NArg() != 0 || strings.HasPrefix(args[0], "-") {
		return "", "", errors.New("usage: backup <export|import> FILE [--passphrase VALUE | --passphrase-stdin]")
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
				return fmt.Errorf("%s: %s", receipt.Failure.Code, receipt.Failure.Message)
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
			return nil, fmt.Errorf("%s: %s", failure.Code, failure.Message)
		}
		return nil, fmt.Errorf("daemon returned HTTP %d", response.StatusCode)
	}
	return data, nil
}
