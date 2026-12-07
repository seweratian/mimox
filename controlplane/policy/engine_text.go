package policy

import (
	"fmt"
	"slices"
	"strings"
)

// Explain formats an engine issue using the legacy Chinese compiler messages.
func (e EngineIssue) Explain(node string) string {
	backend := e.Backend
	if backend == "xray" {
		backend = "Xray"
	}
	stage := "检查节点"
	switch e.Stage {
	case "preflight":
		stage = "启动前检查"
	case "start":
		stage = "启动"
	}
	var description, action string
	hasMihomo := slices.Contains(e.Usable, "mihomo")
	switch e.Code {
	case "engine_unsupported":
		if e.Backend == "xray" {
			if e.Field == nil {
				description = fmt.Sprintf("节点「%s」锁定由 Xray 运行，但它没有可用的 Xray 出站", node)
			} else {
				description = fmt.Sprintf("节点「%s」锁定由 Xray 运行，但 Xray 不能运行它当前的参数（%s）", node, *e.Field)
			}
			action = "改回 Xray 支持的参数：现在没有其他后端能运行这个节点"
			if hasMihomo {
				action = "把节点改为 mihomo 或自动运行，或改回 Xray 支持的参数"
			}
		} else {
			description = fmt.Sprintf("节点「%s」锁定由 %s 运行，但 %s 不能运行它", node, backend, backend)
			action = "现在没有后端能运行这个节点：安装带 Xray 插件的版本，再把节点改为 Xray 或自动运行"
			if slices.Contains(e.Usable, "xray") {
				action = "把节点改为 Xray 或自动运行"
			}
		}
	case "plugin_missing":
		description = fmt.Sprintf("节点「%s」需要 Xray 插件运行，但本机没有安装", node)
		action = "安装带 Xray 插件的版本：只有 Xray 能运行这个节点"
		if hasMihomo {
			action = "安装带 Xray 插件的版本，或把节点改为 mihomo 运行"
		}
	case "plugin_incompatible":
		resource := "?"
		if e.Resource != nil {
			resource = *e.Resource
		}
		description = fmt.Sprintf("节点「%s」需要兼容版本的 Xray 插件，但本机版本（%s）不兼容", node, resource)
		action = "更新带兼容 Xray 插件的版本：只有 Xray 能运行这个节点"
		if hasMihomo {
			action = "更新带兼容 Xray 插件的版本，或把节点改为 mihomo 运行"
		}
	case "plugin_version_unknown":
		description = "无法识别 Xray 插件版本，已按兼容模式运行；如遇节点异常请更新 Xray 插件"
		action = "更新带兼容 Xray 插件的版本以确保完全支持"
	case "local_port_unavailable":
		resource := "null"
		if e.Resource != nil {
			resource = *e.Resource
		}
		if e.Backend == "mihomo" {
			description = fmt.Sprintf("本机代理端口 %s 无法监听（可能被其他程序占用）", resource)
			action = "在设置里更换代理端口，或关闭占用该端口的程序后重试"
		} else {
			description = fmt.Sprintf("节点「%s」的 Xray 本机端口 %s 无法监听（可能被其他程序占用）", node, resource)
			action = "再试一次，MimoX 会换一个端口"
		}
	case "outbound_invalid":
		description = fmt.Sprintf("节点「%s」的 Xray 出站没有通过 Xray 插件的检查", node)
		action = "检查这个节点的 Xray 参数"
	case "no_runnable_backend":
		description = fmt.Sprintf("节点「%s」既没有 mihomo 配置也没有 Xray 出站，没有后端能运行它", node)
		backend = "无"
		action = "删除这个节点后重新导入"
	default:
		description = e.Code
	}
	lines := []string{description, fmt.Sprintf("后端：%s　阶段：%s", backend, stage)}
	if e.Resource != nil {
		lines = append(lines, "资源："+*e.Resource)
	}
	return strings.Join(append(lines, "建议："+action), "\n")
}
