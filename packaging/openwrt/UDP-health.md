# OpenWrt UDP health contract

This feature is compiled with `mimox_openwrt`. The scheduler starts with mimoxd
and joins the daemon shutdown group. Ordinary groups never opt in by name in
a subscription. An administrator must save an enabled, profile-scoped
`yaml_merge` override named `UDP-DNS · <group>`. The LuCI form writes a JSON
object (also YAML) with a single appended select group, its members, interval
in seconds, tolerance in milliseconds, a resolver URL and a UDP rule. The
fragment selects moving, latest or priority. The resolver is restricted to
the four literals listed in the form. Disabling or changing an override takes
effect on the next deployment. Only one probe group may be active per profile.

Preparation checks the effective group and concrete members, reserves paired
loopback ports, generates per-deployment SOCKS credentials and persists the
private bindings with the deployment receipt. The ordinary engine lifetime
owns all probe listeners. Each probe closes its TCP association and UDP socket
on completion or timeout (2.5 seconds maximum). A probe sends an A query for
example.com through one candidate. It accepts a matching, non-truncated DNS
response with the echoed question and an initial IPv4 answer. CNAME-first
answers and non-standard proxy replies count as failures. No system resolver
or TCP fallback is used. The probe is specific to DNS reachability through an
IPv4 endpoint. It cannot establish reachability of every UDP service.

Selection is a recommendation until the session coordinator accepts a select
request with the inspected generation and catalog epoch. Manual edits and
profile switches can supersede a recommendation. A rejected request does not
directly modify the engine. Existing flows are not closed. New decisions use
the current deployment. If no answer succeeds, selection stays unchanged.

## Local read API

`GET /v1/session/udp-health` is local-only, authenticated, idempotent and
non-mutating. Remote capability handlers do not grant access. The bridge is
`mimoxctl panel udp-health`, exposed as `mimox.udp_health` under the same
read permission as group details. Cancellation of a read neither starts nor
stops any probe. Standard daemon authentication and transport errors apply.
The response is not cached. A missing sample has an empty Group and null
Samples. An old daemon need not expose this endpoint.

| Field | Meaning |
|---|---|
| Group, Resolver | Active probe group and configured IPv4 DNS address |
| Time | Unix seconds of the latest completed round |
| Current, Preferred | Choice before that round and its recommendation |
| Samples | Ordered Node, RTT, Average, Failures, Successes records |

RTT and Average are milliseconds. Zero RTT means no valid reply. Average
may retain the last success through misses. Counters are consecutive rounds.
No password, control token or local listener address is returned. Use the
ordinary session inspection snapshot for the actual confirmed selection.

## Packaging

`python native.py INPUT OUTPUT 2` consumes the two verified manual tarballs
in INPUT. Use an empty OUTPUT directory. It produces IPKs and staging inputs
for signed APKs. In a private Linux build directory, run the generated build.sh
as root with APK pointing to apk-tools v3 with mkpkg enabled and KEY pointing
to a protected signing key. Keep the private key out of packages. Verify all
APKs against the matching public key before distributing. The native archive
builder is separate from the SDK Makefiles. The SDK remains a separate build
and verification path.
