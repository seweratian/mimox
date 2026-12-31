//go:build mimox_openwrt

package stockengine

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/shared"
	"github.com/seweratian/mimox/controlplane/session"
)

func init() {
	preflightGateway = func(ctx context.Context, mihomo string, g *shared.Gateway) error {
		if !g.Tun || !needsGVisor(g.Stack) {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, mihomo, "-v")
		cmd.Env = engineEnvironment()
		out, err := cmd.Output()
		if err != nil {
			return fmt.Errorf("query mihomo build tags: %w", err)
		}
		return verifyStackSupport(out, g.Stack)
	}
	verifyGatewayInbound = func(ctx context.Context, d session.Deployment, g *shared.Gateway) error {
		if !g.Tun {
			return nil
		}
		// The ready probe passes only after mihomo tried the TUN inbound,
		// so this one read is final and needs no retry.
		state, err := shared.TCPController(d).TUN(ctx)
		if err != nil {
			return err
		}
		return verifyTUN(state, g.Stack)
	}
}

// sing-tun implements both stacks only with the with_gvisor build tag.
func needsGVisor(stack string) bool { return stack == "gvisor" || stack == "mixed" }

// verifyStackSupport reads `mihomo -v`. A build that does not identify itself
// as stock mihomo is left to the readback after the start.
func verifyStackSupport(version []byte, stack string) error {
	if !needsGVisor(stack) || !bytes.HasPrefix(version, []byte("Mihomo Meta ")) {
		return nil
	}
	for _, line := range strings.Split(string(version), "\n") {
		if tags, ok := strings.CutPrefix(strings.TrimSpace(line), "Use tags: "); ok {
			for _, tag := range strings.Split(tags, ",") {
				if strings.TrimSpace(tag) == "with_gvisor" {
					return nil
				}
			}
		}
	}
	return fmt.Errorf("当前 mihomo 编译时未包含 gVisor（with_gvisor），不能使用 TUN 协议栈 %s。请安装包含 gVisor 的原版 mihomo，或改用 system。", stack)
}

func verifyTUN(state shared.TUNState, stack string) error {
	if !state.Enable || state.Device != "mx-tun" || !strings.EqualFold(state.Stack, stack) {
		return fmt.Errorf("mihomo 未能启动 TUN 网卡 mx-tun（协议栈 %s）。请检查内核是否支持该协议栈以及 /dev/net/tun 权限。", stack)
	}
	return nil
}
