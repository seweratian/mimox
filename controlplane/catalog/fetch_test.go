package catalog

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchIgnoresNegativeSubscriptionUserinfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Subscription-Userinfo", "upload=-5; download=7; total=-1e3; expire=-1")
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
