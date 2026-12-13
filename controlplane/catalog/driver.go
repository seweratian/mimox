//go:build !android || !cgo

package catalog

import (
	"net/url"

	_ "modernc.org/sqlite"
)

const sqliteDriver = "sqlite"

func sqliteOptions() url.Values {
	return url.Values{"_pragma": {"foreign_keys(ON)", "busy_timeout(5000)"}}
}
