package main

import "time"

func init() { started = claimDNS }

// claimDNS makes the TUN the resolver of every name in systemd-resolved.
// sing-tun asks for that too, but once and in the background: where resolved
// has not seen the new link yet, the request is lost, and names go to the old
// resolver as well. The link's name and address are the engine's defaults.
// resolved drops the settings together with the link.
func claimDNS() {
	for _, args := range [][]string{{"domain", "Meta", "~."}, {"default-route", "Meta", "true"}, {"dns", "Meta", "198.18.0.2"}} {
		for try := 0; ; try++ {
			_, err := run(append([]string{"resolvectl"}, args...))
			if err == nil {
				break
			}
			if try == 20 {
				return // no resolved, or the TUN stopped meanwhile
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}
