package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/api/wire"
	"github.com/seweratian/mimox/controlplane/session"
)

// operationRoles is the least role each operation needs on the remote
// listener. An operation missing here (daemon.shutdown)
// is never served remotely, and hello does not list it.
var operationRoles = map[string]remote.Role{
	"settings.routingMark":  remote.Admin,
	"session.offlineDelay":  remote.Admin,
	"compile.raw":           remote.Admin,
	"diagnostics.export":    remote.Admin,
	"geodata.status":        remote.Readonly,
	"geodata.update":        remote.Admin,
	"system.versions":       remote.Readonly,
	"session.logs":          remote.Admin,
	"dns_guard.status":      remote.Admin,
	"node.location":         remote.Admin,
	"proxifierRule.list":    remote.Operator,
	"proxifierRule.upsert":  remote.Admin,
	"proxifierRule.delete":  remote.Admin,
	"proxifierRule.reorder": remote.Admin,
	"rule.list":             remote.Readonly,
	"rule.upsert":           remote.Admin,
	"rule.delete":           remote.Admin,
	"rule.reorder":          remote.Admin,
	"addition.list":         remote.Readonly,
	"addition.add":          remote.Admin,
	"addition.delete":       remote.Admin,
	"apps.scan":             "", // No valid remote role can enumerate local programs.

	"profile.list": remote.Readonly, "profile.detail": remote.Readonly, "settings.get": remote.Readonly, "settings.dns": remote.Readonly,
	"session.inspect": remote.Readonly, "session.watch": remote.Readonly, "session.result": remote.Readonly,
	"session.proxies": remote.Readonly, "session.connections": remote.Readonly, "session.traffic": remote.Readonly,
	"session.rules": remote.Readonly, "session.dnsQuery": remote.Operator,

	"session.submit": remote.Operator, "session.setSystemProxy": remote.Operator,
	"session.repairSystemProxy": remote.Operator, "session.delay": remote.Operator, "session.mode": remote.Operator,
	"session.unpin": remote.Operator, "session.closeConnection": remote.Operator, "profile.refresh": remote.Operator, "selection.set": remote.Operator, "selection.exit": remote.Operator,

	"profile.import": remote.Admin, "profile.update": remote.Admin, "profile.delete": remote.Admin, "profile.migrateRelay": remote.Admin,
	"compile.preview": remote.Admin, "settings.set": remote.Admin, "node.update": remote.Admin, "node.tryXray": remote.Admin, "node.place": remote.Admin,
	"override.upsert": remote.Admin, "override.delete": remote.Admin, "borrow.set": remote.Admin,
	"webdav.test":     remote.Admin,
	"webdav.list":     remote.Admin,
	"webdav.upload":   remote.Admin,
	"webdav.restore":  remote.Admin,
	"update.check":    remote.Admin,
	"update.download": remote.Admin,
	"backup.export":   remote.Admin, "backup.import": remote.Admin, "session.set_privileged": remote.Admin,
	"library.ensure": remote.Admin, "library.import": remote.Admin, "library.pick": remote.Admin,
	"library.unpick": remote.Admin, "library.reorder": remote.Admin, "library.node": remote.Admin,
	// These return or change secrets.
	"profile.source": remote.Admin,
	"node.detail":    remote.Admin, "node.archive": remote.Admin, "node.delete": remote.Admin, "node.export": remote.Admin,
}

// routeOperations names the operation of each remotely reachable route.
// A route missing here is refused remotely.
var routeOperations = map[string]string{
	"GET /v1/proxifier-rules":         "proxifierRule.list",
	"POST /v1/proxifier-rules/upsert": "proxifierRule.upsert",
	"POST /v1/proxifier-rules/delete": "proxifierRule.delete",
	"PUT /v1/proxifier-rules/order":   "proxifierRule.reorder",
	"GET /v1/rules":                   "rule.list",
	"POST /v1/rules/upsert":           "rule.upsert",
	"POST /v1/rules/delete":           "rule.delete",
	"PUT /v1/rules/order":             "rule.reorder",
	"GET /v1/additions":               "addition.list",
	"POST /v1/additions/add":          "addition.add",
	"POST /v1/additions/delete":       "addition.delete",
	"GET /v1/compile/raw":             "compile.raw",
	"POST /v1/diagnostics/export":     "diagnostics.export",
	"GET /v1/geodata/status":          "geodata.status",
	"POST /v1/geodata/update":         "geodata.update",
	"GET /v1/system/versions":         "system.versions",
	"GET /v1/session/logs":            "session.logs",
	"GET /v1/dns_guard/status":        "dns_guard.status",
	"GET /v1/nodes/location":          "node.location",
	"POST /v1/nodes/location":         "node.location",
	"GET /v1/apps/scan":               "apps.scan",

	"GET /v1/hello":                           "hello",
	"GET /v1/profiles":                        "profile.list",
	"GET /v1/profiles/detail":                 "profile.detail",
	"POST /v1/profiles/import":                "profile.import",
	"POST /v1/profiles/refresh":               "profile.refresh",
	"POST /v1/profiles/source":                "profile.source",
	"POST /v1/profiles/update":                "profile.update",
	"POST /v1/profiles/delete":                "profile.delete",
	"POST /v1/profiles/migrate-relay/preview": "profile.migrateRelay",
	"POST /v1/profiles/migrate-relay/save":    "profile.migrateRelay",
	"POST /v1/compile/preview":                "compile.preview",
	"GET /v1/settings":                        "settings.get",
	"PUT /v1/settings":                        "settings.set",
	"GET /v1/settings/dns":                    "settings.dns",
	"GET /v1/session/inspect":                 "session.inspect",
	"GET /v1/session/watch":                   "session.watch",
	"POST /v1/session/result":                 "session.result",
	"POST /v1/session/submit":                 "session.submit",
	"GET /v1/session/proxies":                 "session.proxies",
	"POST /v1/session/delay":                  "session.delay",
	"GET /v1/session/connections":             "session.connections",
	"DELETE /v1/session/connections":          "session.closeConnection",
	"GET /v1/session/traffic":                 "session.traffic",
	"POST /v1/session/mode":                   "session.mode",
	"GET /v1/session/rules":                   "session.rules",
	"POST /v1/session/dns/query":              "session.dnsQuery",
	"POST /v1/nodes/update":                   "node.update",
	"POST /v1/nodes/try-xray":                 "node.tryXray",
	"POST /v1/nodes/place":                    "node.place",
	"POST /v1/selections/set":                 "selection.set",
	"POST /v1/selections/exit":                "selection.exit",
	"POST /v1/overrides/upsert":               "override.upsert",
	"POST /v1/overrides/delete":               "override.delete",
	"POST /v1/borrow/set":                     "borrow.set",
	"POST /v1/webdav/test":                    "webdav.test",
	"POST /v1/webdav/list":                    "webdav.list",
	"POST /v1/webdav/upload":                  "webdav.upload",
	"POST /v1/webdav/restore":                 "webdav.restore",
	"POST /v1/update/check":                   "update.check",
	"POST /v1/update/download":                "update.download",
	"POST /v1/backup/export":                  "backup.export",
	"POST /v1/backup/import":                  "backup.import",
	"POST /v1/library/ensure":                 "library.ensure",
	"POST /v1/library/import":                 "library.import",
	"POST /v1/library/picks":                  "library.pick",
	"PUT /v1/library/picks/order":             "library.reorder",
	"POST /v1/library/node":                   "library.node",
	"POST /v1/nodes/detail":                   "node.detail",
	"POST /v1/nodes/archive":                  "node.archive",
	"POST /v1/nodes/delete":                   "node.delete",
	"POST /v1/nodes/export":                   "node.export",
}

type callerKey struct{}

// callerRole is the remote caller's role; empty on the local listener.
func callerRole(ctx context.Context) remote.Role {
	role, _ := ctx.Value(callerKey{}).(remote.Role)
	return role
}

// EnableRemoteAdmin serves the token management routes on the local listener
// only: GET /v1/remote/status, GET and POST /v1/remote/tokens and
// DELETE /v1/remote/tokens/{id}. status is fixed at start; a zero status
// means remote control is off. Call before serving.
func (s *Server) EnableRemoteAdmin(tokens *remote.Tokens, status remote.Status) {
	if status.Name == "" {
		status.Name, _ = os.Hostname()
	}
	s.remoteTokens = tokens
	s.routes["/v1/remote/status"] = route{http.MethodGet, func(w http.ResponseWriter, _ *http.Request) {
		current := status
		current.TokenCount = tokens.Count()
		respond(w, http.StatusOK, current)
	}}
	s.routes["/v1/remote/tokens"] = route{"", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			respond(w, http.StatusOK, struct {
				Tokens []remote.TokenInfo `json:"tokens"`
			}{tokens.List()})
		case http.MethodPost:
			if !status.Enabled {
				fail(w, http.StatusConflict, "RemoteDisabled", "remote control is not enabled")
				return
			}
			var req wire.RemoteTokenRequest
			if !readJSON(w, r, &req, maxJSON) {
				return
			}
			info, token, err := tokens.Issue(req.Name, remote.Role(req.Role), time.Now())
			switch {
			case errors.Is(err, remote.ErrInvalidName), errors.Is(err, remote.ErrInvalidRole):
				fail(w, http.StatusBadRequest, "InvalidRequest", err.Error())
			case errors.Is(err, remote.ErrTooMany):
				fail(w, http.StatusConflict, "TooManyTokens", err.Error())
			case err != nil:
				fail(w, http.StatusInternalServerError, "Internal", "could not save the remote token")
			default:
				respond(w, http.StatusCreated, struct {
					remote.TokenInfo
					Token      string `json:"token"`
					CertSHA256 string `json:"certSha256"`
					Listen     string `json:"listen"`
					DeviceName string `json:"deviceName"`
				}{info, token, status.CertSHA256, status.Listen, status.Name})
			}
		default:
			w.Header().Set("Allow", "GET, POST")
			fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "HTTP method is not supported by this route")
		}
	}}
}

func (s *Server) revokeRemoteToken(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodDelete {
		w.Header().Set("Allow", http.MethodDelete)
		fail(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "HTTP method is not supported by this route")
		return
	}
	found, err := s.remoteTokens.Revoke(id)
	switch {
	case err != nil:
		fail(w, http.StatusInternalServerError, "Internal", "could not save the remote tokens")
	case !found:
		fail(w, http.StatusNotFound, "NotFound", "no remote token has this ID")
	default:
		respond(w, http.StatusOK, struct {
			Revoked bool `json:"revoked"`
		}{true})
	}
}

// RemoteHandler serves the product API to remote clients over the TLS
// listener: no browser requests, a role token on every request, failed
// logins bounded per peer, and each route limited to the roles that may use
// it. Shutdown and token management are never served.
func (s *Server) RemoteHandler(tokens *remote.Tokens, limiter *remote.Limiter) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Header.Get("Origin") != "" {
			fail(w, http.StatusForbidden, "Forbidden", "browser requests are not accepted")
			return
		}
		peer := r.RemoteAddr
		if addr, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
			peer = addr.Addr().Unmap().String()
		}
		now := time.Now()
		if wait := limiter.Blocked(peer, now); wait > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
			fail(w, http.StatusTooManyRequests, "TooManyRequests", "too many failed logins; try again later")
			return
		}
		value, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		info, valid := tokens.Authenticate(value)
		if !ok || !valid {
			limiter.Fail(peer, now)
			w.Header().Set("WWW-Authenticate", "Bearer")
			fail(w, http.StatusUnauthorized, "Unauthorized", "a valid remote token is required")
			return
		}
		limiter.Succeed(peer)
		operation, ok := remoteOperation(w, r)
		if !ok {
			return
		}
		if operation == "" {
			fail(w, http.StatusForbidden, "Forbidden", "this operation is not available remotely")
			return
		}
		if required, known := operationRoles[operation]; operation != "hello" && (!known || !info.Role.Allows(required)) {
			fail(w, http.StatusForbidden, "Forbidden", "the "+string(info.Role)+" role may not use "+operation)
			return
		}
		s.dispatch(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, info.Role)))
	})
}

// remoteOperation names r's operation, "" when it is not served remotely.
// A session submission is named by its command, read from a bounded copy of
// the body that is then handed on unchanged.
func remoteOperation(w http.ResponseWriter, r *http.Request) (string, bool) {
	path := r.URL.Path
	if r.Method == http.MethodDelete && strings.HasPrefix(path, "/v1/session/connections/") {
		return "session.closeConnection", true
	}
	if r.Method == http.MethodDelete && strings.HasPrefix(path, libraryPicksPath) {
		return "library.unpick", true
	}
	operation := routeOperations[r.Method+" "+path]
	if operation != "session.submit" {
		return operation, true
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxJSON))
	if err != nil {
		fail(w, http.StatusRequestEntityTooLarge, "TooLarge", "request exceeds size limit")
		return "", false
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	var input struct {
		Command string `json:"command"`
		Payload struct {
			Privileged *session.PrivilegedChoice `json:"privileged"`
		} `json:"payload"`
	}
	if json.Unmarshal(body, &input) == nil {
		privileged := input.Payload.Privileged
		switch input.Command {
		case "set_privileged":
			return "session.set_privileged", true
		case "start", "switch":
			// Starting with a privileged takeover is the same grant as
			// set_privileged, not an operator's connect.
			if privileged != nil && privileged.Mode != session.PrivilegedOff {
				return "session.set_privileged", true
			}
		case "setSystemProxy":
			return "session.setSystemProxy", true
		case "unpin":
			return "session.unpin", true
		case "repairSystemProxy":
			return "session.repairSystemProxy", true
		}
	}
	return operation, true
}

// remoteOperations filters ops to what role may use remotely.
func remoteOperations(ops []string, role remote.Role) []string {
	out := []string{}
	for _, op := range ops {
		if required, ok := operationRoles[op]; ok && role.Allows(required) {
			out = append(out, op)
		}
	}
	return out
}
