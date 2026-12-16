package catalog

import "strings"

// ValidUserRule checks only the form of a hand-written rule (§5.3 ⑤): one
// line, a type, a payload unless it is MATCH, and a target, with mihomo's
// trailing no-resolve / src options allowed. Whether the type, payload and
// target mean anything is the engine's to say when it checks the config;
// target resolution belongs to compilation because groups can come from
// borrowed profiles.
func ValidUserRule(raw string) bool {
	if !cleanLabel(raw) {
		return false
	}
	fields := strings.Split(strings.TrimSpace(raw), ",")
	for len(fields) > 2 {
		if opt := strings.TrimSpace(fields[len(fields)-1]); opt != "no-resolve" && opt != "src" {
			break
		}
		fields = fields[:len(fields)-1]
	}
	for _, f := range fields {
		if strings.TrimSpace(f) == "" {
			return false
		}
	}
	if strings.EqualFold(strings.TrimSpace(fields[0]), "MATCH") {
		return len(fields) == 2
	}
	return len(fields) >= 3
}
