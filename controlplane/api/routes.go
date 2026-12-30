package api

import (
	"net/http"
	"runtime"
	"slices"
	"strings"

	"github.com/seweratian/mimox/controlplane/adapter/remote"
	"github.com/seweratian/mimox/controlplane/session"
)

// route is one method and path of the API. operation is the name hello
// lists it under, empty for one it does not list; role is the least role
// that may use it on the remote listener, empty for never.
type route struct {
	operation string
	role      remote.Role
	serve     http.HandlerFunc
}

const (
	helloOperation    = "hello"
	submitOperation   = "session.submit"
	shutdownOperation = "daemon.shutdown"
)

// Optional local LuCI operations are linked only in the OpenWrt build.
var registerPanel func(*Server, map[string]route)

// routeTable is every route a server starts with, by "METHOD /path". A path
// that ends in "/" takes one more segment (see lastSegment). It is the only
// place that says who may use what remotely.
func (s *Server) routeTable() map[string]route {
	routes := map[string]route{
		"GET /v1/hello":           {helloOperation, remote.Readonly, s.hello},
		"GET /v1/system/versions": {"system.versions", remote.Readonly, s.versions},

		"GET /v1/profiles":                        {"profile.list", remote.Readonly, s.profiles},
		"GET /v1/profiles/detail":                 {"profile.detail", remote.Readonly, s.profileDetail},
		"POST /v1/profiles/import":                {"profile.import", remote.Admin, s.importProfile},
		"POST /v1/profiles/refresh":               {"profile.refresh", remote.Operator, s.refreshProfile},
		"POST /v1/profiles/source":                {"profile.source", remote.Admin, s.profileSource},
		"POST /v1/profiles/yaml":                  {"profile.yaml", remote.Admin, s.profileYAML},
		"POST /v1/profiles/yaml/save":             {"profile.yaml", remote.Admin, s.saveProfileYAML},
		"POST /v1/profiles/update":                {"profile.update", remote.Admin, s.updateProfile},
		"POST /v1/profiles/delete":                {"profile.delete", remote.Admin, s.deleteProfile},
		"POST /v1/profiles/migrate-relay/preview": {"profile.migrateRelay", remote.Admin, s.previewRelayMigration},
		"POST /v1/profiles/migrate-relay/save":    {"profile.migrateRelay", remote.Admin, s.saveRelayMigration},
		"POST /v1/compile/preview":                {"compile.preview", remote.Admin, s.preview},
		"GET /v1/compile/raw":                     {"compile.raw", remote.Admin, s.rawConfig},

		// Node routes return or change node secrets.
		"POST /v1/nodes/detail":   {"node.detail", remote.Admin, s.nodeDetail},
		"POST /v1/nodes/update":   {"node.update", remote.Admin, s.updateNode},
		"POST /v1/nodes/archive":  {"node.archive", remote.Admin, s.archiveNode},
		"POST /v1/nodes/delete":   {"node.delete", remote.Admin, s.deleteNode},
		"POST /v1/nodes/cleanup":  {"node.cleanup", remote.Admin, s.cleanUpNodes},
		"POST /v1/nodes/export":   {"node.export", remote.Admin, s.exportNode},
		"POST /v1/nodes/try-xray": {"node.tryXray", remote.Admin, s.tryXray},
		"POST /v1/nodes/place":    {"node.place", remote.Admin, s.setNodePlace},
		"GET /v1/nodes/location":  {"node.location", remote.Admin, s.nodeLocationsList},
		"POST /v1/nodes/location": {"node.location", remote.Admin, s.locateNode},

		"POST /v1/library/ensure":        {"library.ensure", remote.Admin, s.ensureLibrary},
		"POST /v1/library/import":        {"library.import", remote.Admin, s.importOwnNodes},
		"POST /v1/library/preview":       {"library.preview", remote.Admin, s.previewOwnNodes},
		"POST /v1/library/node":          {"library.node", remote.Admin, s.createOwnNode},
		"POST /v1/library/provider-node": {"library.copyProviderNode", remote.Admin, s.copyProviderNode},
		"POST /v1/library/picks":         {"library.pick", remote.Admin, s.addLibraryPick},
		"DELETE /v1/library/picks/":      {"library.unpick", remote.Admin, s.removeLibraryPick},
		"PUT /v1/library/picks/order":    {"library.reorder", remote.Admin, s.reorderLibraryPicks},

		"POST /v1/selections/set":   {"selection.set", remote.Operator, s.setSelection},
		"POST /v1/selections/exit":  {"selection.exit", remote.Operator, s.setExit},
		"POST /v1/overrides/upsert": {"override.upsert", remote.Admin, s.upsertOverride},
		"POST /v1/overrides/test":   {"override.test", remote.Admin, s.testOverride},
		"POST /v1/overrides/delete": {"override.delete", remote.Admin, s.deleteOverride},
		"POST /v1/borrow/set":       {"borrow.set", remote.Admin, s.setBorrow},

		"GET /v1/rules":                   {"rule.list", remote.Readonly, s.userRules},
		"POST /v1/rules/upsert":           {"rule.upsert", remote.Admin, s.saveUserRule},
		"POST /v1/rules/delete":           {"rule.delete", remote.Admin, s.deleteItem(s.store.DeleteUserRule)},
		"PUT /v1/rules/order":             {"rule.reorder", remote.Admin, s.orderUserRules},
		"GET /v1/additions":               {"addition.list", remote.Readonly, s.additions},
		"POST /v1/additions/add":          {"addition.add", remote.Admin, s.addAddition},
		"POST /v1/additions/delete":       {"addition.delete", remote.Admin, s.deleteItem(s.store.DeleteGroupAddition)},
		"GET /v1/proxifier-rules":         {"proxifierRule.list", remote.Operator, s.processRules},
		"POST /v1/proxifier-rules/upsert": {"proxifierRule.upsert", remote.Admin, s.saveProcessRule},
		"POST /v1/proxifier-rules/delete": {"proxifierRule.delete", remote.Admin, s.deleteItem(s.store.DeleteProcessRule)},
		"PUT /v1/proxifier-rules/order":   {"proxifierRule.reorder", remote.Admin, s.orderProcessRules},
		// The programs on this machine are nobody else's to see.
		"GET /v1/apps/scan": {"apps.scan", "", s.scanApps},

		"GET /v1/settings":     {"settings.get", remote.Readonly, s.managedSettings},
		"PUT /v1/settings":     {"settings.set", remote.Admin, s.updateManagedSettings},
		"GET /v1/settings/dns": {"settings.dns", remote.Readonly, s.dnsSettings},

		"GET /v1/session/inspect":                {"session.inspect", remote.Readonly, s.inspect},
		"GET /v1/session/watch":                  {"session.watch", remote.Readonly, s.watch},
		"POST /v1/session/submit":                {submitOperation, remote.Operator, s.submit},
		"POST /v1/session/result":                {"session.result", remote.Readonly, s.result},
		"GET /v1/session/proxies":                {"session.proxies", remote.Readonly, s.proxies},
		"POST /v1/session/delay":                 {"session.delay", remote.Operator, s.delay},
		"GET /v1/session/connections":            {"session.connections", remote.Readonly, s.connections},
		"DELETE /v1/session/connections":         {"session.closeConnection", remote.Operator, s.closeConnections},
		"DELETE /v1/session/connections/":        {"session.closeConnection", remote.Operator, s.closeConnectionByID},
		"GET /v1/session/traffic":                {"session.traffic", remote.Readonly, s.traffic},
		"GET /v1/session/memory":                 {"session.memory", remote.Readonly, s.memory},
		"GET /v1/traffic/days":                   {"traffic.days", remote.Readonly, s.trafficDays},
		"POST /v1/session/mode":                  {"session.mode", remote.Operator, s.sessionMode},
		"GET /v1/session/rules":                  {"session.rules", remote.Readonly, s.sessionRules},
		"GET /v1/session/rule-providers":         {"session.ruleProviders", remote.Readonly, s.sessionRuleProviders},
		"POST /v1/session/rule-providers/update": {"session.updateRuleProvider", remote.Operator, s.updateRuleProvider},
		"POST /v1/session/dns/query":             {"session.dnsQuery", remote.Operator, s.sessionDNSQuery},
		"GET /v1/session/logs":                   {"session.logs", remote.Admin, s.sessionLogs},

		"GET /v1/geodata/status":      {"geodata.status", remote.Readonly, s.geoStatus},
		"POST /v1/geodata/update":     {"geodata.update", remote.Admin, s.geoUpdate},
		"GET /v1/dns_guard/status":    {"dns_guard.status", remote.Admin, s.dnsGuard},
		"POST /v1/diagnostics/export": {"diagnostics.export", remote.Admin, s.exportDiagnostics},
		"POST /v1/update/check":       {"update.check", remote.Admin, s.updateCheck},
		"POST /v1/update/download":    {"update.download", remote.Admin, s.updateDownload},
		"POST /v1/backup/export":      {"backup.export", remote.Admin, s.exportBackup},
		"POST /v1/backup/import":      {"backup.import", remote.Admin, s.importBackup},
		"POST /v1/webdav/test":        {"webdav.test", remote.Admin, s.webdavTest},
		"POST /v1/webdav/list":        {"webdav.list", remote.Admin, s.webdavList},
		"POST /v1/webdav/upload":      {"webdav.upload", remote.Admin, s.webdavUpload},
		"POST /v1/webdav/restore":     {"webdav.restore", remote.Admin, s.webdavRestore},
	}
	if registerPanel != nil {
		registerPanel(s, routes)
	}
	return routes
}

// transferOperations move a file whose time depends on the network. They
// have no limit as a whole: a connection that stalls ends them (idleConn).
var transferOperations = map[string]bool{
	"geodata.update":  true,
	"update.download": true,
	"webdav.upload":   true,
	"webdav.restore":  true,
}

// routelessRoles is the least remote role of each operation that has no
// route of its own: a session command, or a part of another route's request.
var routelessRoles = map[string]remote.Role{
	"session.set_privileged":    remote.Admin,
	"session.setSystemProxy":    remote.Operator,
	"session.repairSystemProxy": remote.Operator,
	"session.unpin":             remote.Operator,
	"session.offlineDelay":      remote.Admin,
	"settings.routingMark":      remote.Admin,
}

// find returns the route of r.
func (s *Server) find(r *http.Request) (route, bool) {
	if found, ok := s.routes[r.Method+" "+r.URL.Path]; ok {
		return found, true
	}
	path := r.URL.EscapedPath()
	found, ok := s.routes[r.Method+" "+strings.TrimSuffix(path, lastSegment(r))]
	return found, ok
}

// lastSegment is the still escaped argument of a route that ends in "/".
func lastSegment(r *http.Request) string {
	path := r.URL.EscapedPath()
	return path[strings.LastIndexByte(path, '/')+1:]
}

// methodsOf lists the methods that r's path does have.
func (s *Server) methodsOf(r *http.Request) []string {
	var methods []string
	for key := range s.routes {
		method, _, _ := strings.Cut(key, " ")
		if _, ok := s.find(&http.Request{Method: method, URL: r.URL}); ok && !slices.Contains(methods, method) {
			methods = append(methods, method)
		}
	}
	slices.Sort(methods)
	return methods
}

// operations lists what this host offers and role may use; an empty role is
// the local caller, who may use everything.
func (s *Server) operations(capabilities session.Capabilities, role remote.Role) []string {
	out := []string{}
	add := func(operation string, least remote.Role) {
		if (role == "" || role.Allows(least)) && s.offers(operation, capabilities) {
			out = append(out, operation)
		}
	}
	for _, r := range s.routes {
		if r.operation != "" && r.operation != helloOperation {
			add(r.operation, r.role)
		}
	}
	for operation, least := range routelessRoles {
		add(operation, least)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// offers reports whether this host can carry out operation at all.
func (s *Server) offers(operation string, capabilities session.Capabilities) bool {
	switch operation {
	case "session.repairSystemProxy":
		return s.coordinator == nil || capabilities.CaptureSupported
	case "session.setSystemProxy":
		return s.coordinator == nil || capabilities.CaptureSupported && !s.coordinator.CaptureCoupled()
	case "session.set_privileged", "proxifierRule.list", "proxifierRule.upsert", "proxifierRule.delete", "proxifierRule.reorder":
		return s.coordinator == nil || capabilities.Privileged != nil
	case "session.unpin":
		return s.coordinator != nil
	case "session.offlineDelay":
		_, ok := s.runtime.(offlineProber)
		return ok
	case "settings.routingMark":
		return runtime.GOOS == "linux"
	case "apps.scan": // where process rules can run: not on a router
		return runtime.GOOS == "windows" || capabilities.Privileged != nil
	}
	return true
}
