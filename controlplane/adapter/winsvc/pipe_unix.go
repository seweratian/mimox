//go:build !windows

package winsvc

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"syscall"
)

// PipeTransport dials mimox-svc's socket; PipeName is its path.
type PipeTransport struct {
	PipeName string
}

// Dial connects to the socket. A service that was killed leaves its file
// behind: refused means it does not run.
func (t PipeTransport) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	path := t.PipeName
	if path == "" {
		path = DefaultPipeName
	}
	if path == "" {
		return nil, ErrUnsupportedPlatform
	}
	c, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	switch {
	case err == nil:
		return c, nil
	case errors.Is(err, os.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		return nil, ErrServiceNotInstalled
	case errors.Is(err, os.ErrPermission):
		return nil, ErrAccessDenied
	}
	return nil, err
}
