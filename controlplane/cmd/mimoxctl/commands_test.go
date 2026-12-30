package main

import (
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/session"
)

// The OpenWrt bridge is the main user of the command line.
func TestTheOpenWrtBridgeCallsKnownCommands(t *testing.T) {
	bridge, err := os.ReadFile("../../../packaging/openwrt/files/mimox.rpcd")
	if err != nil {
		t.Fatal(err)
	}
	calls := regexp.MustCompile(`(?m)^[^#\n]*\bctl ([a-z]+ [a-z-]+)`).FindAllStringSubmatch(string(bridge), -1)
	if len(calls) < 25 {
		t.Fatalf("only %d calls found", len(calls))
	}
	for _, call := range calls {
		if strings.HasPrefix(call[1], "panel ") && !wantPanel {
			if _, _, err := findCommand(strings.Fields(call[1])); err == nil {
				t.Errorf("unexpected LuCI command %q", call[1])
			}
			continue
		}
		if _, _, err := findCommand(strings.Fields(call[1])); err != nil {
			t.Error(err)
		}
	}
}

func TestCommandsAreFoundAndCheckTheirArguments(t *testing.T) {
	for _, line := range []string{"status", "session privileged set off", "session select a b"} {
		cmd, args, err := findCommand(strings.Fields(line))
		if err != nil || strings.Join(append(strings.Fields(cmd.name), args...), " ") != line {
			t.Errorf("%q: %q %v %v", line, cmd.name, args, err)
		}
	}
	for _, line := range []string{"session", "nonsense", "session nonsense"} {
		if _, _, err := findCommand(strings.Fields(line)); err == nil {
			t.Errorf("%q is a command", line)
		}
	}
	for _, line := range []string{"profile list 1", "profile select 1 Main", "session inspect --yaml", "session sysproxy", "session sysproxy repair",
		"session delay a", "connect", "connect 1 2", "connect 0", "connect 1 --sysproxy --sysproxy", "session start 1 --privileged", "node locate 1", "remote pair", "remote revoke x", "backup export"} {
		cmd, args, err := findCommand(strings.Fields(line))
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.execute(t.Context(), cli{}, args); !errors.Is(err, errUsage) || !strings.Contains(err.Error(), cmd.name) {
			t.Errorf("%q: %v", line, err)
		}
	}
}

func TestDeployPayload(t *testing.T) {
	p, err := deployPayload([]string{"--privileged", "tun", "7", "--sysproxy"})
	if err != nil || p.ProfileID != 7 || p.Capture == nil || !*p.Capture || p.Privileged == nil || p.Privileged.Mode != session.PrivilegedTun {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err = deployPayload([]string{"7"}); err != nil || p.Capture != nil || p.Privileged != nil {
		t.Fatalf("%+v %v", p, err)
	}
}
