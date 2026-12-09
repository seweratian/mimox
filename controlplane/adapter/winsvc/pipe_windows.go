//go:build windows

package winsvc

import (
	"context"
	"errors"
	"io"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32DLL       = windows.NewLazySystemDLL("kernel32.dll")
	procWaitNamedPipe = kernel32DLL.NewProc("WaitNamedPipeW")
)

func waitNamedPipe(pathPtr *uint16, timeoutMs uint32) error {
	r1, _, err := procWaitNamedPipe.Call(uintptr(unsafe.Pointer(pathPtr)), uintptr(timeoutMs))
	if r1 != 0 {
		return nil
	}
	return err
}

// PipeTransport dials a Windows named pipe using Win32 APIs (zero cgo).
type PipeTransport struct {
	PipeName string
}

// Dial connects to the configured Windows named pipe, retrying ERROR_PIPE_BUSY
// until ctx expires and mapping missing/denied errors to typed sentinels.
func (t PipeTransport) Dial(ctx context.Context) (io.ReadWriteCloser, error) {
	name := t.PipeName
	if name == "" {
		name = DefaultPipeName
	}
	pathPtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// An overlapped handle joins the runtime's I/O completion port, so
		// deadlines apply and Close cancels a pending read or write at once
		// instead of waiting for a stuck service to answer.
		h, err := windows.CreateFile(
			pathPtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		if err == nil {
			return os.NewFile(uintptr(h), name), nil
		}
		switch {
		case errors.Is(err, windows.ERROR_FILE_NOT_FOUND):
			return nil, ErrServiceNotInstalled
		case errors.Is(err, windows.ERROR_ACCESS_DENIED):
			return nil, ErrAccessDenied
		case errors.Is(err, windows.ERROR_PIPE_BUSY):
			if waitErr := waitNamedPipe(pathPtr, 200); waitErr != nil {
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(50 * time.Millisecond):
				}
			}
		default:
			return nil, err
		}
	}
}
