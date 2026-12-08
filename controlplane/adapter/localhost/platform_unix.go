//go:build linux || darwin

package localhost

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func defaultListen(dir string) string { return "unix:" + filepath.Join(dir, "mimoxd.sock") }

func privateDirectory(dir string) error {
	var info unix.Stat_t
	if err := unix.Stat(dir, &info); err != nil {
		return fmt.Errorf("check private directory: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Mode&0077 != 0 || info.Uid != uint32(os.Geteuid()) {
		return errors.New("data and socket directories must be owned by the current user and have mode 0700")
	}
	return nil
}

func ensurePrivateDirectory(dir string) error {
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("check private directory: %w", err)
	}
	defer unix.Close(fd)
	var info unix.Stat_t
	if err := unix.Fstat(fd, &info); err != nil {
		return fmt.Errorf("check private directory: %w", err)
	}
	if info.Mode&unix.S_IFMT != unix.S_IFDIR || info.Uid != uint32(os.Geteuid()) || info.Mode&07000 != 0 {
		return errors.New("data and socket directories must be owned by the current user and have mode 0700")
	}
	if info.Mode&0077 != 0 {
		if err := unix.Fchmod(fd, 0700); err != nil {
			return fmt.Errorf("tighten private directory permissions: %w", err)
		}
		if err := unix.Fstat(fd, &info); err != nil {
			return fmt.Errorf("check private directory: %w", err)
		}
		if info.Mode&0077 != 0 {
			return errors.New("data and socket directories must be owned by the current user and have mode 0700")
		}
	}
	return nil
}

func lockFile(path string) (*os.File, error) {
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	info, err := f.Stat()
	if err != nil {
		return nil, errors.Join(err, f.Close())
	}
	if !info.Mode().IsRegular() {
		return nil, errors.Join(errors.New("daemon lock is not a regular file"), f.Close())
	}
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
		if errors.Is(err, unix.EWOULDBLOCK) {
			err = ErrOwned
		}
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

func listenUnix(path string) (net.Listener, error) {
	if err := privateDirectory(filepath.Dir(path)); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	case info.Mode()&os.ModeSocket == 0:
		return nil, errors.New("Unix socket path already points to another file")
	default:
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			return nil, errors.Join(errors.New("Unix socket already has a listener"), conn.Close())
		}
		if !errors.Is(err, unix.ECONNREFUSED) {
			return nil, fmt.Errorf("check existing Unix socket: %w", err)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale Unix socket: %w", err)
		}
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, errors.Join(err, listener.Close())
	}
	return listener, nil
}

func createPrivate(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}

func replaceFile(from, to string) error { return os.Rename(from, to) }

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}
