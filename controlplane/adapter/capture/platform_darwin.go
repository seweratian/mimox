//go:build darwin

package capture

import "github.com/seweratian/mimox/controlplane/adapter/command"

func New(dataDir string) (*Adapter, error) { return NewMac(dataDir, command.Exec{}) }
