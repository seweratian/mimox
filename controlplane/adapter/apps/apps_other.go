//go:build !windows && !linux && !darwin

package apps

import "context"

func scan(ctx context.Context, o ScanOptions) (Result, error) {
	return Result{Supported: false, Apps: []AppEntry{}}, ctx.Err()
}
