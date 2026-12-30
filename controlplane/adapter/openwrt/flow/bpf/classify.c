// SPDX-License-Identifier: GPL-3.0-only
// TCX ingress: annotate only unclassified LAN packets. The owned nft chain
// still decides scope, destination exclusions, DNS and management bypass.
#include <linux/bpf.h>
#include <linux/pkt_cls.h>
#include <linux/if_ether.h>
#include <linux/ip.h>
#include <linux/ipv6.h>

struct key {
    __u32 addr[8];
    __u32 ports;
    __u32 protocol;
};
struct entry { __u64 seen; __u32 slot; __u32 pad; };
struct policy { __u64 until; __u8 udp[64]; __u8 tcp[64]; };
static void *(*lookup)(void *, void *) = (void *)BPF_FUNC_map_lookup_elem;
static long (*update)(void *, void *, void *, __u64) = (void *)BPF_FUNC_map_update_elem;
static __u64 (*now)(void) = (void *)BPF_FUNC_ktime_get_ns;
static __u32 (*hash)(struct __sk_buff *) = (void *)BPF_FUNC_get_hash_recalc;
// Replaced with verifier-checked BPF_PSEUDO_MAP_FD loads by the helper.
#define POLICY ((void *)0x4d58000100000001ULL)
#define FLOWS ((void *)0x4d58000200000002ULL)

__attribute__((section("tcx/ingress")))
int classify(struct __sk_buff *skb)
{
    if (skb->mark || skb->priority)
        return -1;
    __u32 zero = 0;
    struct policy *p = lookup(POLICY, &zero);
    __u64 ts = now();
    if (!p || ts >= p->until)
        return -1;
    void *end = (void *)(long)skb->data_end;
    struct ethhdr *eth = (void *)(long)skb->data;
    if ((void *)(eth + 1) > end)
        return -1;
    struct key k = {};
    void *l4;
    if (eth->h_proto == __builtin_bswap16(ETH_P_IP)) {
        struct iphdr *ip = (void *)(eth + 1);
        if ((void *)(ip + 1) > end || ip->ihl < 5 ||
            (ip->frag_off & __builtin_bswap16(0x3fff)))
            return -1;
        k.addr[0] = ip->saddr;
        k.addr[1] = ip->daddr;
        k.protocol = ip->protocol;
        l4 = (void *)ip + ip->ihl * 4;
    } else if (eth->h_proto == __builtin_bswap16(ETH_P_IPV6)) {
        struct ipv6hdr *ip = (void *)(eth + 1);
        if ((void *)(ip + 1) > end)
            return -1;
        __builtin_memcpy(k.addr, &ip->saddr, 32);
        k.protocol = ip->nexthdr | 256;
        l4 = ip + 1;
    } else return -1;
    __u8 proto = k.protocol;
    if ((proto != 6 && proto != 17) || l4 + 4 > end)
        return -1;
    __builtin_memcpy(&k.ports, l4, 4);
    __u32 slot = 0;
    struct entry *e = lookup(FLOWS, &k);
    if (e && ts - e->seen < 180000000000ULL) {
        slot = e->slot;
        e->seen = ts;
    } else {
        __u32 idx = hash(skb) & 63;
        slot = proto == 6 ? p->tcp[idx] : p->udp[idx];
        struct entry v = { .seen = ts, .slot = slot };
        if (update(FLOWS, &k, &v, BPF_ANY))
            return -1;
    }
    if (slot && slot <= 8)
        skb->priority = 0x4d580000 | slot;
    return -1; // TCX_NEXT, never drop or steal packets from other filters
}
