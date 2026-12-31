// Command mimox-gateway is the privileged half of the OpenWrt router gateway.
// It runs as root, owns the MimoX nftables table and answers only the typed
// helper protocol from root and the one user mimoxd runs as. It links no
// database, script engine, compiler or archive code.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/openwrt"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "mimox-gateway:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, stderr io.Writer) error {
	flags := flag.NewFlagSet("mimox-gateway", flag.ContinueOnError)
	flags.SetOutput(stderr)
	cleanup := flags.Bool("cleanup", false, "release owned resources after service shutdown")
	socket := flags.String("socket", "", "Unix socket mimoxd connects to (absolute path)")
	stateDir := flags.String("state-dir", "", "private directory for the gateway receipt")
	allowUID := flags.Int("allow-uid", -1, "the one non-root user allowed to connect")
	allowUser := flags.String("allow-user", "", "the one non-root user allowed to connect, by name")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected arguments")
	}
	if runtime.GOOS != "linux" {
		return errors.New("the gateway helper runs on Linux only")
	}
	if !filepath.IsAbs(*socket) || *stateDir == "" {
		return errors.New("--socket (absolute) and --state-dir are required")
	}
	uid, err := allowed(*allowUID, *allowUser)
	if err != nil {
		return err
	}
	server, err := newServer(*socket, *stateDir, uid)
	if err != nil {
		return err
	}
	if *cleanup {
		release, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		_, err := server.Release(release)
		return err
	}
	listener, err := listen(*socket, uid)
	if err != nil {
		return err
	}
	defer os.Remove(*socket)
	fmt.Fprintln(stderr, "mimox-gateway listening on", *socket, "for uid", uid)
	serveErr := server.Serve(ctx, listener)
	// The takeover ends with the helper: remove the table MimoX loaded.
	release, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := server.Release(release); err != nil {
		serveErr = errors.Join(serveErr, fmt.Errorf("release gateway table: %w", err))
	}
	return serveErr
}

// The private receipt directory can be a child of the socket directory.
// Create the shared parent first, before the receipt creates it as 0700.
func newServer(socket, stateDir string, uid uint32) (*openwrt.HelperServer, error) {
	if err := os.MkdirAll(filepath.Dir(socket), 0755); err != nil {
		return nil, err
	}
	return openwrt.NewHelperServer(stateDir, openwrt.ExecRunner{}, uid)
}

// allowed resolves exactly one of --allow-uid and --allow-user.
func allowed(uid int, name string) (uint32, error) {
	switch {
	case uid >= 0 && name != "":
		return 0, errors.New("give --allow-uid or --allow-user, not both")
	case name != "":
		u, err := user.Lookup(name)
		if err != nil {
			return 0, fmt.Errorf("allowed user: %w", err)
		}
		id, err := strconv.ParseUint(u.Uid, 10, 32)
		if err != nil {
			return 0, fmt.Errorf("allowed user %q has uid %q", name, u.Uid)
		}
		return uint32(id), nil
	case uid >= 0 && uid <= 1<<32-1:
		return uint32(uid), nil
	}
	return 0, errors.New("--allow-uid or --allow-user is required")
}

// listen replaces a stale socket and leaves the new one to its allowed
// user (mode 0600, owned by uid). Root may always connect; the peer check
// in the server is the authority either way.
func listen(path string, uid uint32) (net.Listener, error) {
	if info, err := os.Lstat(path); err == nil {
		if info.Mode().Type() != fs.ModeSocket {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(os.Chmod(path, 0600), os.Chown(path, int(uid), -1)); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("restrict %s: %w", path, err)
	}
	return listener, nil
}
