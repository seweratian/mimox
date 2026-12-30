//go:build mimox_openwrt

package udphealth

import (
	"encoding/binary"
	"encoding/json"
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"strings"
	"testing"
	"time"
)

func TestSelectionHysteresis(t *testing.T) {
	for _, tc := range []struct {
		name       string
		east, west Sample
		want       string
	}{
		{"one miss", Sample{Failures: 1}, Sample{RTT: 5, Average: 5, Successes: 3}, "East"},
		{"two misses", Sample{Failures: 2}, Sample{RTT: 5, Average: 5, Successes: 1}, "West"},
		{"all failed", Sample{Failures: 5}, Sample{Failures: 6}, "East"},
		{"wait for confirmation", Sample{RTT: 90, Average: 90}, Sample{RTT: 5, Average: 5, Successes: 1}, "East"},
		{"within margin", Sample{RTT: 50, Average: 50}, Sample{RTT: 35, Average: 35, Successes: 2}, "East"},
		{"lower latency", Sample{RTT: 90, Average: 90}, Sample{RTT: 5, Average: 5, Successes: 2}, "West"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.east.Node = "East"
			tc.west.Node = "West"
			if got := choose([]Sample{tc.east, tc.west}, "East", 20, "moving"); got != tc.want {
				t.Errorf("selected %s", got)
			}
		})
	}
}

func TestDNSRejectsWrongOrEmptyAnswer(t *testing.T) {
	q := append(make([]byte, 12), question...)
	binary.BigEndian.PutUint16(q, 0x5566)
	q[5] = 1
	ans := append(append([]byte{}, q...), 192, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 1)
	ans[2] = 129
	ans[7] = 1
	if !validDNS(ans, q) {
		t.Fatal("valid reply failed")
	}
	for i := 0; i < len(ans); i++ {
		if validDNS(ans[:i], q) {
			t.Fatalf("accepted %d bytes", i)
		}
	}
	for _, i := range []int{0, 2, 3, 5, 7, 14, len(q) + 2, len(q) + 11} {
		wrong := append([]byte{}, ans...)
		wrong[i] ^= 2
		if i == 7 {
			wrong[i] = 0
		}
		if validDNS(wrong, q) {
			t.Fatalf("accepted corrupt byte %d", i)
		}
	}
}

func TestReportNotSharedBetweenDeployments(t *testing.T) {
	m := Monitor{id: "old", report: Report{Group: "private-group"}}
	b, _ := json.Marshal(m.Read("new"))
	if strings.Contains(string(b), "private-group") {
		t.Fatal("stale report")
	}
}

func TestDifferentStrategies(t *testing.T) {
	a := []Sample{{Node: "one", RTT: 150, Average: 95, Successes: 2}, {Node: "two", RTT: 100, Average: 160, Successes: 3}}
	for _, strategy := range []string{"latest", "moving", "priority"} {
		want := "one"
		if strategy == "latest" {
			want = "two"
		}
		if got := choose(a, "two", 10, strategy); got != want {
			t.Fatalf("%s: %s", strategy, got)
		}
	}
}

func TestFlowShares(t *testing.T) {
	a := []Sample{{RTT: 8}, {TCP: 5}, {RTT: 200, TCP: 300}, {TCPShare: 12, UDPShare: 2}}
	udp, tcp := budget(a, false), budget(a, true)
	for i, slot := range udp {
		if slot != 1 && slot != 3 || tcp[i] != 2 && tcp[i] != 3 {
			t.Fatal("scheduled an unhealthy node")
		}
	}
	if a[0].UDPShare <= 32 || a[1].TCPShare <= 32 || a[2].UDPShare == 0 || a[2].TCPShare == 0 || a[3].UDPShare+a[3].TCPShare != 0 {
		t.Fatal(a)
	}
	for i := range a {
		a[i].RTT = 0
	}
	if budget(a, false) != [64]uint8{} {
		t.Fatal("no UDP targets should defer to ordinary rules")
	}
}

func TestFamilyIsolation(t *testing.T) {
	samples := []Sample{{TCP: 10, UDP6: 12}, {TCP6: 19, RTT: 2}}
	tcp, udp := families(samples, true), families(samples, false)
	for i := 0; i < 64; i++ {
		if tcp[i] != 1 || udp[i] != 2 || tcp[i+64] != 2 || udp[i+64] != 1 {
			t.Fatal("cross-family leak", i)
		}
	}
	samples[1].TCP6 = 0
	tcp = families(samples, true)
	if tcp[64] != 0 || tcp[0] != 1 || samples[1].TCP6Share != 0 {
		t.Fatal("failed family borrowed IPv4")
	}
}

func TestExpiredLeaseIsNotPublishedAsActive(t *testing.T) {
	m := Monitor{id: "live", expires: time.Now().Add(-time.Second), report: Report{Flow: "active", Forward: "native"}}
	if r := m.Read("live").(Report); r.Flow != "expired" || r.Forward != "" {
		t.Fatal(r)
	}
	if r := m.Read("other").(Report); r.Flow != "" {
		t.Fatal(r)
	}
	m.expires = time.Now().Add(time.Minute)
	if r := m.Read("live").(Report); r.Flow != "active" || r.Forward != "native" {
		t.Fatal(r)
	}
}

func TestIndependentGroups(t *testing.T) {
	var p shared.UDPPolicy
	add := func(name, strategy string) error {
		return addGroup(&p, shared.UDPPolicy{Group: name, Strategy: strategy})
	}
	if add("voice", "moving") != nil || add("music", "latest") != nil || add("gateway", "flow") != nil || p.Group != "gateway" || len(p.Additional) != 2 || p.Additional[0].Group != "voice" || p.Additional[1].Group != "music" {
		t.Fatal(p)
	}
	if add("second", "flow") == nil || add("voice", "priority") == nil || add("stream", "priority") != nil || add("extra", "priority") == nil {
		t.Fatal(p)
	}
}

func TestNativeLanePoolAndFailover(t *testing.T) {
	root := shared.UDPPolicy{Group: "main", Strategy: "flow", Members: []string{"East", "West"}, Interval: 10}
	lane := shared.UDPPolicy{Group: "voice", Strategy: "flow-udp4", Members: []string{"North", "East"}, Interval: 10}
	root.Additional = []shared.UDPPolicy{lane}
	nodes, err := root.FlowNodes()
	if err != nil || strings.Join(nodes, ",") != "East,West,North" {
		t.Fatal(nodes, err)
	}
	var tcp, udp [128]uint8
	for i := range tcp {
		tcp[i] = 1
		udp[i] = 2
	}
	a := []Sample{{Node: "North", RTT: 5}, {Node: "East"}}
	mergeLane(lane, a, nodes, &udp, &tcp)
	for i, v := range udp {
		if i < 64 && v != 3 || i >= 64 && v != 2 || tcp[i] != 1 {
			t.Fatalf("cross-lane mutation at %d", i)
		}
	}
	a[0].RTT = 0
	mergeLane(lane, a, nodes, &udp, &tcp)
	for _, v := range udp[:64] {
		if v != 0 {
			t.Fatal("unhealthy lane retained slot")
		}
	}
	root.Additional = append(root.Additional, lane)
	if _, e := root.FlowNodes(); e == nil {
		t.Fatal("duplicate lane accepted")
	}
	root.Additional = root.Additional[:1]
	root.Additional[0].Interval = 11
	if _, e := root.FlowNodes(); e == nil {
		t.Fatal("mismatched period")
	}
	root.Additional[0].Interval = 10
	root.Additional[0].Members = []string{"1", "2", "3", "4", "5", "6", "7"}
	if _, e := root.FlowNodes(); e == nil {
		t.Fatal("exceeded port budget")
	}
}

func TestExpiredNativeLanesAreNotActive(t *testing.T) {
	m := Monitor{id: "a", report: Report{Flow: "active", Additional: []Report{{Flow: "active", Forward: "native"}, {Group: "other"}}}}
	r := m.Read("a").(Report)
	if r.Additional[0].Flow != "expired" || r.Additional[0].Forward != "" || r.Additional[1].Flow != "" || m.report.Additional[0].Flow != "active" {
		t.Fatal(r)
	}
}
