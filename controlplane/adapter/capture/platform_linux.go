//go:build linux

package capture

import (
	"os"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/adapter/command"
)

func New(dataDir string) (*Adapter, error) {
	runner := command.Exec{}
	if !strings.Contains(strings.ToUpper(os.Getenv("XDG_CURRENT_DESKTOP")), "KDE") {
		runner.ExtraEnv = gnomeBusEnv(os.Getenv("DBUS_SESSION_BUS_ADDRESS"), os.Geteuid())
	}
	return NewDesktop(dataDir, os.Getenv, runner)
}

// A daemon can outlive a private desktop bus. GDBus tries addresses in order,
// so keep the original session first and fall back to this UID's user bus.
// Without a live bus dconf can warn and still return success from gsettings set.
func gnomeBusEnv(address string, uid int) []string {
	userBus := "unix:path=/run/user/" + strconv.Itoa(uid) + "/bus"
	first, _, _ := strings.Cut(address, ",")
	if !strings.HasPrefix(address, "unix:") || strings.Contains(address, ";") || first == userBus {
		return nil
	}
	return []string{"DBUS_SESSION_BUS_ADDRESS=" + address + ";" + userBus}
}
