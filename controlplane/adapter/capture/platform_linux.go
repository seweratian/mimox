//go:build linux

package capture

import (
	"os"

	"github.com/seweratian/mimox/controlplane/adapter/command"
)

func New(dataDir string) (*Adapter, error) { return NewDesktop(dataDir, os.Getenv, command.Exec{}) }
