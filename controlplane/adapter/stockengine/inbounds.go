package stockengine

import (
	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"os"
)

func ownsTCP(p *os.Process, ports []int) error { return ownsAddress(p, shared.Loopback, ports) }
