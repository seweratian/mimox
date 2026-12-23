//go:build android && cgo

package main

/*
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>
#include <string.h>

static int lan_ipv4(const struct ifaddrs *i, unsigned char out[4]) {
	const unsigned int skip = IFF_LOOPBACK | IFF_POINTOPOINT;
	if (i->ifa_addr == NULL || i->ifa_addr->sa_family != AF_INET) return 0;
	if (!(i->ifa_flags & IFF_UP) || (i->ifa_flags & skip)) return 0;
	memcpy(out, &((const struct sockaddr_in *)i->ifa_addr)->sin_addr, 4);
	return 1;
}
*/
import "C"

import (
	"net/netip"

	"github.com/seweratian/mimox/controlplane/api"
)

// Android 11 refuses apps the netlink socket net.Interfaces needs; bionic's
// getifaddrs works without it.
func init() { api.HostInterfaces = lanInterfaces }

func lanInterfaces() []api.LANInterface {
	var list *C.struct_ifaddrs
	if C.getifaddrs(&list) != 0 {
		return nil
	}
	defer C.freeifaddrs(list)
	var out []api.LANInterface
	for i := list; i != nil; i = i.ifa_next {
		var ip [4]C.uchar
		if C.lan_ipv4(i, &ip[0]) != 0 {
			addr := netip.AddrFrom4([4]byte{byte(ip[0]), byte(ip[1]), byte(ip[2]), byte(ip[3])})
			out = append(out, api.LANInterface{Name: C.GoString(i.ifa_name), Addr: addr})
		}
	}
	return out
}
