//go:build windows || linux || darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/seweratian/mimox/core/engine"
	msvc "github.com/seweratian/mimox/core/svc"
)

// realEngine runs the TUN config in this process (core/engine, TUN allowed).
type realEngine struct{}

// started runs in the background once the TUN is up, also after a reload,
// which may have made a new one.
var started = func() {}

func (realEngine) Start(cfg []byte) error {
	err := engine.Start(engine.Options{HomeDir: dataDir(), AllowConfigTun: true}, cfg)
	if err == nil {
		go started()
	}
	return err
}
func (realEngine) Reload(cfg []byte) error {
	err := engine.Reload(cfg)
	if errors.Is(err, engine.ErrEngineStopped) {
		return fmt.Errorf("%w: %w", msvc.ErrEngineStopped, err)
	}
	if err == nil {
		go started()
	}
	return err
}
func (realEngine) Stop() { engine.Stop() }

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
