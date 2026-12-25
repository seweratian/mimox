package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

// command is one command line. count is how many arguments it takes;
// anyCount is for one that reads them itself and answers errUsage to the
// wrong ones.
type command struct {
	name, args string
	count      int
	run        handler
}

type handler func(c cli, ctx context.Context, args []string) error

const (
	anyCount    = -1
	deployArgs  = "PROFILE_ID [--sysproxy] [--privileged=off|tun|tun_only|proxify]"
	captureArgs = "off|tun|tun_only|proxify"
	backupUsage = "FILE [--passphrase VALUE | --passphrase-stdin]"
)

var errUsage = errors.New("wrong arguments")

var commands = []command{
	{"profile import", "FILE_OR_URL", 1, cli.importProfile},
	{"profile list", "", 0, get("/v1/profiles")},
	{"profile groups", "PROFILE_ID", 1, cli.groups},
	{"profile select", "PROFILE_ID GROUP MEMBER", 3, cli.selectOffline},
	{"profile delay", "PROFILE_ID NAME", 2, cli.delayOffline},
	{"profile detail", "PROFILE_ID", 1, cli.profileDetail},
	{"profile delete", "PROFILE_ID", 1, postProfile("/v1/profiles/delete")},
	{"profile refresh", "PROFILE_ID", 1, postProfile("/v1/profiles/refresh")},
	{"profile primary", "PROFILE_ID GROUP", 2, cli.primary},
	{"profile solo", "PROFILE_ID NODE_ID|off", 2, cli.solo},
	{"node archive", "NODE_ID", 1, postNode("/v1/nodes/archive")},
	{"node cleanup", "PROFILE_ID", 1, postProfile("/v1/nodes/cleanup")},
	{"node delete", "NODE_ID", 1, postNode("/v1/nodes/delete")},
	{"node place", "NODE_ID auto|COUNTRY [CITY LATITUDE LONGITUDE]", anyCount, cli.place},
	{"node locate", "PROFILE_ID NODE_ID [--refresh]", anyCount, cli.locate},
	{"node try-xray", "PROFILE_ID NODE_ID", 2, cli.tryXray},
	{"settings get", "", 0, get("/v1/settings")},
	{"settings set", "FILE|-", 1, cli.saveSettings},
	{"compile preview", "PROFILE_ID", 1, postProfile("/v1/compile/preview")},
	{"status", "[--json]", anyCount, textOrJSON("/v1/session/inspect", cli.inspect)},
	{"connect", deployArgs, anyCount, cli.connect},
	{"privileged set", captureArgs, 1, cli.setPrivileged},
	{"session start", deployArgs, anyCount, deploy("start")},
	{"session switch", deployArgs, anyCount, deploy("switch")},
	{"session sysproxy", "on|off|repair --action restore|keep", anyCount, cli.systemProxy},
	{"session privileged set", captureArgs, 1, cli.setPrivileged},
	{"session select", "GROUP MEMBER", 2, func(c cli, ctx context.Context, args []string) error { return c.choose(ctx, 0, args[0], args[1]) }},
	{"session mode", "rule|global|direct", 1, func(c cli, ctx context.Context, args []string) error {
		return c.show(ctx, http.MethodPost, "/v1/session/mode", wire.ModeRequest{Mode: args[0]})
	}},
	{"session stop", "", 0, func(c cli, ctx context.Context, _ []string) error { return c.submit(ctx, "stop", session.Payload{}) }},
	{"session inspect", "[--json]", anyCount, textOrJSON("/v1/session/inspect", cli.inspect)},
	{"session proxies", "", 0, get("/v1/session/proxies")},
	{"session connections", "[--json]", anyCount, textOrJSON("/v1/session/connections", cli.connections)},
	{"session close-connection", "ID|--all", 1, cli.closeConnection},
	{"session traffic", "[--json]", anyCount, textOrJSON("/v1/session/traffic", cli.traffic)},
	{"session delay", "NAME URL [--timeout-ms MILLISECONDS]", anyCount, cli.delay},
	{"backup export", backupUsage, anyCount, cli.exportBackup},
	{"backup import", backupUsage, anyCount, cli.importBackup},
	{"remote status", "[--json]", anyCount, textOrJSON("/v1/remote/status", cli.remoteStatus)},
	{"remote pair", "--role admin|operator|readonly [--name LABEL] [--addr HOST:PORT] [--json]", anyCount, cli.pair},
	{"remote tokens", "[--json]", anyCount, textOrJSON("/v1/remote/tokens", cli.remoteTokens)},
	{"remote revoke", "TOKEN_ID", 1, cli.revokeToken},
}

func usage() string {
	var b strings.Builder
	b.WriteString("Usage: mimoxctl [--data-dir DIR] COMMAND\n\n")
	for _, c := range commands {
		b.WriteString("  " + strings.TrimSpace(c.name+" "+c.args) + "\n")
	}
	return b.String()
}

// findCommand splits line into the command it names and the arguments.
func findCommand(line []string) (command, []string, error) {
	for _, c := range commands {
		words := strings.Fields(c.name)
		if len(line) >= len(words) && strings.Join(line[:len(words)], " ") == c.name {
			return c, line[len(words):], nil
		}
	}
	return command{}, nil, fmt.Errorf("unknown command %q", strings.Join(line[:min(2, len(line))], " "))
}

func (cmd command) execute(ctx context.Context, c cli, args []string) error {
	err := errUsage
	if cmd.count == anyCount || cmd.count == len(args) {
		err = cmd.run(c, ctx, args)
	}
	if errors.Is(err, errUsage) {
		return fmt.Errorf("%w; usage: %s", err, strings.TrimSpace(cmd.name+" "+cmd.args))
	}
	return err
}

func get(path string) handler {
	return func(c cli, ctx context.Context, _ []string) error { return c.show(ctx, http.MethodGet, path, nil) }
}

func postProfile(path string) handler {
	return func(c cli, ctx context.Context, args []string) error {
		id, err := profileID(args[0])
		if err != nil {
			return err
		}
		return c.show(ctx, http.MethodPost, path, wire.ProfileRequest{ProfileID: id})
	}
}

func postNode(path string) handler {
	return func(c cli, ctx context.Context, args []string) error {
		id, err := nodeID(args[0])
		if err != nil {
			return err
		}
		return c.show(ctx, http.MethodPost, path, map[string]wire.ID{"nodeId": id})
	}
}

// textOrJSON answers with what path returns: put into words by text, or as
// it is with --json.
func textOrJSON(path string, text func(cli, []byte) error) handler {
	return func(c cli, ctx context.Context, args []string) error {
		asJSON := len(args) == 1 && args[0] == "--json"
		if len(args) != 0 && !asJSON {
			return errUsage
		}
		data, err := c.request(ctx, http.MethodGet, path, nil, maxResponse)
		if err != nil {
			return err
		}
		if asJSON {
			return c.print(data)
		}
		return text(c, data)
	}
}

func deploy(action string) handler {
	return func(c cli, ctx context.Context, args []string) error {
		payload, err := deployPayload(args)
		if err != nil {
			return err
		}
		return c.submit(ctx, action, payload)
	}
}

func (c cli) importProfile(ctx context.Context, args []string) error {
	input, err := importRequest(args[0])
	if err != nil {
		return err
	}
	return c.show(ctx, http.MethodPost, "/v1/profiles/import", input)
}

func (c cli) groups(ctx context.Context, args []string) error {
	id, err := profileID(args[0])
	if err != nil {
		return err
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
}

func (c cli) selectOffline(ctx context.Context, args []string) error {
	id, err := profileID(args[0])
	if err != nil {
		return err
	}
	return c.choose(ctx, id, args[1], args[2])
}

func (c cli) delayOffline(ctx context.Context, args []string) error {
	id, err := profileID(args[0])
	if err != nil {
		return err
	}
	return c.show(ctx, http.MethodPost, "/v1/session/delay", map[string]any{"profileId": id, "name": args[1]})
}

func (c cli) profileDetail(ctx context.Context, args []string) error {
	if _, err := profileID(args[0]); err != nil {
		return err
	}
	return c.show(ctx, http.MethodGet, "/v1/profiles/detail?"+url.Values{"profileId": args}.Encode(), nil)
}

func (c cli) saveSettings(ctx context.Context, args []string) error {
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
}

func (c cli) closeConnection(ctx context.Context, args []string) error {
	id := args[0]
	switch {
	case id == "--all":
		return c.show(ctx, http.MethodDelete, "/v1/session/connections", nil)
	case strings.TrimSpace(id) == "":
		return errUsage
	case id == "." || id == ".." || strings.ContainsAny(id, "/\\"):
		return errors.New("invalid connection ID")
	}
	return c.show(ctx, http.MethodDelete, "/v1/session/connections/"+url.PathEscape(id), nil)
}

func (c cli) delay(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return errUsage
	}
	request := wire.DelayRequest{Name: args[0], URL: args[1]}
	flags := flag.NewFlagSet("session delay", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.IntVar(&request.TimeoutMS, "timeout-ms", 0, "delay test timeout in milliseconds")
	if err := flags.Parse(args[2:]); err != nil || flags.NArg() != 0 {
		return errUsage
	}
	return c.show(ctx, http.MethodPost, "/v1/session/delay", request)
}

func (c cli) setPrivileged(ctx context.Context, args []string) error {
	choice, err := parsePrivilegedMode(args[0])
	if err != nil {
		return err
	}
	return c.submit(ctx, "set_privileged", session.Payload{Privileged: choice})
}

func (c cli) systemProxy(ctx context.Context, args []string) error {
	switch strings.Join(args, " ") {
	case "on", "off":
		enabled := args[0] == "on"
		return c.submit(ctx, "setSystemProxy", session.Payload{Capture: &enabled})
	case "repair --action restore":
		return c.submit(ctx, "repairSystemProxy", session.Payload{Action: "restoreOriginal"})
	case "repair --action keep":
		return c.submit(ctx, "repairSystemProxy", session.Payload{Action: "keepCurrent"})
	}
	return errUsage
}

func (c cli) exportBackup(ctx context.Context, args []string) error {
	path, pass, err := backupArgs(args, os.Stdin)
	if err != nil {
		return err
	}
	data, err := c.request(ctx, http.MethodPost, "/v1/backup/export", wire.BackupExportRequest{Passphrase: pass}, maxBackup)
	if err != nil {
		return err
	}
	if c.archive != nil {
		_, err = c.archive.Write(data)
	} else {
		err = localhost.WritePrivate(path, data)
	}
	if err != nil {
		return err
	}
	out, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		return err
	}
	return c.print(out)
}

func (c cli) importBackup(ctx context.Context, args []string) error {
	path, pass, err := backupArgs(args, os.Stdin)
	if err != nil {
		return err
	}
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
