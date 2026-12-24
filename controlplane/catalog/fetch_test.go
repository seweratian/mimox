package catalog

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchReadsTheWebsite(t *testing.T) {
	var header string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("profile-web-page-url", header)
		_, _ = w.Write([]byte("proxies: []"))
	}))
	defer srv.Close()
	for value, want := range map[string]string{
		" https://panel.invalid/user ": "https://panel.invalid/user",
		"javascript:alert(1)":          "",
		"file:///etc/passwd":           "",
		"panel.invalid":                "",
		"":                             "",
	} {
		header = value
		got, err := HTTPFetcher{}.Fetch(t.Context(), FetchRequest{URL: srv.URL})
		if err != nil {
			t.Fatal(err)
		}
		if (got.WebPage == nil) != (want == "") || got.WebPage != nil && *got.WebPage != want {
			t.Errorf("website %q = %v, want %q", value, got.WebPage, want)
		}
	}
}

func TestFetchIgnoresNegativeSubscriptionUserinfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=-5; download=7; total=-0.5; expire=-1")
		_, _ = w.Write([]byte("proxies: []"))
	}))
	defer srv.Close()
	got, err := HTTPFetcher{}.Fetch(t.Context(), FetchRequest{URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if got.Upload != nil || got.Total != nil || got.Expire != nil || got.Download == nil || *got.Download != 7 {
		t.Fatalf("userinfo: upload %v download %v total %v expire %v", got.Upload, got.Download, got.Total, got.Expire)
	}
}
