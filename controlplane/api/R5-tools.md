# V3 tools protocol

Use `GET /v1/hello` for supported operations. All IDs, log cursors, file sizes and Unix millisecond timestamps are decimal strings. Requests with a JSON body use `application/json`. The following remote roles are minimums.

| Request | Operation | Role | Behavior |
| --- | --- | --- | --- |
| GET /v1/session/logs?after=0 | session.logs | admin | Start or renew an info-level subscription for 30 seconds. Poll `entries` using `next`. Clear the UI on `reset` or a changed `deploymentId`. Retry on `streamFailed`. |
| GET /v1/compile/raw?profileId=1 | compile.raw | admin | Returns `yaml`, `redacted` and `catalogEpoch`. Defaults to a structural preview. Explicit `redact=false` reveals credentials in the compiled preview. Never include it in feedback. |
| POST /v1/diagnostics/export | diagnostics.export | admin | Send `{}`. Returns ZIP bytes with one allowlisted JSON report. |
| GET /v1/geodata/status | geodata.status | readonly | Files, modification times, sizes, format check, SHA-256 and update state. |
| POST /v1/geodata/update | geodata.update | admin | Send `{}` for both files or `{"name":"GeoSite.dat"}` / `{"name":"geoip.metadb"}`. |
| GET /v1/system/versions | system.versions | readonly | `engines` are manifest targets. `installed` reports a verified tag, `missing` or `unverified`, or null on a host without binary inspection. `geodata` uses file hashes. |
| GET /v1/dns_guard/status | dns_guard.status | admin | Local preferences only. Append `?nodeId=1&probe=true` for an explicit system DNS and Google DoH comparison. |
| POST /v1/nodes/location | node.location | admin | Send `{"nodeId":"1"}` for local GeoIP. With explicit `allowDoh:true` a stored domain may be sent to Google DoH. Returns country and IP family, empty when unknown. |

The log buffer keeps at most 256 entries per deployment and 4096 bytes per message. Logs may contain browsing data. An inactive session returns 409. The diagnostics archive includes the last retained start or switch failure category, database validity and capture readiness. It omits logs, configuration, per-user strings, node addresses and credentials.

GeoData updates fetch only MetaCubeX release assets with their required SHA-256 sidecars. All requested files pass checks before publication. Each file uses a separate atomic replacement. Recheck status after an I/O failure. The running engine may require a restart to consume new data.

DNS guard returns `not_probed`, `not_applicable`, `consistent`, `different`, `inconclusive`, `system_failed`, `fake_ip` or `suspected_hijack`. A difference between public answers can result from CDN routing. Probes never change DNS settings. Ask before sending stored hostnames to a public resolver. Profile summaries and the node editor expose `ipFamily` as `v4` or `v6` for literals and omit it for unresolved domains.

GET and PUT /v1/settings support `delayTestUrl` (HTTP(S), no userinfo or fragment), `delayTimeoutMs` (1–15000) and `delayConcurrency` (1–64). Omit `url` and `timeoutMs` in POST /v1/session/delay to use saved values. Throttle callers to the configured concurrency and retry 429 `ProbeBusy`. Legacy timeouts over 15 seconds are capped to the engine adapter limit.
