package shared

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEngineCheckCategoryAndMessage(t *testing.T) {
	for output, want := range map[string]string{
		// mihomo v1.19.34 -t output, as it prints it.
		"time=\"t\" level=info msg=\"Start initial configuration in progress\"\ntime=\"t\" level=error msg=\"proxy group[0]: G: 'Missing' not found\"\nconfiguration file c.yaml test failed": "group[0]",
		`level=error msg="proxy 3: ss: unsupported cipher: password=hunter2"`:                             "proxy[3]",
		`level=error msg="rules[7] [DOMAIN,x,Nowhere] error: proxy [Nowhere] not found"`:                  "rule[7]",
		`level=error msg="loop is detected in ProxyGroup, please check following ProxyGroups: [A B]"`:     "group",
		`level=error msg="proxy group G: the duplicate name"`:                                             "group",
		`level=error msg="if DNS configuration is turned on, NameServer cannot be empty"`:                 "dns-config",
		`level=error msg="dns.fake-ip-filter[0] [RULE-SET,x] error: rule-set 'x' not found"`:              "dns-config",
		`level=error msg="proxy 0: relay type was removed, use dialer-proxy"`:                             "relay-unsupported",
		`level=error msg="rules[0] [GEOSITE,private,DIRECT] error: can't initial GeoSite: EOF"`:           "geodata",
		`level=error msg="rules[0] [RULE-SET,dw_private,DIRECT] error: parse rule provider"`:              "rule-provider",
		`level=error msg="start mixed: listen tcp 127.0.0.1:7890: bind: address already in use"`:          "port-in-use",
		"Failed to start: main: failed to load config files: [xray.json] > infra/conf: invalid user id\n": "rejected",
		"": "rejected",
	} {
		got := EngineCheck("mihomo", "v1.19.34", "preflight", 1, output, nil)
		if got.Category != want {
			t.Errorf("%q => %q, want %q", output, got.Category, want)
		}
		if strings.Contains(got.SanitizedMessage, "hunter2") || strings.Contains(got.SanitizedMessage, "level=") ||
			strings.Contains(got.SanitizedMessage, "test failed") {
			t.Errorf("%q => message %q", output, got.SanitizedMessage)
		}
	}
	cause := errors.New("exit status 1")
	got := EngineCheck("Xray", "v1.260327.0", "preflight", 23,
		"Failed to start: main: failed to load config files: [xray.json] > id: 1b671a64-40d5-491e-99b0-da01ff1f3341 invalid\n", cause)
	if got.Engine != "Xray" || got.EngineVersion != "v1.260327.0" || got.ExitCode != 23 || got.Stage != "preflight" || !errors.Is(got, cause) ||
		got.SanitizedMessage != "Failed to start: main: failed to load config files: [xray.json] > id: <redacted> invalid" {
		t.Fatalf("%+v", got)
	}
	if long := EngineCheck("mihomo", "", "preflight", 1, strings.Repeat("界", 2000), nil); len(long.SanitizedMessage) != 2048-2048%3 || !utf8.ValidString(long.SanitizedMessage) {
		t.Fatal("message not clipped")
	}
}
