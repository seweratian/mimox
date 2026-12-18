//go:build linux || darwin

// Command mimox-svc is MimoX's restricted privileged service on Linux and
// macOS: the same protocol and the same TUN as on Windows, behind a socket
// that only root and the installing user can open.
//
//	mimox-svc setup               ask for the administrator's password to install for the calling user
//	mimox-svc unsetup             ask for it to uninstall the service
//	mimox-svc install -user UID   (root) copy to a root-owned folder, register, start
//	mimox-svc uninstall           (root) stop, unregister, remove the copy
//	mimox-svc service -user UID   what systemd or launchd runs
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	msvc "github.com/seweratian/mimox/core/svc"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "setup":
		err = elevate("install", "-user", strconv.Itoa(os.Getuid()))
	case "unsetup":
		err = elevate("uninstall")
	case "install":
		err = install(os.Args[2:])
	case "uninstall":
		err = uninstall()
	case "service":
		err = runService(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: mimox-svc setup | unsetup | install -user UID | uninstall | service -user UID")
	os.Exit(2)
}

// elevate runs this binary as root once the administrator agreed.
func elevate(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	_, err = run(elevated(append([]string{self}, args...)))
	return err
}

// run runs a system tool; tests answer for it.
var run = func(argv []string) (string, error) {
	b, err := exec.Command(argv[0], argv[1:]...).CombinedOutput()
	out := strings.TrimSpace(string(b))
	if err != nil {
		return out, fmt.Errorf("%s: %w: %s", argv[0], err, out)
	}
	return out, nil
}

func userFlag(args []string) (int, error) {
	fs := flag.NewFlagSet("svc", flag.ContinueOnError)
	uid := fs.Int("user", 0, "UID of the user allowed to use the socket")
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	if *uid <= 0 {
		return 0, fmt.Errorf("-user must be the UID of a normal user, got %d", *uid)
	}
	return *uid, nil
}

// stopWait covers the time systemd or launchd gives a service before it
// kills it.
var stopWait = 100 * time.Second

// stopService returns once the service no longer runs, also one whose files
// are gone; an error means it may still hold the TUN.
func stopService() error {
	running, err := serviceRunning()
	if err != nil || !running {
		return err
	}
	_, asked := run(stopCommand)
	for end := time.Now().Add(stopWait); ; time.Sleep(200 * time.Millisecond) {
		if running, err = serviceRunning(); err == nil && !running {
			return nil
		}
		if time.Now().After(end) {
			return errors.Join(errors.New("mimox-svc did not stop; nothing was removed"), asked, err)
		}
	}
}

var unitUser = regexp.MustCompile(`-user\D+(\d+)`)

// checkOwner refuses to take the service over from another user.
func checkOwner(unitPath string, uid int) error {
	b, err := os.ReadFile(unitPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if m := unitUser.FindSubmatch(b); m != nil && string(m[1]) != strconv.Itoa(uid) {
		return fmt.Errorf("mimox-svc is installed for the user with UID %s; uninstall it first", m[1])
	}
	return nil
}

func install(args []string) error {
	uid, err := userFlag(args)
	if err != nil {
		return err
	}
	if os.Geteuid() != 0 {
		return errors.New("install needs root")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if err := checkManager(); err != nil {
		return err
	}
	if err := checkOwner(unitPath, uid); err != nil {
		return err
	}
	if err := stopService(); err != nil {
		return err
	}
	// Only root may write here: a root service must not run a file a normal
	// user could replace.
	if err := os.MkdirAll(filepath.Dir(installedExe), 0o755); err != nil {
		return err
	}
	if err := copyFile(self, installedExe); err != nil {
		return fmt.Errorf("copy to %s: %w", installedExe, err)
	}
	if err := os.Chmod(installedExe, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(unitPath, []byte(unit(uid)), 0o644); err != nil {
		return err
	}
	if err := startService(); err != nil {
		return err
	}
	fmt.Println("OK installed", installedExe)
	return nil
}

func uninstall() error {
	if os.Geteuid() != 0 {
		return errors.New("uninstall needs root")
	}
	if err := remove(unitPath, installedExe, dataDir()); err != nil {
		return err
	}
	fmt.Println("OK uninstalled")
	return nil
}

// remove deletes the files only after the service stopped. A file that is
// gone already is no error, so a removal that failed halfway can be repeated.
func remove(unitPath, exe, data string) error {
	if err := stopService(); err != nil {
		return err
	}
	if _, err := os.Stat(unitPath); err == nil {
		if err := unregister(); err != nil {
			return err
		}
	}
	for _, f := range []string{unitPath, exe} {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return os.RemoveAll(data)
}

// listen opens the socket for uid alone (root always may). Its folder is
// writable only by root, so nobody else can put another socket there.
func listen(path string, uid int) (net.Listener, error) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	mask := syscall.Umask(0o177)
	l, err := net.Listen("unix", path)
	syscall.Umask(mask)
	if err != nil {
		return nil, err
	}
	if err := os.Chown(path, uid, -1); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

func runService(args []string) error {
	uid, err := userFlag(args)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dataDir(), 0o700); err != nil {
		return err
	}
	l, err := listen(msvc.SocketPath, uid)
	if err != nil {
		return fmt.Errorf("socket: %w", err)
	}
	h := &msvc.Handler{Engine: realEngine{}, Snapshot: msvc.ProcessSnapshot, Conns: msvc.MihomoConns}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGINT)
	failed := make(chan error, 1)
	go func() { failed <- h.Serve(l) }()
	select {
	case <-stop:
	case err = <-failed:
		log.Println("serve:", err)
	}
	h.Shutdown()
	l.Close()
	return err
}
