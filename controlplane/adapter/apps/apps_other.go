//go:build !windows

package apps

import "context"

func scan(ctx context.Context, o ScanOptions) (Result, error) {
	return Result{Supported: false, Apps: []AppEntry{}}, ctx.Err()
}
