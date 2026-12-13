//go:build android && cgo

package catalog

import (
	"net/url"

	_ "github.com/mattn/go-sqlite3"
)

// Use bionic's filesystem calls on Android. The Linux driver issues raw
// syscalls (including lstat on amd64) blocked by Android's app sandbox.
const sqliteDriver = "sqlite3"

func sqliteOptions() url.Values {
	return url.Values{"_foreign_keys": {"on"}, "_busy_timeout": {"5000"}}
}
