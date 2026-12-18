//go:build linux || darwin

package main

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSocketIsForOneUser(t *testing.T) {
	path := filepath.Join(t.TempDir(), "svc.sock")
	// A socket left by a killed service is replaced.
	for range 2 {
		l, err := listen(path, os.Getuid())
		if err != nil {
			t.Fatal(err)
		}
		l.(*net.UnixListener).SetUnlinkOnClose(false)
		fi, err := os.Stat(path)
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%v %v", fi.Mode(), err)
		}
		l.Close()
	}
}

func TestUserFlagRefusesRoot(t *testing.T) {
	for _, args := range [][]string{nil, {"-user", "0"}, {"-user", "-1"}, {"-user", "root"}} {
		if _, err := userFlag(args); err == nil {
			t.Errorf("%q accepted", args)
		}
	}
	if uid, err := userFlag([]string{"-user", "501"}); err != nil || uid != 501 {
		t.Fatal(uid, err)
	}
	if !strings.Contains(unit(501), "501") || !strings.Contains(unit(501), installedExe) {
		t.Fatal(unit(501))
	}
}

// exitCode is how a tool's failure looks to errors.As.
type exitCode int

func (e exitCode) Error() string { return "exit" }
func (e exitCode) ExitCode() int { return int(e) }

// fakeManager answers for systemctl and launchctl.
type fakeManager struct {
	running, stuck, broken bool
	asked                  int
}

func (m *fakeManager) run(argv []string) (string, error) {
	switch {
	case slices.Equal(argv, stopCommand):
		m.asked++
		if m.stuck {
			return "", errors.New("timed out")
		}
		m.running = false
	case m.broken:
		return "", exitCode(1)
	case slices.Contains(argv, "show"):
		if m.running {
			return "active", nil
		}
		return "inactive", nil
	case slices.Contains(argv, "print") && !m.running:
		return "", exitCode(113)
	}
	return "", nil
}

func TestRemoveOnlyAfterTheServiceStopped(t *testing.T) {
	if checkManager() != nil {
		t.Skip("no service manager runs here")
	}
	realRun, realWait := run, stopWait
	defer func() { run, stopWait = realRun, realWait }()
	stopWait = 0
	for _, c := range []struct {
		name         string
		m            fakeManager
		unit, remove bool
		asked        int
	}{
		{"running", fakeManager{running: true}, true, true, 1},
		{"stopped", fakeManager{}, true, true, 0},
		{"runs without its unit file", fakeManager{running: true}, false, true, 1},
		{"does not stop", fakeManager{running: true, stuck: true}, true, false, 1},
		{"unknown state", fakeManager{running: true, broken: true}, true, false, 0},
	} {
		dir := t.TempDir()
		unit, exe, data := filepath.Join(dir, "unit"), filepath.Join(dir, "exe"), filepath.Join(dir, "data")
		if c.unit {
			os.WriteFile(unit, nil, 0o600)
		}
		os.WriteFile(exe, nil, 0o600)
		os.Mkdir(data, 0o700)
		run = c.m.run
		err := remove(unit, exe, data)
		if (err == nil) != c.remove || c.m.asked != c.asked {
			t.Errorf("%s: %v, asked %d times", c.name, err, c.m.asked)
		}
		want := 0
		if !c.remove {
			want = 3
		}
		if left, _ := os.ReadDir(dir); len(left) != want {
			t.Errorf("%s: %d left, want %d", c.name, len(left), want)
		}
		// Again after a success: nothing to do, no error.
		if c.remove && remove(unit, exe, data) != nil {
			t.Errorf("%s: not repeatable", c.name)
		}
	}
}

func TestStopWaitsForTheEnd(t *testing.T) {
	if checkManager() != nil {
		t.Skip("no service manager runs here")
	}
	realRun, realWait := run, stopWait
	defer func() { run, stopWait = realRun, realWait }()
	stopWait = 10 * time.Second
	m := fakeManager{running: true}
	polls := 0
	run = func(argv []string) (string, error) {
		if slices.Equal(argv, stopCommand) {
			return "", nil // returns while the service still shuts down
		}
		if polls++; polls == 3 {
			m.running = false
		}
		return m.run(argv)
	}
	if err := stopService(); err != nil || polls < 3 {
		t.Fatal(err, polls)
	}
}

func TestCheckOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unit")
	if err := checkOwner(path, 501); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(unit(501)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkOwner(path, 501); err != nil {
		t.Fatal(err)
	}
	if checkOwner(path, 502) == nil {
		t.Fatal("taken over from another user")
	}
}
