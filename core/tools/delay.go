package tools

import (
	"context"
	"math"
	"time"
)

// Delay tests proxy target without a running core (SPEC F-PRX-3 while
// disconnected): it is built with its fronts from their mihomo specs and
// fetches url once. A proxy that cannot be built or does not answer in time
// gets -1.
func Delay(proxies []map[string]any, target, url string, timeout time.Duration) int {
	p, closeAll, err := build(proxies, target)
	if err != nil {
		return -1
	}
	defer closeAll()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if ms, err := p.URLTest(ctx, url, nil); err == nil && ms > 0 {
		return int(ms)
	}
	return -1
}

// wholeNumbersToInt turns the float64s that encoding/json makes of every
// number back into ints where they are whole. mihomo's decoder writes a
// float64 into a string field as "3E+01" (hop-interval: 30 then fails as
// "invalid range"); the YAML path the running core uses keeps ints.
func wholeNumbersToInt(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = wholeNumbersToInt(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = wholeNumbersToInt(e)
		}
		return out
	case float64:
		if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
			return int64(x)
		}
	}
	return v
}
