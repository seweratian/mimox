package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const lockTimeout = 15 * time.Second
const lockPoll = 20 * time.Millisecond

var (
	pathLocksMu sync.Mutex
	pathLocks   = map[string]chan struct{}{}
)

func pathLock(path string) chan struct{} {
	key, err := filepath.Abs(path)
	if err != nil {
		key = filepath.Clean(path)
	}
	pathLocksMu.Lock()
	defer pathLocksMu.Unlock()
	lock := pathLocks[key]
	if lock == nil {
		lock = make(chan struct{}, 1)
		pathLocks[key] = lock
	}
	return lock
}

func lock(ctx context.Context, path string) (func() error, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	deadline := time.Now().Add(lockTimeout)
	local := pathLock(path)
	timer := time.NewTimer(time.Until(deadline))
	defer timer.Stop()
	select {
	case local <- struct{}{}:
	case <-timer.C:
		return nil, errors.New("system proxy operation is busy")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	release := func() { <-local }
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		release()
		return nil, fmt.Errorf("open system proxy lock: %w", err)
	}
	for {
		ok, err := tryLockFile(file)
		if err != nil {
			_ = file.Close()
			release()
			return nil, fmt.Errorf("lock system proxy receipt: %w", err)
		}
		if ok {
			break
		}
		left := time.Until(deadline)
		if left <= 0 {
			_ = file.Close()
			release()
			return nil, errors.New("system proxy operation is busy")
		}
		poll := time.NewTimer(min(lockPoll, left))
		select {
		case <-poll.C:
		case <-ctx.Done():
			poll.Stop()
			_ = file.Close()
			release()
			return nil, ctx.Err()
		}
	}
	return func() error {
		unlockErr := unlockFile(file)
		closeErr := file.Close()
		release()
		return errors.Join(unlockErr, closeErr)
	}, nil
}
