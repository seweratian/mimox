package stockengine

import (
	"strings"
	"testing"
)

func TestCheckOutputIsBounded(t *testing.T) {
	var out checkOutput
	for _, s := range []string{strings.Repeat("x", 16000), "Proxy  [12", "] invalid password=secret"} {
		n, err := out.Write([]byte(s))
		if err != nil || n != len(s) || len(out) > 8192 {
			t.Fatal("invalid write")
		}
	}
	if !strings.HasSuffix(string(out), "Proxy  [12] invalid password=secret") {
		t.Fatal("lost the tail")
	}
}
