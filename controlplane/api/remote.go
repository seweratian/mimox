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
	s.routes["GET /v1/remote/status"] = route{serve: func(w http.ResponseWriter, _ *http.Request) {
		current := status
		current.TokenCount = tokens.Count()
		respond(w, http.StatusOK, current)
	}}
	s.routes["GET /v1/remote/tokens"] = route{serve: func(w http.ResponseWriter, _ *http.Request) {
		respond(w, http.StatusOK, struct {
			Tokens []remote.TokenInfo `json:"tokens"`
		}{tokens.List()})
	}}
	s.routes["POST /v1/remote/tokens"] = route{serve: func(w http.ResponseWriter, r *http.Request) {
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
	}}
	s.routes["DELETE /v1/remote/tokens/"] = route{serve: func(w http.ResponseWriter, r *http.Request) {
		found, err := tokens.Revoke(lastSegment(r))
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
	}}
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
		found, ok := s.find(r)
		if !ok || found.role == "" {
			fail(w, http.StatusForbidden, "Forbidden", "this operation is not available remotely")
			return
		}
		operation, least := found.operation, found.role
		if operation == submitOperation {
			command, ok := submittedCommand(w, r)
			if !ok {
				return
			}
			if role, listed := routelessRoles[command]; listed {
				operation, least = command, role
			}
		}
		if !info.Role.Allows(least) {
			fail(w, http.StatusForbidden, "Forbidden", "the "+string(info.Role)+" role may not use "+operation)
			return
		}
		s.dispatch(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, info.Role)))
	})
}

// submittedCommand names the operation of the session command in r, read
// from a bounded copy of the body that is then handed on unchanged. It
// answers the request itself, and returns false, when it cannot.
func submittedCommand(w http.ResponseWriter, r *http.Request) (string, bool) {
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
	if json.Unmarshal(body, &input) != nil {
		return submitOperation, true
	}
	// Starting with a privileged takeover is the same grant as
	// set_privileged, not an operator's connect.
	if p := input.Payload.Privileged; p != nil && p.Mode != session.PrivilegedOff && (input.Command == "start" || input.Command == "switch") {
		return "session.set_privileged", true
	}
	return "session." + input.Command, true
}
