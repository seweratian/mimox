//go:build linux && mimox_openwrt

package openwrt

import "golang.org/x/sys/unix"

type routeSocket int

func init() {
	watchRoutes = subscribeRoutes
	watchNFT = func() policyEvents {
		const nftablesGroup = 7 // NFNLGRP_NFTABLES in linux/netfilter/nfnetlink.h
		return subscribe(unix.NETLINK_NETFILTER, 1<<(nftablesGroup-1))
	}
}
func subscribeRoutes() policyEvents {
	var groups uint32
	for _, g := range []uint{unix.RTNLGRP_LINK, unix.RTNLGRP_IPV4_ROUTE, unix.RTNLGRP_IPV6_ROUTE, unix.RTNLGRP_IPV4_RULE, unix.RTNLGRP_IPV6_RULE} {
		groups |= 1 << (g - 1)
	}
	return subscribe(unix.NETLINK_ROUTE, groups)
}
func subscribe(protocol int, groups uint32) policyEvents {
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, protocol)
	if err != nil {
		return nil
	}
	if unix.Bind(fd, &unix.SockaddrNetlink{Family: unix.AF_NETLINK, Groups: groups}) != nil {
		unix.Close(fd)
		return nil
	}
	return routeSocket(fd)
}
func (s routeSocket) close() { unix.Close(int(s)) }
func (s routeSocket) quiet() bool {
	// Never suppress ENOBUFS. Any queued event, overflow or other error
	// forces a full check. No parsing or reliance on event contents.
	var buf [1]byte
	_, _, err := unix.Recvfrom(int(s), buf[:], unix.MSG_DONTWAIT|unix.MSG_PEEK)
	return err == unix.EAGAIN
}
