# OpenWrt UDP health contract

This feature is compiled with `mimox_openwrt`. The scheduler starts with mimoxd
and joins the daemon shutdown group. Ordinary groups never opt in by name in
a subscription. An administrator must save an enabled, profile-scoped
`yaml_merge` override named `UDP-DNS · <group>`. The LuCI form writes a JSON
object (also YAML) with a single appended select group, its members, interval
in seconds, tolerance in milliseconds, a resolver URL and a UDP rule. The
fragment selects moving, latest, priority or flow. The resolver is restricted to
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

## TCX flow scheduling

The flow option requires two independent administrative choices. Set LAN-only
TCP and UDP TPROXY with flow enabled, and add a profile-scoped flow group
with a 10–60 second interval. LuCI prepends TCP and UDP rules for the normal
group. In rule mode the renderer adds IN-NAME rules for the per-node loopback
TPROXY listeners on ports 19880–19887. Global and direct modes retain their
normal precedence. No other engine process is started.

Each candidate gets independent TCP and UDP DNS measurements. Every healthy
member gets one bucket. Smooth weighted round robin assigns the remaining
buckets in proportion to 1/(20+RTT in ms). A failed transport has no buckets.
No healthy member means ordinary group routing for that transport. Flow
reports show TCP in ms, RTT for UDP, TCPShare and UDPShare out of 64. Flow
is active after a successful publication, fallback without an active gateway,
unavailable on a rejected update, and empty for ordinary groups. A successful
publication does not guarantee that a packet matches the gateway policy.

Protocol 3 sends only two bounded arrays and a lease for an applied deployment
to the authenticated helper. The helper checks its ownership receipt and owns
the TCX link on br-lan. The fixed classifier handles unmarked IPv4 and IPv6
TCP/UDP with no preexisting priority. Fragmented IPv4, extension headers and
unparsed encapsulations use ordinary rules. The classifier reserves priority
4d58:1 through 4d58:8. Avoid using these handles for other QoS rules.
The owned nft table enforces exclusions and removes the hints. A 16,384-entry
LRU tracks five-tuples with 180 seconds of idle retention. A reused tuple
can retain its slot. Eviction, lease expiry, link removal and gateway changes
end the affinity guarantee. Lease expiry after twice the probe interval
stops classification. Stopping capture releases the link and private maps.
Existing connections are not migrated. No daemon-supplied bytecode, raw nft
language or executable path is accepted by this protocol.

## SDK builds

Use a separate unpacked official SDK per target. Set MIMOX_SOURCE_DIR to
the absolute checkout, MIMOX_GO to the pinned Go executable and MIMOX_VENDOR
to the absolute output of go mod vendor -o DIR from controlplane. Run
bash "$MIMOX_SOURCE_DIR/packaging/openwrt/build-sdk.sh" from the SDK root.
The SDK compiles all three packages. APK builds use the private SDK key at
mkpkg time and verify the result with the public key. Protect the private key.
For regeneration of the checked-in classifier run sh bpf/build.sh from
controlplane/adapter/openwrt/flow with clang-18 and gofmt in PATH on Linux x86_64.

## Legacy manual packaging

`python native.py INPUT OUTPUT 2` consumes the two verified manual tarballs
in INPUT. Use an empty OUTPUT directory. It produces IPKs and staging inputs
for signed APKs. In a private Linux build directory, run the generated build.sh
as root with APK pointing to apk-tools v3 with mkpkg enabled and KEY pointing
to a protected signing key. Keep the private key out of packages. Verify all
APKs against the matching public key before distributing. The native archive
builder is separate from the SDK Makefiles. The SDK remains a separate build
and verification path.
