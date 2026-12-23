//go:build !windows && !darwin && !linux

package capture

func New(dataDir string) (*Adapter, error) { return Unavailable(dataDir, "") }
