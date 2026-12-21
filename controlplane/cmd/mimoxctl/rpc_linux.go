package main

import (
	"errors"
	"os"
	"os/user"
	"strconv"
	"syscall"
)

// Only the short-lived rpcd client changes identity. Use the configured
// account, never the owner of a path, and discard root's supplementary groups.
func assumeRPCUser(name string) error {
	if os.Geteuid() != 0 {
		return errors.New("rpcd must start as root")
	}
	account, err := user.Lookup(name)
	if err != nil {
		return err
	}
	uid, err := strconv.ParseUint(account.Uid, 10, 32)
	if err != nil {
		return err
	}
	gid, err := strconv.ParseUint(account.Gid, 10, 32)
	if err != nil {
		return err
	}
	if uid >= 1<<32-1 || gid >= 1<<32-1 {
		return errors.New("invalid rpcd account identity")
	}
	if uid == 0 && name != "root" {
		return errors.New("only explicit root may use uid 0")
	}
	if err := syscall.Setgroups(nil); err != nil {
		return err
	}
	if err := syscall.Setgid(int(gid)); err != nil {
		return err
	}
	return syscall.Setuid(int(uid))
}
