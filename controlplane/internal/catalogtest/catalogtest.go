// Package catalogtest holds fixtures for tests that need a filled catalog.
package catalogtest

import (
	"context"
	"database/sql"
	"testing"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// Content is a subscription server that always answers with these bytes.
type Content []byte

func (c Content) Fetch(context.Context, catalog.FetchRequest) (catalog.FetchResult, error) {
	return catalog.FetchResult{Body: c}, nil
}

// LocalYAML makes a local profile with one node.
func LocalYAML(t testing.TB, store *catalog.Store, name string) int64 {
	t.Helper()
	id, _, err := store.CreateLocalYAML(t.Context(), name, []byte("proxies: [{name: A, type: ss, server: fixture.invalid, port: 443, cipher: aes-128-gcm, password: fixture}]\n"), catalog.RefreshOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// BumpEpoch moves the catalog to its next epoch, as a restore does.
func BumpEpoch(t testing.TB, store *catalog.Store) {
	t.Helper()
	if err := store.Write(t.Context(), func(tx *sql.Tx) error { return catalog.BumpEpoch(t.Context(), tx) }); err != nil {
		t.Fatal(err)
	}
}
