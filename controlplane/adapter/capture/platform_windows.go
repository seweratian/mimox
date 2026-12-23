//go:build windows

package capture

func New(dataDir string) (*Adapter, error) {
	return NewWithStore(dataDir, RegistryStore{Path: internetSettings, NotifyWinINet: true}, WindowsSchema)
}
