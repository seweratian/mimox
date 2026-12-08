package openwrt

import "github.com/seweratian/mimox/controlplane/adapter/command"

// CommandRunner runs the fixed firewall tools. Only this package builds the
// argument lists; nothing from a caller reaches them as text.
type CommandRunner = command.Runner

// ExecRunner runs the real nft.
type ExecRunner = command.Exec
