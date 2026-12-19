package main

import (
	"errors"
	"fmt"
	"strings"
)

const (
	label        = "io.github.seweratian.mimox.svc"
	installedExe = "/Library/PrivilegedHelperTools/mimox-svc"
	unitPath     = "/Library/LaunchDaemons/" + label + ".plist"
)

func dataDir() string { return "/Library/Application Support/MimoX/svc" }

// elevated: macOS asks for an administrator through AppleScript.
func elevated(argv []string) []string {
	quoted := make([]string, len(argv))
	for i, a := range argv {
		quoted[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	script := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(strings.Join(quoted, " "))
	return []string{"/usr/bin/osascript", "-e", `do shell script "` + script + `" with administrator privileges`}
}

func checkManager() error { return nil }

func unit(uid int) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>%s</string>
<key>ProgramArguments</key><array><string>%s</string><string>service</string><string>-user</string><string>%d</string></array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
</dict></plist>
`, label, installedExe, uid)
}

// bootout can return before the service ended.
var stopCommand = []string{"/bin/launchctl", "bootout", "system/" + label}

// serviceRunning: launchd knows the service until its process is gone.
func serviceRunning() (bool, error) {
	_, err := run([]string{"/bin/launchctl", "print", "system/" + label})
	var exit interface{ ExitCode() int }
	if errors.As(err, &exit) && exit.ExitCode() == 113 { // no such service
		return false, nil
	}
	return true, err
}

// unregister: bootout did it.
func unregister(string) error { return nil }

func startService() error {
	_, err := run([]string{"/bin/launchctl", "bootstrap", "system", unitPath})
	return err
}
