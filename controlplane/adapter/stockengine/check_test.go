package stockengine

import (
	"strings"
	"testing"
)

func TestCheckDiagnosticsAreBoundedAndRedacted(t *testing.T) {
	var out checkOutput
	for _, s := range []string{strings.Repeat("x", 16000), "Proxy  [12", "] invalid password=secret"} {
		n, err := out.Write([]byte(s))
		if err != nil || n != len(s) || len(out) > 8192 {
			t.Fatal("invalid write")
		}
	}
	if got := out.category(); got != "proxy[12]" {
		t.Fatal(got)
	}
	for line, want := range map[string]string{
		"rules[7] invalid url": "rule[7]",
		"parse config error: rules[0] [GEOSITE,private,DIRECT] error: can't initial GeoSite: EOF": "geodata",
		"parse config error: rules[0] [RULE-SET,dw_private,DIRECT] error: parse rule provider":    "rule-provider",
		"bad MMDB":              "geodata",
		"proxy group[2] secret": "group[2]",
		"unknown secret":        "rejected",
	} {
		if got := checkOutput(line).category(); got != want {
			t.Fatalf("%q => %q, want %q", line, got, want)
		}
	}
}
