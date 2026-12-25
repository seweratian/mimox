package policy

import (
	"slices"

	"github.com/seweratian/mimox/controlplane/catalog"
)

const (
	// TemplatePrimaryGroup is the single known entry select group emitted by
	// MimoX's built-in rule templates (catalog.IsRuleTemplate), the group
	// that chooses their exit. Profiles with their own or borrowed rules
	// never have it from MimoX.
	TemplatePrimaryGroup = mainName

	mainName     = "节点选择"
	autoName     = "自动选择"
	fallbackName = "故障转移"
	aiName       = "AI 服务"
	googleName   = "谷歌服务"
	mediaName    = "国际流媒体"
	telegramName = "电报消息"
	directName   = "国内直连"
)

// Template expands a persisted rule template using this profile's own nodes.
func Template(source string, nodes []catalog.Node) ([]catalog.Group, []string, map[string]catalog.Config) {
	const testURL = "https://www.gstatic.com/generate_204"
	var all, live []catalog.Member
	for _, n := range nodes {
		all = append(all, nodeRef(n.ID))
		if !n.Stale {
			live = append(live, nodeRef(n.ID))
		}
	}
	var autoMembers []catalog.Member
	if len(live) > 0 {
		autoMembers = []catalog.Member{groupRef(autoName), groupRef(fallbackName)}
	}
	mainMembers := append(slices.Clone(autoMembers), all...)
	mainMembers = append(mainMembers, builtInRef("DIRECT"))
	groups := []catalog.Group{{Name: mainName, Spec: catalog.Config{"type": "select"}, Members: mainMembers}}
	if len(live) > 0 {
		groups = append(groups,
			catalog.Group{Name: autoName, Spec: catalog.Config{"type": "url-test", "url": testURL, "interval": 300, "tolerance": 50, "lazy": true}, Members: live},
			catalog.Group{Name: fallbackName, Spec: catalog.Config{"type": "fallback", "url": testURL, "interval": 300}, Members: live})
	}
	private := []string{"GEOSITE,private,DIRECT", "GEOIP,private,DIRECT,no-resolve"}
	google := []string{"DOMAIN-SUFFIX,google.cn," + mainName, "DOMAIN-SUFFIX,g.cn," + mainName, "GEOSITE,google," + mainName}
	var ads []string
	switch source {
	case "template:global":
		return groups, []string{"MATCH," + mainName}, nil
	case "template:fine":
		for _, name := range []string{aiName, googleName, mediaName, telegramName} {
			members := append([]catalog.Member{groupRef(mainName)}, autoMembers...)
			members = append(members, all...)
			members = append(members, builtInRef("DIRECT"))
			groups = append(groups, catalog.Group{Name: name, Spec: catalog.Config{"type": "select"}, Members: members})
		}
		groups = append(groups, catalog.Group{Name: directName, Spec: catalog.Config{"type": "select"}, Members: []catalog.Member{builtInRef("DIRECT"), groupRef(mainName)}})
		providers := map[string]catalog.Config{}
		for _, name := range []string{"private", "privateip", "ai", "media", "mediaip", "telegramip", "proxy", "cn", "cnip"} {
			behavior := "domain"
			switch name {
			case "privateip", "mediaip", "telegramip", "cnip":
				behavior = "ipcidr"
			}
			providers["dw_"+name] = catalog.Config{
				"type": "http", "behavior": behavior, "format": "mrs", "interval": 86400,
				"url":  "https://fastly.jsdelivr.net/gh/DustinWin/ruleset_geodata@mihomo-ruleset/" + name + ".mrs",
				"path": "./ruleset/dw-" + name + ".mrs",
			}
		}
		return groups, []string{
			"RULE-SET,dw_private,DIRECT",
			"RULE-SET,dw_privateip,DIRECT,no-resolve",
			"RULE-SET,dw_ai," + aiName,
			"DOMAIN-SUFFIX,google.cn," + googleName,
			"DOMAIN-SUFFIX,g.cn," + googleName,
			"DOMAIN-SUFFIX,googleapis.cn," + googleName,
			"DOMAIN-SUFFIX,xn--ngstr-lra8j.com," + googleName,
			"GEOSITE,google," + googleName,
			"RULE-SET,dw_media," + mediaName,
			"RULE-SET,dw_mediaip," + mediaName + ",no-resolve",
			"RULE-SET,dw_telegramip," + telegramName + ",no-resolve",
			"RULE-SET,dw_proxy," + mainName,
			"RULE-SET,dw_cn," + directName,
			"RULE-SET,dw_cnip," + directName,
			"MATCH," + mainName,
		}, providers
	case "template:gfw":
		// Telegram connects to bare addresses, which no domain list has.
		return groups, slices.Concat(private, google, []string{
			"GEOSITE,gfw," + mainName,
			"GEOIP,telegram," + mainName + ",no-resolve",
			"MATCH,DIRECT",
		}), nil
	case "template:bypass_cn_adblock":
		ads = []string{"GEOSITE,category-ads-all,REJECT"}
	}
	return groups, slices.Concat(private, ads, google, []string{
		"GEOSITE,geolocation-!cn," + mainName,
		"GEOSITE,cn,DIRECT",
		"GEOIP,cn,DIRECT",
		"MATCH," + mainName,
	}), nil
}
