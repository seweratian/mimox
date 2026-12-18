//go:build linux || darwin

package main

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
