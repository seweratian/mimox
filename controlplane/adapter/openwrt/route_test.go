package openwrt

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

type policyRunner struct {
	fakeNft
	rule, route, foreign, fail bool
}

func (f *policyRunner) LookPath(name string) (string, error) {
	if name == "ip" {
		return "/sbin/ip", nil
	}
	return f.fakeNft.LookPath(name)
}
func (f *policyRunner) Run(ctx context.Context, name string, args []string, in []byte) ([]byte, error) {
	if name != "/sbin/ip" {
		return f.fakeNft.Run(ctx, name, args, in)
	}
	cmd := strings.Join(args, " ")
	switch cmd {
	case "-j -4 rule show":
		if f.foreign {
			return []byte(`[{"priority":19876,"table":"100"}]`), nil
		}
		if f.rule {
			return []byte(`[{"priority":19876,"src":"all","table":"19876","protocol":"201","fwmark":"0x4d5801"}]`), nil
		}
	case "-j -4 route show table all":
		if f.route {
			return []byte(`[{"dst":"default","dev":"lo","table":"19876","protocol":"201","type":"local"}]`), nil
		}
	case "-4 route add local default dev lo table 19876 proto 201":
		f.route = true
	case "-4 route del local default dev lo table 19876 proto 201":
		f.route = false
	case "-4 rule add pref 19876 fwmark 0x4d5801 lookup 19876 protocol 201":
		if f.fail {
			return nil, errors.New("no policy module")
		}
		f.rule = true
	case "-4 rule del pref 19876 fwmark 0x4d5801 lookup 19876 protocol 201":
		f.rule = false
	default:
		return nil, errors.New(cmd)
	}
	return []byte("[]"), nil
}

func TestPolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	s := testSpec()
	s.LanSubnets = []string{"192.168.1.0/24"}
	s.TProxyPort = 7893
	f := &policyRunner{foreign: true}
	dir := t.TempDir()
	a, err := New(dir, s, f)
	if err != nil {
		t.Fatal(err)
	}
	var d session.Deployment
	if _, err = a.Apply(ctx, d); !errors.Is(err, ErrConflict) || f.route || f.rule || f.present {
		t.Fatal("foreign rule was not protected", err)
	}
	f.foreign = false
	f.fail = true
	if _, err = a.Apply(ctx, d); err == nil || f.route || f.rule || f.present {
		t.Fatal("partial installation not rolled back", err)
	}
	f.fail = false
	if _, err = a.Apply(ctx, d); err != nil || !f.route || !f.rule || !f.present {
		t.Fatal("apply", err)
	}
	f.route = false
	if _, err = a.Observe(ctx, &d, true); err != nil || !f.route {
		t.Fatal("reconcile", err)
	}
	f.present = false
	if _, err = ReleaseOwned(ctx, dir, f); err != nil || f.route || f.rule {
		t.Fatal("release after nft restart", err)
	}
}
func TestAdvancedCapture(t *testing.T) {
	s := testSpec()
	s.TProxyPort = 7893
	s.TProxyTCP = true
	s.OnlyUDP = []int{443, 443}
	s.BypassUDP = []int{123}
	n, err := s.Normalize()
	if err != nil {
		t.Fatal(err)
	}
	rules := render(n)
	for _, want := range []string{"udp dport { 123 } return", "udp dport != { 443 } return", "tproxy ip6 to :7893", "tproxy ip to :7893", "ct status dnat return"} {
		if !strings.Contains(rules, want) {
			t.Fatal(want, rules)
		}
	}
	s.Tun = true
	if _, err = s.Normalize(); err == nil {
		t.Fatal("conflicting modes")
	}
	s.TProxyTCP = false
	s.TProxyPort = 0
	if _, err = s.Normalize(); err != nil || strings.Contains(render(s), "tproxy ") {
		t.Fatal(err)
	}
}

func TestPolicyBatchRejectsPartialOrExtraReplies(t *testing.T) {
	for _, raw := range []string{"[]", "[] null", "[] [] []", "{} []", "[] []oops"} {
		if r, d := policyBatch([]byte(raw)); r != nil || d != nil {
			t.Fatal(raw)
		}
	}
	if r, d := policyBatch([]byte("[{}]\n[]")); len(r) != 1 || d == nil {
		t.Fatal("batch")
	}
}
