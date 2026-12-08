//go:build !windows

package winsvc

import (
	"context"
	"io"
)

// PipeTransport is unavailable off Windows.
type PipeTransport struct {
	PipeName string
}

// Dial reports that Windows named pipes are unavailable on this platform.
func (PipeTransport) Dial(context.Context) (io.ReadWriteCloser, error) {
	return nil, ErrUnsupportedPlatform
}
