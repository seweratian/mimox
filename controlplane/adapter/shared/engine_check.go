package shared

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/session"
)

// EngineCheck turns what a stock engine printed when it rejected a config
// into a session.EngineCheckError: the category is read from the engine's
// error line, the message is that line with every credential taken out.
// The raw output goes no further than this function.
func EngineCheck(engine, version, stage string, exitCode int, output string, cause error) *session.EngineCheckError {
	reason := errorLine(output)
	return &session.EngineCheckError{Engine: engine, EngineVersion: version, ExitCode: exitCode, Stage: stage,
		Category: checkCategory(reason), SanitizedMessage: clipRunes(session.SanitizeEngineMessage(reason), 512), Err: cause}
}

var logMessage = regexp.MustCompile(`level=(?:error|fatal) msg="((?:[^"\\]|\\.)*)"`)

// errorLine picks the engine's reason: mihomo's last error log entry, or
// the last line that is not the closing "test failed" notice.
func errorLine(output string) string {
	if all := logMessage.FindAllStringSubmatch(output, -1); len(all) > 0 {
		last := all[len(all)-1][1]
		if text, err := strconv.Unquote(`"` + last + `"`); err == nil {
			return text
		}
		return last
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line != "" && !strings.HasSuffix(line, "test failed") {
			return line
		}
	}
	return ""
}

var configIndex = regexp.MustCompile(`(proxy group|proxy-group|proxies|proxy|rules?)(?:\s*\[([0-9]{1,7})\]|\s+([0-9]{1,7}):)`)

// checkCategory names what the engine rejected; an unmatched reason is
// "unknown", and the sanitized message still says why.
func checkCategory(reason string) string {
	s := strings.ToLower(reason)
	switch {
	case strings.Contains(s, "relay type was removed"), strings.Contains(s, "with relay type"):
		return "relay-unsupported"
	case strings.HasPrefix(strings.TrimPrefix(s, "parse config error: "), "dns"), strings.Contains(s, "nameserver"):
		return "dns-config"
	case strings.Contains(s, "parse rule provider"), strings.Contains(s, "rule-set"):
		return "rule-provider"
	case strings.Contains(s, "mmdb"), strings.Contains(s, "geosite"), strings.Contains(s, "geoip"):
		return "geodata"
	}
	if m := configIndex.FindStringSubmatch(s); m != nil {
		index := m[2] + m[3]
		switch m[1] {
		case "proxy", "proxies":
			return "proxy[" + index + "]"
		case "rule", "rules":
			return "rule[" + index + "]"
		default:
			return "group[" + index + "]"
		}
	}
	switch {
	case strings.Contains(s, "address already in use"), strings.Contains(s, "only one usage"):
		return "port-in-use"
	case strings.Contains(s, "proxygroup"), strings.Contains(s, "proxy group"), strings.Contains(s, "proxy-group"):
		return "group"
	}
	return "unknown"
}

func clipRunes(text string, n int) string {
	if r := []rune(text); len(r) > n {
		return string(r[:n])
	}
	return text
}
