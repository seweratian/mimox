//go:build !unix

package engine

import "errors"

// dupTun refuses: no TUN is handed over as a descriptor here.
func dupTun(int) (int, error) { return 0, errors.ErrUnsupported }

func settleTun(int, int, bool) {}
