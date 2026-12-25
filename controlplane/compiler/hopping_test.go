package compiler

import (
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

func TestPortHoppingNamesItsInterval(t *testing.T) {
	outbound := func(hop catalog.Config) catalog.Config {
		return catalog.Config{"protocol": "hysteria", "streamSettings": catalog.Config{
			"network": "hysteria", "finalmask": catalog.Config{"quicParams": catalog.Config{"udpHop": hop, "brutalUp": "50 mbps"}},
		}}
	}
	for _, c := range []struct {
		stored catalog.Config
		want   any
	}{
		{catalog.Config{"ports": "20000-30000"}, 30},
		{catalog.Config{"ports": "20000-30000", "interval": "10-20"}, "10-20"},
	} {
		quic := asMap(asMap(asMap(hopping(outbound(c.stored))["streamSettings"])["finalmask"])["quicParams"])
		hop := asMap(quic["udpHop"])
		if hop["interval"] != c.want || hop["ports"] != "20000-30000" || quic["brutalUp"] != "50 mbps" {
			t.Errorf("%v became %v", c.stored, quic)
		}
	}
	if plain := (catalog.Config{"protocol": "vless"}); len(hopping(plain)) != 1 {
		t.Error("an outbound without port hopping was changed")
	}
}
