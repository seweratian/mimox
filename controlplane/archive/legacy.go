package archive

import "encoding/json"

// retiredColumns are what 3.0.x stored and nothing reads any more. Archives
// keep schema 6 without them: every column left has the meaning it had, so
// 3.0.x can restore a new archive and fills these with its defaults.
var retiredColumns = map[string][]string{
	"profiles":        {"webPageUrl", "isActive"},
	"nodes":           {"sourceRaw", "caps", "lastDelayMs", "lastTestedAt"},
	"providers":       {"cacheRelPath"},
	"proxifier_rules": {"protocols", "targetProfileId", "targetGroup"},
}

// upgradeRows brings the rows of a 3.0.x archive to the present columns, as
// the catalog's own migration does: a process rule that forced a policy
// group or one protocol is left as a disabled plain rule.
func upgradeRows(tables map[string][]map[string]any) {
	for _, rule := range tables["proxifier_rules"] {
		protocols, ok := rule["protocols"]
		forced := rule["action"] == "force_group"
		if forced {
			rule["action"] = "follow_rules"
		}
		if forced || ok && protocols != "tcp,udp" {
			rule["enabled"] = json.Number("0")
		}
	}
	for table, columns := range retiredColumns {
		for _, row := range tables[table] {
			for _, column := range columns {
				delete(row, column)
			}
		}
	}
}
