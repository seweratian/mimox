//go:build mimox_openwrt

package stockengine

import (
	"context"
	"fmt"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

// The ready listener confirms startup, even if a remote rule set never
// loaded. Check the owned controller before replay or committing the cache.
func init() {
	checkRuleResources = func(ctx context.Context, d session.Deployment) error {
		providers, err := shared.RuleProviders(ctx, shared.TCPController(d))
		if err != nil {
			return fmt.Errorf("cannot verify rule resources: %w", err)
		}
		return verifyRuleResources(providers)
	}
}

func verifyRuleResources(providers []session.RuleProvider) error {
	for _, p := range providers {
		if p.VehicleType == "http" && p.RuleCount == 0 && p.UpdatedAt.IsZero() {
			return fmt.Errorf("远程规则集 %.120q 未加载，缺少可用缓存。请检查网络或规则源后重试。", p.Name)
		}
	}
	return nil
}
