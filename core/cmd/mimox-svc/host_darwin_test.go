package main

import (
	"strings"
	"testing"
)

func TestElevatedQuotesThePath(t *testing.T) {
	got := strings.Join(elevated([]string{`/Apps/It's "X"/mimox-svc`, "uninstall"}), " ")
	want := `do shell script "'/Apps/It'\\''s \"X\"/mimox-svc' 'uninstall'" with administrator privileges`
	if !strings.HasSuffix(got, want) {
		t.Fatalf("%s", got)
	}
}
