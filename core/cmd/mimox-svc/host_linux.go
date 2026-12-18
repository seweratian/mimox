package main

import (
	"errors"
	"fmt"
	"os"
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

func stopService() { _ = run([]string{"systemctl", "disable", "--now", unitName}) }

func startService() error {
	if err := run([]string{"systemctl", "daemon-reload"}); err != nil {
		return err
	}
	return run([]string{"systemctl", "enable", "--now", unitName})
}
