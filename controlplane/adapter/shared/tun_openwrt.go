//go:build mimox_openwrt

package shared

import (
	"context"
	"fmt"
	"net/http"
)

// TUNState is the TUN inbound the engine reports. Stock mihomo clears Enable
// when the device or its stack failed to start, and keeps running.
type TUNState struct {
	Enable bool   `json:"enable"`
	Device string `json:"device"`
	Stack  string `json:"stack"`
}

// TUN reads back the TUN inbound.
func (c Controller) TUN(ctx context.Context) (TUNState, error) {
	var cfg struct {
		TUN TUNState `json:"tun"`
	}
	if err := c.request(ctx, http.MethodGet, "/configs", nil, &cfg); err != nil {
		return TUNState{}, fmt.Errorf("read back mihomo TUN: %w", err)
	}
	return cfg.TUN, nil
}
