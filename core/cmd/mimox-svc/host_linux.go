package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

const (
	installedExe = "/usr/local/lib/mimox/mimox-svc"
	unitName     = "mimox-svc.service"
	unitPath     = "/etc/systemd/system/" + unitName
)

func dataDir() string { return "/var/lib/mimox-svc" }

func elevated(argv []string) []string { return append([]string{"pkexec"}, argv...) }

func checkManager() error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return errors.New("mimox-svc needs systemd")
	}
	return nil
}

// unit: root without its other rights. NET_ADMIN and NET_RAW are the TUN,
// SYS_PTRACE and DAC_READ_SEARCH find the program behind a connection,
// CHOWN hands the socket to the user.
func unit(uid int) string {
	return fmt.Sprintf(`[Unit]
Description=MimoX TUN service
After=network.target

[Service]
ExecStart=%s service -user %d
Restart=on-failure
RestartSec=2
NoNewPrivileges=yes
CapabilityBoundingSet=CAP_NET_ADMIN CAP_NET_RAW CAP_NET_BIND_SERVICE CAP_SYS_PTRACE CAP_DAC_READ_SEARCH CAP_CHOWN

[Install]
WantedBy=multi-user.target
`, installedExe, uid)
}

var stopCommand = []string{"systemctl", "stop", unitName}

// serviceRunning also finds a service whose unit file was deleted: systemd
// keeps it loaded while it runs. Without systemd running, e.g. in a chroot,
// nothing can run.
func serviceRunning() (bool, error) {
	if checkManager() != nil {
		return false, nil
	}
	state, err := run([]string{"systemctl", "show", "--property=ActiveState", "--value", unitName})
	return state != "inactive" && state != "failed", err
}

// unregister also removes the link that starts the service at boot where the
// unit file is gone: systemctl may refuse a unit it does not find.
func unregister(unitPath string) error {
	if _, err := os.Stat(unitPath); err == nil {
		if _, err := run([]string{"systemctl", "disable", unitName}); err != nil {
			return err
		}
	}
	err := os.Remove(filepath.Join(filepath.Dir(unitPath), "multi-user.target.wants", unitName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func startService() error {
	if _, err := run([]string{"systemctl", "daemon-reload"}); err != nil {
		return err
	}
	_, err := run([]string{"systemctl", "enable", "--now", unitName})
	return err
}
