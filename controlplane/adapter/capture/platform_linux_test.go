package capture

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/seweratian/mimox/controlplane/adapter/command"
)

func TestGnomeBusFallback(t *testing.T) {
	const user = "unix:path=/run/user/1001/bus"
	for _, addr := range []string{"", user, user + ",guid=abc", "autolaunch:", "unix:path=/tmp/a;unix:path=/tmp/b"} {
		if got := gnomeBusEnv(addr, 1001); len(got) != 0 {
			t.Errorf("changed %q to %v", addr, got)
		}
	}
}

func TestGnomePrivateBusRetainsPriorityInChildOnly(t *testing.T) {
	const key = "DBUS_SESSION_BUS_ADDRESS"
	const private = "unix:path=/tmp/dbus-expired,guid=abc"
	t.Setenv(key, private)
	uid := os.Geteuid()
	runner := command.Exec{ExtraEnv: gnomeBusEnv(private, uid)}
	out, err := runner.Run(t.Context(), "printenv", []string{key}, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := private + ";unix:path=/run/user/" + strconv.Itoa(uid) + "/bus"
	if strings.TrimSpace(string(out)) != want || os.Getenv(key) != private {
		t.Fatalf("child bus %q, daemon bus %q", out, os.Getenv(key))
	}
}
