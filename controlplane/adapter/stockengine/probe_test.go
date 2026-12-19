package stockengine

import (
	"net/http"
	"testing"
)

func TestParseExitReadsTheCityAsPlainText(t *testing.T) {
	for raw, want := range map[string]string{
		"Tokyo": "Tokyo", "Z%C3%BCrich": "Zürich", "Zürich": "Zürich", "S\xe3o Paulo": "São Paulo", "100% City": "100% City",
	} {
		h := http.Header{}
		h.Set("cf-meta-ip", "192.0.2.1")
		h.Set("cf-meta-city", raw)
		if got := parseExit(h, "").City; got != want {
			t.Errorf("city %q reads as %q, want %q", raw, got, want)
		}
	}
}
