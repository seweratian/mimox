// SPDX-License-Identifier: GPL-3.0-only
// TCX assigns eligible flows to transparent sockets. The owned nft chain
// still enforces scope, destination exclusions, DNS and management bypass.
#include <linux/bpf.h>
#include <linux/pkt_cls.h>
#include <linux/if_ether.h>
#include <linux/ip.h>
#include <linux/ipv6.h>

struct key {
    __u32 addr[8];
    __u32 ports;
    __u32 protocol;
    __u32 ingress;
    __u8 mac[6];
    __u16 preference;
};
struct entry { __u64 seen; __u32 isn; __u8 slot; __u8 assigned; __u16 pin; };
struct policy {
    __u64 until;
    __u8 udp[128], tcp[128];
    __u32 filters;
    __u32 pad;
    __u8 apps[16][2][128];
    __u64 expires[128];
};
static void *(*lookup)(void *, void *) = (void *)BPF_FUNC_map_lookup_elem;
static long (*update)(void *, void *, void *, __u64) = (void *)BPF_FUNC_map_update_elem;
static __u64 (*now)(void) = (void *)BPF_FUNC_ktime_get_ns;
static __u32 (*hash)(struct __sk_buff *) = (void *)BPF_FUNC_get_hash_recalc;
// Replaced with verifier-checked BPF_PSEUDO_MAP_FD loads by the helper.
#define POLICY ((void *)0x4d58000100000001ULL)
#define FLOWS ((void *)0x4d58000200000002ULL)

// LPM keys begin with a class tag, so source and destination exceptions
// cannot shadow each other. The nft chain remains the final scope check.
#define SCOPE ((void *)0x4d58000400000004ULL)
struct rule { __u32 bits, tag; __u32 data[4]; };
static inline __attribute__((always_inline)) int eligible(struct __sk_buff *skb, struct key *k, __u32 flags, int ethernet)
{
    int v6 = k->protocol >= 256;
    struct rule q = { .bits = 160, .tag = 1 + v6 };
    __builtin_memcpy(q.data,k->addr,16);
    if (!lookup(SCOPE,&q)) return -1;
    q.tag += 2;
    if ((flags & 1) && lookup(SCOPE,&q)) return 0;
    q.tag += 2;
    if (v6) __builtin_memcpy(q.data,&k->addr[4],16);
    else q.data[0] = k->addr[1];
    if (lookup(SCOPE,&q)) return 0;
    if (flags & 6) {
        struct ethhdr *eth = (void *)(long)skb->data;
        if (!ethernet || (void *)(eth+1) > (void *)(long)skb->data_end)
            return 0;
        __builtin_memcpy(q.data,eth->h_source,6);
        q.tag = 7;
        if ((flags & 2) && lookup(SCOPE,&q)) return 0;
        q.tag = 8;
        if ((flags & 4) && !lookup(SCOPE,&q)) return 0;
    }
    int udp = (__u8)k->protocol == 17;
    q.data[0] = k->ports >> 16;
    q.tag = udp ? 11 : 9;
    if ((flags & (udp ? 32 : 8)) && lookup(SCOPE,&q)) return 0;
    q.tag++;
    if ((flags & (udp ? 64 : 16)) && !lookup(SCOPE,&q)) return 0;
    return 1;
}

static long (*fib)(void *, struct bpf_fib_lookup *, int, __u32) = (void *)BPF_FUNC_fib_lookup;
static struct bpf_sock *(*tcp_sock)(void *, struct bpf_sock_tuple *, __u32, __u64, __u64) = (void *)BPF_FUNC_sk_lookup_tcp;
static struct bpf_sock *(*udp_sock)(void *, struct bpf_sock_tuple *, __u32, __u64, __u64) = (void *)BPF_FUNC_sk_lookup_udp;
static long (*assign)(void *, struct bpf_sock *, __u64) = (void *)BPF_FUNC_sk_assign;
static long (*release)(struct bpf_sock *) = (void *)BPF_FUNC_sk_release;

static inline __attribute__((always_inline)) int routed(struct __sk_buff *skb, struct key *k)
{
    struct bpf_fib_lookup route = { .ifindex=skb->ifindex, .l4_protocol=k->protocol };
    if (k->ports >> 16 == __builtin_bswap16(53))
        return 0;
    if (k->protocol < 256) {
        route.family = 2;
        route.ipv4_src = k->addr[0]; route.ipv4_dst = k->addr[1];
    } else {
        #pragma unroll
        for (int i=0;i<4;i++) {
            route.ipv6_src[i] = k->addr[i]; route.ipv6_dst[i] = k->addr[i+4];
        }
        route.family = 10;
    }
    // Normal policy lookup. Never override local delivery, missing routes,
    // policy rejects or a route back to the input device.
    return fib(skb, &route, sizeof(route), BPF_FIB_LOOKUP_SKIP_NEIGH) == BPF_FIB_LKUP_RET_SUCCESS &&
        route.ifindex != skb->ifindex;
}

static inline __attribute__((always_inline)) int forward(struct __sk_buff *skb, struct key *k, __u32 slot, int cached)
{
    struct bpf_sock_tuple t = {};
    int v6 = k->protocol >= 256;
    __u8 proto = k->protocol;
    // UDP needs the client endpoint only. Build the listener tuple directly.
    if (proto == 17) {
        if (v6) {
            __builtin_memcpy(t.ipv6.saddr,k->addr,16);
            t.ipv6.sport = (__u16)k->ports;
        } else {
            t.ipv4.saddr = k->addr[0];
            t.ipv4.sport = (__u16)k->ports;
        }
    } else if (v6) {
        __builtin_memcpy(&t.ipv6, k->addr, 32);
        __builtin_memcpy(&t.ipv6.sport, &k->ports, 4);
    } else {
        __builtin_memcpy(&t.ipv4, k->addr, 8);
        __builtin_memcpy(&t.ipv4.sport, &k->ports, 4);
    }
    struct bpf_sock *sk = 0;
    if (proto == 6) {
        sk = v6 ? tcp_sock(skb,&t,36,BPF_F_CURRENT_NETNS,0) : tcp_sock(skb,&t,12,BPF_F_CURRENT_NETNS,0);
        if (sk) {
            // Do not redirect a pre-existing local listener.
            if (sk->state == 10) {release(sk); return 0;}
            long ok = assign(skb,sk,0);
            release(sk);
            return ok == 0;
        }
    }
    // Only after excluding an existing connection or local listener.
    // The helper verifies transparent TCP LISTEN sockets independently.
    if (cached && proto == 6) {
        __u32 index = 16 + (slot-1) + (v6 ? 8 : 0);
        struct bpf_sock *listener = lookup((void *)0x4d58000500000005ULL, &index);
        if (listener) {
            long rc = assign(skb,listener,0);
            release(listener);
            if (!rc) return 1;
        }
    }
    __u16 port = __builtin_bswap16((__u16)(19879 + slot));
    if (v6) {
        __builtin_memset(t.ipv6.daddr,0,16);
        t.ipv6.daddr[3] = __builtin_bswap32(1);
        t.ipv6.dport = port;
        sk = proto == 6 ? tcp_sock(skb,&t,36,BPF_F_CURRENT_NETNS,0) : udp_sock(skb,&t,36,BPF_F_CURRENT_NETNS,0);
    } else {
        t.ipv4.daddr = __builtin_bswap32(0x7f000001);
        t.ipv4.dport = port;
        sk = proto == 6 ? tcp_sock(skb,&t,12,BPF_F_CURRENT_NETNS,0) : udp_sock(skb,&t,12,BPF_F_CURRENT_NETNS,0);
    }
    if (!sk) return 0;
    long ok = -1;
    if (sk->src_port == 19879 + slot && (proto != 6 || sk->state == 10))
        ok = assign(skb,sk,0);
    release(sk);
    return ok == 0;
}

static inline __attribute__((always_inline)) int classify(struct __sk_buff *skb, int enable_native, int scope)
{
    int local = skb->mark == 0x4d5801 && skb->priority >= 0x4d590001 && skb->priority <= 0x4d590010;
    if ((!local && (skb->mark || skb->priority || skb->ifindex == 1)) || (local && skb->ifindex != 1))
        return -1;
    __u32 zero = 0;
    struct policy *p = lookup(POLICY, &zero);
    __u64 ts = now();
    if (!p || ts >= p->until)
        return -1;
    void *end = (void *)(long)skb->data_end;
    void *l3 = (void *)(long)skb->data;
    if (skb->len >= 14 && l3 + 14 <= end && skb->protocol == ((struct ethhdr *)l3)->h_proto)
        l3 += 14;
    struct key k = { .ingress = skb->ifindex };
    void *l4;
    if (skb->protocol == __builtin_bswap16(ETH_P_IP)) {
        struct iphdr *ip = l3;
        if ((void *)(ip + 1) > end || ip->version != 4 || ip->ihl < 5 ||
            (ip->frag_off & __builtin_bswap16(0x3fff)))
            return -1;
        k.addr[0] = ip->saddr;
        k.addr[1] = ip->daddr;
        k.protocol = ip->protocol;
        l4 = (void *)ip + ip->ihl * 4;
    } else if (skb->protocol == __builtin_bswap16(ETH_P_IPV6)) {
        struct ipv6hdr *ip = l3;
        if ((void *)(ip + 1) > end || ip->version != 6)
            return -1;
        __builtin_memcpy(k.addr, &ip->saddr, 32);
        k.protocol = ip->nexthdr | 256;
        l4 = ip + 1;
    } else return -1;
    __u8 proto = k.protocol;
    if ((proto != 6 && proto != 17) || l4 + 4 > end)
        return -1;
    __builtin_memcpy(&k.ports, l4, 4);
    int ethernet = l3 != (void *)(long)skb->data;
    // Scope is immutable for the lifetime of this map. Include every
    // variable ACL input in the key. A new link gets a new map.
    if (scope && !local && (p->filters & 6)) {
        struct ethhdr *eth = (void *)(long)skb->data;
        if (!ethernet || (void *)(eth+1) > end) return -1;
        __builtin_memcpy(k.mac,eth->h_source,6);
    }
    if (local) k.preference = skb->priority - 0x4d590000;
    int syn = 0;
    __u32 isn = 0;
    if (proto == 6) {
        if (l4 + 20 > end) return -1;
        syn = *((__u8 *)l4 + 13) & 2;
        if (syn) __builtin_memcpy(&isn, l4 + 4, sizeof(isn));
    }
    // Pin membership is immutable for the lifetime of this attachment.
    // Cache the index (or absence), never the DNS permission or its TTL.
    struct entry *e = lookup(FLOWS, &k);
    __u32 pin_id = 0;
    if (scope && !local && (!e || e->pin) && (p->filters & 128) &&
        (k.ports >> 16) != __builtin_bswap16(53)) {
        if (e) {
            pin_id = e->pin;
        } else {
            struct rule q = { .bits=160, .tag=13+(k.protocol>=256) };
            if (k.protocol >= 256) __builtin_memcpy(q.data,&k.addr[4],16);
            else q.data[0]=k.addr[1];
            __u32 *pin = lookup(SCOPE, &q);
            if (pin) pin_id = 1 + (*pin & 127);
        }
        if (pin_id && ts < p->expires[(pin_id - 1) & 127]) {
            if (!e) {
                struct entry pending = { .pin = pin_id };
                update(FLOWS, &k, &pending, BPF_NOEXIST);
            }
            skb->priority = 0x4d5b0001;
            return -1;
        }
    }
    __u32 slot = 0;
    // A new TCP incarnation can reuse a four-tuple before LRU expiry.
    // Only retransmissions with the same ISN retain the old choice.
    if (e && e->slot && (!syn || e->isn == isn) && ts - e->seen < 180000000000ULL) {
        slot = e->slot;
        // The successful SYN entered a transparent listener. Allow
        // normal TCP demultiplexing for subsequent established packets.
        // nft checks conntrack and retains a per-slot TPROXY fallback.
        if (enable_native && proto==6 && !syn && e->assigned && slot<=8) {
            if (ts - e->seen >= 1000000000ULL) e->seen = ts;
            skb->priority = 0x4d5c0000 | slot;
            return -1;
        }
        if (ts - e->seen >= 1000000000ULL) e->seen = ts;
    } else {
        // Cache a negative decision too. No socket lookup, proxy mark,
        // or redirect: the kernel retains normal fw4, forwarding and NAT.
        int match = (scope && !local) ? eligible(skb,&k,p->filters,ethernet) : 1;
        if (match < 0) return -1;
        if (!match) {
            struct entry direct = { .seen = ts, .slot = 9, .pin = pin_id };
            update(FLOWS, &k, &direct, BPF_ANY);
            return -1;
        }
        __u32 family = k.protocol >= 256;
        __u32 idx = (hash(skb) & 63) | (family << 6);
        slot = proto == 6 ? p->tcp[idx] : p->udp[idx];
        if (local)
            slot = p->apps[(k.preference - 1) & 15][proto == 6][idx];
        struct entry v = { .seen = ts, .isn = isn, .slot = slot, .pin = pin_id };
        if (!slot || update(FLOWS, &k, &v, BPF_ANY))
            return -1;
    }
    if (slot && slot <= 8) {
        int ready = enable_native && (local || routed(skb,&k));
        // Only helper-verified transparent loopback listeners enter this map.
        // A close removes the entry. Miss or failed assignment uses the
        // normal lookup, preserving the original TPROXY fallback.
        if (enable_native == 2 && ready && proto == 17) {
            __u32 index = (slot-1) + (k.protocol >= 256 ? 8 : 0);
            struct bpf_sock *listener = lookup((void *)0x4d58000500000005ULL, &index);
            if (listener) {
                long ok = assign(skb,listener,0);
                release(listener);
                if (!ok) {
                    skb->priority = 0x4d5e0000 | slot;
                    return -1;
                }
            }
        }
        int native = ready && forward(skb,&k,slot,enable_native == 2);
        if (native && syn) {
            struct entry *saved = lookup(FLOWS,&k);
            if (saved && saved->slot==slot) saved->assigned=1;
        }
        skb->priority = (native ? 0x4d5a0000 : 0x4d580000) | slot;
    }
    return -1; // TCX_NEXT, never drop or steal packets from other filters
}

__attribute__((section("tcx/listeners")))
int cached(struct __sk_buff *skb) { return classify(skb, 2, 1); }
__attribute__((section("tcx/ingress")))
int steer(struct __sk_buff *skb) { return classify(skb, 1, 1); }
__attribute__((section("tcx/hints")))
int hints(struct __sk_buff *skb) { return classify(skb, 0, 0); }
__attribute__((section("tcx/scoped")))
int scoped(struct __sk_buff *skb) { return classify(skb, 0, 1); }

// Match the creating task, never the kernel worker sending a later packet.
// This is a routing preference, not a process identity for access control.
#define NAMES ((void *)0x4d58000300000003ULL)
static long (*comm)(void *, __u32) = (void *)BPF_FUNC_get_current_comm;
__attribute__((section("cgroup/sock_create")))
int creator(struct bpf_sock *sk)
{
    if (sk->priority || sk->mark || (sk->protocol != 6 && sk->protocol != 17))
        return 1;
    char name[16] = {};
    if (comm(name, sizeof(name)))
        return 1;
    __u32 zero = 0;
    struct policy *p = lookup(POLICY, &zero);
    __u32 *choice = lookup(NAMES,name);
    if (p && choice && now() < p->until)
        sk->priority = 0x4d590000 | *choice;
    return 1;
}
