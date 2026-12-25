package policy

import "fmt"

// Explain tells the user why the named node cannot run and what to do. A
// locked node always has the other backend left: DecideEngine reports one
// with neither as no_runnable_backend.
func (e EngineIssue) Explain(node string) string {
	var description, backend, action string
	switch {
	case e.Refused():
		description = fmt.Sprintf("节点「%s」只能由 Xray 运行，但%s，已跳过", node, *e.Field)
		backend, action = "无", "换用其他节点，或请服务商为它开启 TLS"
	case e.Code == "no_runnable_backend":
		description = fmt.Sprintf("节点「%s」既没有 mihomo 配置也没有 Xray 出站，没有后端能运行它", node)
		backend, action = "无", "删除这个节点后重新导入"
	case e.Backend == "mihomo":
		description = fmt.Sprintf("节点「%s」锁定由 mihomo 运行，但 mihomo 不能运行它", node)
		backend, action = "mihomo", "把节点改为 Xray 或自动运行"
	default:
		description = fmt.Sprintf("节点「%s」锁定由 Xray 运行，但它没有可用的 Xray 出站", node)
		if e.Field != nil {
			description = fmt.Sprintf("节点「%s」锁定由 Xray 运行，但 Xray 不能运行它当前的参数（%s）", node, *e.Field)
		}
		backend, action = "Xray", "把节点改为 mihomo 或自动运行，或改回 Xray 支持的参数"
	}
	return fmt.Sprintf("%s\n后端：%s　阶段：检查节点\n建议：%s", description, backend, action)
}
