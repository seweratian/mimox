//go:build linux || darwin

package apps

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
)

// scan lists installed programs and the running ones that this user may
// read. Dir is set when the program has a folder of its own, so a rule can
// cover all of it; a program in a shared folder such as /usr/bin has only
// Exe. No icons: they need each desktop's icon theme.
func scan(ctx context.Context, o ScanOptions) (Result, error) {
	var items []AppEntry
	if o.Kind != "running" {
		items = installed(ctx)
	}
	if o.Kind != "installed" {
		for _, exe := range running(ctx) {
			items = append(items, AppEntry{Name: filepath.Base(exe), Dir: filepath.Dir(exe), Exe: exe, Source: "running"})
		}
	}
	out := []AppEntry{}
	seen := map[string]bool{}
	for _, a := range items {
		key := a.Source + "\x00" + a.Dir + "\x00" + a.Exe
		if a.Source != "running" && a.Dir != "" {
			key = a.Dir
		}
		if seen[key] || a.Name == "" || len(a.Name) > 4096 || len(out) >= o.MaxEntries {
			continue
		}
		seen[key] = true
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return Result{Supported: true, Apps: out}, ctx.Err()
}
