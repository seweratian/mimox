//go:build mimox_openwrt

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"

	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/session"
)

// byID permits only canonical numeric identifiers inside fixed API routes.
func byID(method, prefix, suffix string) handler {
	return func(c cli, ctx context.Context, args []string) error {
		if _, err := profileID(args[0]); err != nil {
			return err
		}
		return c.show(ctx, method, prefix+args[0]+suffix, nil)
	}
}

// Check the active profile before using the generation of that snapshot.
func selectCommand(path bool) handler {
	return func(c cli, ctx context.Context, args []string) error {
		id, err := profileID(args[0])
		if err != nil {
			return err
		}
		raw, err := c.request(ctx, http.MethodGet, "/v1/session/inspect", nil, maxResponse)
		if err != nil {
			return err
		}
		var snap session.Snapshot
		if err = json.Unmarshal(raw, &snap); err != nil {
			return err
		}
		if snap.Active == nil || snap.Active.ProfileID != id {
			return errors.New("switch to this profile first")
		}
		payload := session.Payload{Group: args[1], Path: path}
		action := "unpin"
		if path {
			payload.Member = args[2]
			action = "select"
		}
		return c.submitSnapshot(ctx, action, payload, snap)
	}
}

// The allowlisted diagnostics report is a small ZIP, not a JSON response.
func (c cli) diagnosticArchive(ctx context.Context, _ []string) error {
	data, err := c.request(ctx, http.MethodPost, "/v1/diagnostics/export", struct{}{}, 1<<20)
	if err != nil {
		return err
	}
	if len(data) < 4 || string(data[:4]) != "PK\x03\x04" {
		return errors.New("invalid diagnostic archive")
	}
	return json.NewEncoder(c.out).Encode(map[string]string{"data": base64.StdEncoding.EncodeToString(data)})
}

// Query one bounded cursor window. The service requests a fresh snapshot
// when its instance changes or the cursor falls outside its retained events.
func watchWindow(c cli, ctx context.Context, args []string) error {
	if strings.TrimSpace(args[0]) == "" || len(args[0]) > 256 {
		return errors.New("invalid instance")
	}
	seq, err := strconv.ParseUint(args[1], 10, 63)
	if err != nil {
		return err
	}
	return c.show(ctx, http.MethodGet, "/v1/session/watch?instanceId="+url.QueryEscape(args[0])+"&after="+strconv.FormatUint(seq, 10), nil)
}
func init() {
	commands = append(commands, []command{
		{"panel watch", "INSTANCE SEQ", 2, watchWindow},
		{"panel additions", "ID", 1, byID(http.MethodGet, "/v1/additions?profileId=", "")},
		{"panel select-path", "ID GROUP MEMBER", 3, selectCommand(true)},
		{"panel unpin", "ID GROUP", 2, selectCommand(false)},
		{"panel raw-full", "ID", 1, byID(http.MethodGet, "/v1/compile/raw?profileId=", "&redact=false")},
		{"panel profile-source", "", 0, postObject("/v1/profiles/source")},
		{"panel close-one", "CONNECTION", 1, cli.closeConnection},
		{"panel dns-probe", "ID", 1, byID(http.MethodGet, "/v1/dns_guard/status?nodeId=", "&probe=true")},
		{"panel library-ensure", "", 0, postObject("/v1/library/ensure")},
		{"panel relay-save", "", 0, postObject("/v1/profiles/migrate-relay/save")},
		{"panel relay-preview", "", 0, postObject("/v1/profiles/migrate-relay/preview")},
		{"panel unpick", "ID", 1, byID(http.MethodDelete, "/v1/library/picks/", "")},
		{"panel exit-pick", "", 0, postObject("/v1/selections/exit")},
		{"panel provider-copy", "", 0, postObject("/v1/library/provider-node")},
		{"panel locations", "", 0, get("/v1/nodes/location")},
		{"panel diagnostics", "", 0, cli.diagnosticArchive},
		{"panel raw-preview", "ID", 1, byID(http.MethodGet, "/v1/compile/raw?profileId=", "&redact=true")},
		{"panel hello", "", 0, get("/v1/hello")},
		{"panel dns-guard", "", 0, get("/v1/dns_guard/status")},
		{"panel udp-health", "", 0, get("/v1/session/udp-health")},
		{"panel memory", "", 0, get("/v1/session/memory")},
		{"panel library-order", "", 0, putObject("/v1/library/picks/order")},
		{"panel rule-order", "", 0, putObject("/v1/rules/order")},
		{"panel dav-restore", "", 0, postObject("/v1/webdav/restore")},
		{"panel dav-upload", "", 0, postObject("/v1/webdav/upload")},
		{"panel dav-list", "", 0, postObject("/v1/webdav/list")},
		{"panel dav-test", "", 0, postObject("/v1/webdav/test")},
		{"panel node-export", "", 0, postObject("/v1/nodes/export")},
		{"panel node-detail", "", 0, postObject("/v1/nodes/detail")},
		{"panel yaml-save", "", 0, postObject("/v1/profiles/yaml/save")},
		{"panel override-content", "", 0, postObject("/v1/overrides/content")},
		{"panel profile-yaml", "", 0, postObject("/v1/profiles/yaml")},
		{"panel dns-settings", "", 0, get("/v1/settings/dns")},
		{"panel logs", "", 0, get("/v1/session/logs?after=0")},
		{"panel runtime-rules", "", 0, get("/v1/session/rules")},
		{"panel providers", "", 0, get("/v1/session/rule-providers")},
		{"panel traffic-days", "", 0, get("/v1/traffic/days")},
		{"panel versions", "", 0, get("/v1/system/versions")},
		{"panel geo-status", "", 0, get("/v1/geodata/status")},
		{"panel rules", "", 0, get("/v1/rules?scope=all")},
		{"panel dns-query", "", 0, postObject("/v1/session/dns/query")},
		{"panel import-content", "", 0, postObject("/v1/profiles/import")},
		{"panel library-preview", "", 0, postObject("/v1/library/preview")},
		{"panel library-import", "", 0, postObject("/v1/library/import")},
		{"panel library-node", "", 0, postObject("/v1/library/node")},
		{"panel profile-update", "", 0, postObject("/v1/profiles/update")},
		{"panel node-update", "", 0, postObject("/v1/nodes/update")},
		{"panel rule-save", "", 0, postObject("/v1/rules/upsert")},
		{"panel rule-delete", "", 0, postObject("/v1/rules/delete")},
		{"panel override-save", "", 0, postObject("/v1/overrides/upsert")},
		{"panel override-test", "", 0, postObject("/v1/overrides/test")},
		{"panel override-delete", "", 0, postObject("/v1/overrides/delete")},
		{"panel update-check", "", 0, postObject("/v1/update/check")},
		{"panel geo-update", "", 0, postObject("/v1/geodata/update")},
		{"panel provider-update", "", 0, postObject("/v1/session/rule-providers/update")},
		{"panel library-pick", "", 0, postObject("/v1/library/picks")},
		{"panel borrow-set", "", 0, postObject("/v1/borrow/set")},
		{"panel addition-add", "", 0, postObject("/v1/additions/add")},
		{"panel addition-delete", "", 0, postObject("/v1/additions/delete")},
	}...)
}
func postObject(path string) handler { return objectCommand(http.MethodPost, path) }
func putObject(path string) handler  { return objectCommand(http.MethodPut, path) }

// objectCommand reads structured LuCI input on stdin. Each command fixes the
// destination and the daemon checks the request against its product schema.
func objectCommand(method, path string) handler {
	return func(c cli, ctx context.Context, _ []string) error {
		data, err := readLimit(os.Stdin, 1<<20)
		if err != nil {
			return err
		}
		data = bytes.TrimSpace(data)
		if len(data) == 0 || data[0] != '{' || !json.Valid(data) {
			return errors.New("expected a JSON object")
		}
		return c.show(ctx, method, path, json.RawMessage(data))
	}
}
