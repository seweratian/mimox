package catalog

import (
	"net/netip"
	"regexp"
	"strconv"
	"strings"
)

// ValidUserRule checks the editable rule grammar. Target resolution belongs
// to compilation because groups can come from borrowed profiles.
func ValidUserRule(raw string) bool {
	if !cleanLabel(raw) {
		return false
	}
	kind, rest, ok := strings.Cut(strings.TrimSpace(raw), ",")
	if !ok {
		return false
	}
	kind = strings.ToUpper(kind)
	if kind == "MATCH" {
		return cleanLabel(rest) && !strings.Contains(rest, ",")
	}
	payload, tail, ok := strings.Cut(rest, ",")
	if kind == "AND" || kind == "OR" || kind == "NOT" {
		end := strings.LastIndex(rest, "),")
		if end < 0 {
			return false
		}
		payload, tail, ok = rest[:end+1], rest[end+2:], true
	}
	if !ok || !validPredicate(kind, strings.TrimSpace(payload), 0) {
		return false
	}
	target, opts, has := strings.Cut(tail, ",")
	if !cleanLabel(target) {
		return false
	}
	if has {
		for opt := range strings.SplitSeq(opts, ",") {
			switch strings.TrimSpace(opt) {
			case "no-resolve", "src":
			default:
				return false
			}
		}
	}
	return true
}

func validPredicate(kind, value string, depth int) bool {
	if strings.TrimSpace(value) == "" || depth > 16 {
		return false
	}
	switch kind {
	case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD", "DOMAIN-WILDCARD", "GEOSITE", "GEOIP", "SRC-GEOIP", "IP-ASN", "SRC-IP-ASN", "IP-SUFFIX", "SRC-IP-SUFFIX", "IN-TYPE", "IN-USER", "IN-NAME", "PROCESS-PATH", "PROCESS-NAME", "PROCESS-NAME-WILDCARD", "PROCESS-PATH-WILDCARD", "UID", "RULE-SET", "DSCP":
		return true
	case "SRC-PORT", "DST-PORT", "IN-PORT":
		for span := range strings.SplitSeq(value, "/") {
			first, last, ranged := strings.Cut(span, "-")
			lo, err := strconv.ParseUint(first, 10, 16)
			if err != nil || lo == 0 {
				return false
			}
			if ranged {
				hi, err := strconv.ParseUint(last, 10, 16)
				if err != nil || hi < lo {
					return false
				}
			}
		}
		return true
	case "NETWORK":
		return strings.EqualFold(value, "tcp") || strings.EqualFold(value, "udp")
	case "IP-CIDR", "IP-CIDR6", "SRC-IP-CIDR", "SRC-IP-CIDR6":
		_, err := netip.ParsePrefix(value)
		return err == nil
	case "DOMAIN-REGEX", "PROCESS-NAME-REGEX", "PROCESS-PATH-REGEX":
		_, err := regexp.Compile(value)
		return err == nil
	case "AND", "OR", "NOT":
		if !strings.HasPrefix(value, "((") || !strings.HasSuffix(value, "))") {
			return false
		}
		body := value[1 : len(value)-1]
		start, level, count := 0, 0, 0
		for i, c := range body {
			switch c {
			case '(':
				level++
			case ')':
				level--
			}
			if level < 0 {
				return false
			}
			if level == 0 && c == ')' {
				if body[start] != '(' || start >= i {
					return false
				}
				k, v, ok := strings.Cut(body[start+1:i], ",")
				if !ok || !validPredicate(strings.ToUpper(k), v, depth+1) {
					return false
				}
				count++
				if i+1 < len(body) && body[i+1] != ',' {
					return false
				}
				start = i + 2
			}
		}
		return level == 0 && start == len(body)+1 && (kind == "NOT" && count == 1 || kind != "NOT" && count >= 2)
	}
	return false
}
