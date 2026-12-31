# OpenWrt UDP health contract

This feature is compiled with `mimox_openwrt`. The scheduler starts with mimoxd
and joins the daemon shutdown group. Ordinary groups never opt in by name in
a subscription. An administrator must save an enabled, profile-scoped
`yaml_merge` override named `UDP-DNS · <group>`. The LuCI form writes a JSON
object (also YAML) with a single appended select group, its members, interval
in seconds, tolerance in milliseconds, a resolver URL and a UDP rule. The
fragment selects moving, latest, priority or flow. The resolver is restricted to
the four literals listed in the form. Disabling or changing an override takes
effect on the next deployment. Up to four groups can be active per profile. Each group uses its own
members, probe endpoints, resolver, history, interval and selection strategy.
One default flow group owns the TCX attachment and publishes one lease.
Up to three additional groups may each own one distinct protocol and family
(flow-tcp4, flow-tcp6, flow-udp4 or flow-udp6). They need the same interval
as the default group and support up to eight distinct nodes across the
combined listener pool. The default group's order comes first. Extra
nodes are appended in group order. A lane probes only its assigned family
and transport, then replaces the corresponding 64 buckets before publication.
If no lane member is healthy that lane falls back to ordinary policy.
Flow preferences on local processes can further narrow these weights.
Ordinary moving, latest and priority groups use ordinary
coordinator selection and require matching rules to receive traffic. The
panel shows the primary report and the additional reports in Additional.
A deployment change discards all previous samples. Due groups share one
inspection until a selection command invalidates that snapshot.

Preparation checks the effective group and concrete members, reserves paired
loopback ports, generates per-deployment SOCKS credentials and persists the
private bindings with the deployment receipt. The ordinary engine lifetime
owns all probe listeners. Each probe closes its TCP association and UDP socket
on completion or timeout (2.5 seconds maximum). A probe sends an A query for
example.com through one candidate. It accepts a matching, non-truncated DNS
response with the echoed question and an initial IPv4 answer. CNAME-first
answers and non-standard proxy replies count as failures. No system resolver
or TCP fallback is used. The probe is specific to DNS reachability through an
resolver endpoint. The A question is the same on both address families. It cannot establish reachability of every UDP service.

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

Flow scheduling requires helper protocol 6. Install the matching daemon
and helper together. Earlier flow protocols cannot represent the four
independent schedules. Ordinary and non-flow advanced capture keep their
existing protocol numbers. For each transport the first 64 slots apply
to IPv4 and the second 64 apply to IPv6. No weights cross families.
The local report adds Resolver6 and per-member TCP6, UDP6, TCP6Share and
UDP6Share. The paired resolver uses the same provider as IPv4. IPv6
probing is enabled for an IPv6 flow gateway. This measures reachability
of a literal IPv6 destination through the node, regardless of the
underlying address family used to establish the proxy connection.

No device index, executable path, arbitrary rule text or bytecode is
accepted from a caller. Every publication rechecks deployment and gateway
ownership. The helper resolves up to eight interfaces through netifd
(default lan) or directly by explicit @device on each lease. A down or
unresolved interface releases the complete link set. Loopback and mx-tun
are reserved. Binding a bridge and its member ports together is redundant.
Binding is retried at the next
publication. An interface list selects scheduling, not the ordinary
gateway's subnet capture. Keep WAN-facing devices out of the LAN scope.

Native assignment is opt-in. The helper creates a private LPM trie from
the normalized LAN prefixes, bypass destinations, client exceptions, MAC
and TCP/UDP port policies. The TCX classifier checks that scope, performs
a forwarding lookup and assigns a transparent socket without replacing
the destination tuple. A missing route or socket uses normal TPROXY.
Device ACLs, management, DNS, firewall and policy routing still apply.
A kernel without the native helpers can use TCX hints. Forward is native
or tcx for the two paths, and empty without a current publication or on
legacy protocol 3. Native reports a loaded program, not per-packet success.

Optional local process selection uses cgroup v2 socket creation, with
exact Linux comm names, up to 15 ASCII bytes each. The name belongs to
the creating task and may differ from a program's file name. The output
chain excludes already marked traffic, the packaged service UID, local
destinations, port 53, reserved management TCP response ports and the
configured exclusions. Eligible packets return via lo to a TCX link.
The creator tag does not apply retroactively. It is a routing preference,
never an authorization mechanism. Clients behind a router expose no
process identity. An unavailable cgroup hook disables the requested link
set rather than silently claiming local classification.

Each process may have a distinct preferred subset written by the LuCI
checkboxes. For example curl=13 prefers group slots 1 and 3. Positions
refer to the ordered flow group, not stable node IDs. Check preferences
after reordering. Each pool resamples the corresponding 64 weighted
buckets independently. If no preferred member is available, it uses the
healthy pool for that transport and family. This is not a strict pin.
Only new flows are affected by weight updates.

The scope trie applies to both native and scoped hint programs. Negative
decisions for LAN flows retain ordinary kernel forwarding with no socket
assignment or proxy mark. The nft filters independently enforce bypass.
Never redirect directly to an egress device around fw4. DNS capture and
ordinary gateway exclusions retain their own semantics. The anonymous
LRU belongs to an immutable scope. Its key also includes source MAC when
filtered and the local creator policy index. Scope replacement closes
the old link set. A direct decision here covers explicit gateway filters,
not arbitrary subscription rules evaluated inside the proxy engine.

Reserved priorities are 4d58:1 through 4d58:8 for hints, 4d59:1 through 4d59:10 (hex) for local
socket selection and 4d5a:1 through 4d5a:8 for assigned sockets. Do not
combine with conflicting QoS handles. IPv4 fragments, IPv6 extension
headers and unparsed L2 encapsulation use ordinary rules. The 16,384-entry
LRU includes ingress ifindex and keeps five-tuples for about 180 idle seconds (one second timestamp granularity).
Eviction, lease expiry, topology changes and restarts end affinity.
Existing flows are not migrated. Anonymous map and link descriptors
close on release or process exit. New assignments stop on expiry. A publication lasts three probe
intervals plus ten seconds, capped at 120 seconds. The read API reports
ValidUntil in Unix seconds. Packet checks use a monotonic clock.

## Observation cost under load

For the current deployment the helper reads the receipt and checks the
static firewall table. Linux checks the live nftables generation and the
continuous kernel notification subscription. Without a subscription,
reuse at the same generation is limited to 30 seconds. Across generations
the helper can reuse only a previously verified table whose complete
kernel snapshot still matches, including handles, chains, ordered rules,
sets, elements, objects and flow tables. A fresh subscription and two
generation reads bracket this check. A change, malformed dump, unsupported
operation or timeout falls back to nft. Mutation paths still use full
ownership validation. No caller can supply Netlink requests or snapshots.
Policy observations batch the two fixed ip-full queries per family, with
separate commands on unsupported systems. Interface indices remain live.

When child fd inspection requires privileges, the response contains only
TCP LISTEN inodes for the authenticated UID held by same-UID direct
children. The observer examines at most 8192 descriptors per child and
returns at most 2048 listeners. Established connections and UDP sockets
do not count toward the reply limit. Ownership still requires an inode
match in the engine's TCP table.

## Native TCP, UDP and DNS bypass

Reserve 4d5c:1 through 4d5c:8 for cached TCP handoffs. Only cache a
successful SYN assignment. The nftables established check gates reuse.
Native UDP builds a listener tuple from the client endpoint. Every
datagram still needs routing validation for LAN traffic and socket
delivery. An assigned packet skips the TCP retry and DNS pin rules. Reserve 4d5b:1 for direct traffic.

Configure up to 128 dedicated host=address pins and 128 exact:, suffix:
keyword:, wildcard:*.example.org or glob:edge-??.cdn*.example.org matchers, optionally prefixed with ! for exclusion. Exclusions
win. Use only addresses dedicated to the allowed service. All names on
a permitted address share its forwarding decision. The daemon checks
the local DNS answer before publishing a short-lived permission. A wildcard
requires at least one subdomain. In a glob each ? matches one character
and * matches zero or more characters within a single label.
Multiple addresses and up to eight connected, possibly reordered
CNAMEs in one reply are accepted, but only an exact preconfigured address
is eligible. A denied alias invalidates the chain. Use the lowest TTL
across the answer set, capped at 120 seconds. The LRU holds a pin index,
never a cached permission. The deadline is checked on every packet.
InspectMS, ProbeMS and PublishMS separate coordinator checks, health
measurements and publication (including DNS and helper validation). Ambiguous
answers, DNS failure or expiry cannot authorize new bypass entries. A
previous permission may last until refresh or expiry. The helper checks
scope and nftables independently restricts destinations. DNS and policy
compilation run in userspace. Data packets stay in the kernel on a hit.
This does not bypass firewall4 or replace NAT.

## Native listener and firewall scope

The OpenWrt helper can populate an anonymous UDP SOCKMAP on attachment.
It only considers same-user direct children of the authenticated non-root
peer. pidfd_getfd and getsockopt verify the socket, protocol, loopback
binding, port 19880 through 19887, UID and transparency. The temporary
duplicates close after binding. No process ID, map or descriptor arrives
in a request. Unsupported kernels, lookup misses and failed assignments
keep the existing lookup and TPROXY paths. Priority 4d5e:1 through 4d5e:8
identifies successful UDP map delivery. Every packet still needs a live
policy, routing checks for LAN traffic, socket delivery and firewall checks.

Native LAN SYNs use the administrator's normal firewall4 policy and SYN
limit. The gateway installs no firewall4 includes. TUN needs administrator
policy for mx-tun forwarding and return traffic. The startup checks expect
the forward comment "MimoX LAN to TUN" and input comment "MimoX TUN local TCP".
Upgrade from the retired SYN include requests a firewall4 reload once.

Rules added with the nft command are lost on the next firewall4 reload. LAN
traffic to TUN then stops while the session still reads Active. Keep the
rules in files that firewall4 includes on every load. Replace br-lan with
the LAN device, then run "fw4 check" and "/etc/init.d/firewall reload".

/usr/share/nftables.d/chain-pre/forward/90-mimox-tun.nft:

    iifname "br-lan" oifname "mx-tun" accept comment "MimoX LAN to TUN"
    iifname "mx-tun" oifname "br-lan" accept comment "MimoX TUN to LAN"

/usr/share/nftables.d/chain-pre/input/90-mimox-tun.nft:

    iifname "mx-tun" meta l4proto tcp accept comment "MimoX TUN local TCP"

The startup check reads only the fw4 "forward" and "input" chains. A UCI
zone rule with the same name lands in another chain and is not recognized.
List both files in /etc/sysupgrade.conf to keep them across an upgrade.

Use tree:edge-??.**.example.org for a recursive label pattern. Only a
standalone ** label matches zero or more full labels. The earlier glob
matcher remains single-label. Prefix either with ! to exclude matches
including CNAME targets. This never expands the dedicated IP list.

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

### r20 observation and socket delivery

IPv4 and IPv6 rule, route and link changes invalidate the helper's verified
policy snapshot. The subscription precedes readback. Any unread message,
overflow, unavailable subscription or changed policy forces full ip readback.
Every 30 seconds, compare fresh kernel rule and route dumps against the
verified baseline. Unavailable or interrupted dumps, changes and timeouts
require the original ip-full inspection. Every mutation still performs full ownership checks. This
does not change the 10-second health interval or lease calculation.

Transparent TCP listeners occupy indices 16 through 31 of the optional
socket map, after UDP indices 0 through 15. TCP first checks for an existing
socket and keeps the ordinary tuple lookup on map miss or assignment failure.
Only the helper obtains socket references from an authenticated child.
Extended DNS lists (over 32 entries) require helper protocol 7. The
privileged helper validates the explicit address set and all exclusions.
Only the per-packet decision runs in the kernel. DNS and pattern matching
remain in userspace. Domain validation allows at most 16 simultaneous queries.
