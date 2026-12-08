//go:build !windows && !unix

package capture

import "os"

func tryLockFile(*os.File) (bool, error) { return true, nil }
func unlockFile(*os.File) error { return nil }
