// Package apps provides a local program picker without launching programs.
package apps

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
	"sync"
	"unicode"
)

type AppEntry struct {
	Name      string `json:"name"`
	Publisher string `json:"publisher"`
	Dir       string `json:"dir"`
	Exe       string `json:"exe"`
	Icon      string `json:"icon"`
	Game      bool   `json:"game"`
	Source    string `json:"source"`
}

type ScanOptions struct {
	Kind         string
	IncludeIcons bool
	MaxEntries   int
}

type Result struct {
	Supported bool       `json:"supported"`
	Apps      []AppEntry `json:"apps"`
}

const maxEntries = 1024

func Scan(ctx context.Context, o ScanOptions) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if o.MaxEntries <= 0 || o.MaxEntries > maxEntries {
		o.MaxEntries = maxEntries
	}
	if o.Kind == "" {
		o.Kind = "all"
	}
	if o.Kind != "all" && o.Kind != "installed" && o.Kind != "running" {
		return Result{}, errors.New("invalid scan kind")
	}
	return scan(ctx, o)
}

var (
	vdfPath     = regexp.MustCompile(`(?i)"path"\s+"([^"]+)"`)
	acfName     = regexp.MustCompile(`(?i)"name"\s+"([^"]+)"`)
	acfDir      = regexp.MustCompile(`(?i)"installdir"\s+"([^"]+)"`)
	steamSkipID = regexp.MustCompile(`(?i)steamworks common redistributables|proton|steam linux runtime`)
)

// Use drive-qualified paths only. Reject network/device paths and ambiguous
// Windows components before touching the filesystem.
func localPath(raw, systemRoot string) string {
	s := strings.ReplaceAll(strings.Trim(strings.TrimSpace(raw), `"`), `\`, "/")
	if len(s) > 32767 || len(s) < 4 || s[1:3] != ":/" || !(s[0] >= 'A' && s[0] <= 'Z' || s[0] >= 'a' && s[0] <= 'z') || strings.ContainsAny(s[2:], `:*?"<>|`) || strings.ContainsFunc(s, unicode.IsControl) {
		return ""
	}
	for part := range strings.SplitSeq(s[3:], "/") {
		if part != "." && part != ".." && strings.TrimRight(part, " .") != part {
			return ""
		}
	}
	s = s[:2] + path.Clean(s[2:])
	lower := strings.ToLower(s) + "/"
	root := strings.TrimRight(strings.ToLower(strings.ReplaceAll(systemRoot, `\`, "/")), "/")
	if len(s) <= 3 || strings.Contains(lower, "/windows/") || strings.Contains(lower, "/package cache/") || root != "" && strings.HasPrefix(lower, root+"/") {
		return ""
	}
	return strings.ReplaceAll(s, "/", `\`)
}

func steamLibraries(root string, data []byte) []string {
	libs := []string{root}
	for _, m := range vdfPath.FindAllSubmatch(data, 128) {
		libs = append(libs, string(m[1]))
	}
	out := []string{}
	seen := map[string]bool{}
	for _, v := range libs {
		p := localPath(v, "")
		k := strings.ToLower(p)
		if p != "" && !seen[k] {
			out = append(out, p)
			seen[k] = true
		}
	}
	return out
}

func steamEntry(lib string, data []byte) AppEntry {
	n, d := acfName.FindSubmatch(data), acfDir.FindSubmatch(data)
	if n == nil || d == nil || steamSkipID.Match(n[1]) || strings.ContainsAny(string(d[1]), `\/:`) || strings.Trim(string(d[1]), " .") == "" {
		return AppEntry{}
	}
	return AppEntry{Name: string(n[1]), Dir: localPath(lib+`\steamapps\common\`+string(d[1]), ""), Publisher: "Steam", Source: "steam", Game: true}
}

func epicEntry(data []byte) AppEntry {
	var m struct{ DisplayName, InstallLocation, LaunchExecutable string }
	if json.Unmarshal(data, &m) != nil {
		return AppEntry{}
	}
	dir := localPath(m.InstallLocation, "")
	if dir == "" || m.DisplayName == "" {
		return AppEntry{}
	}
	a := AppEntry{Name: m.DisplayName, Dir: dir, Publisher: "Epic Games", Source: "epic", Game: true}
	if m.LaunchExecutable != "" {
		exe := localPath(dir+`\`+m.LaunchExecutable, "")
		if !strings.HasPrefix(strings.ToLower(exe), strings.ToLower(dir)+`\`) {
			return AppEntry{}
		}
		a.Exe = exe
	}
	return a
}

func runningEntry(exe, root string) AppEntry {
	p := localPath(exe, root)
	i := strings.LastIndex(p, `\`)
	if i < 3 || !strings.HasSuffix(strings.ToLower(p), ".exe") {
		return AppEntry{}
	}
	return AppEntry{Name: p[i+1:], Exe: p, Dir: p[:i], Source: "running"}
}

// Installed apps share a folder entry. Distinct running executables in one
// folder must remain independently selectable.
func aggregate(items []AppEntry, root string, max int) []AppEntry {
	out := []AppEntry{}
	dirs := map[string]int{}
	exes := map[string]bool{}
	for _, a := range items {
		if len(out) >= max {
			break
		}
		a.Dir = localPath(a.Dir, root)
		a.Exe = localPath(a.Exe, root)
		if a.Dir == "" || a.Name == "" || len(a.Name) > 4096 || len(a.Publisher) > 4096 {
			continue
		}
		dir, exe := strings.ToLower(a.Dir), strings.ToLower(a.Exe)
		if a.Source == "running" {
			if exe == "" || exes[exe] {
				continue
			}
		} else {
			if i, ok := dirs[dir]; ok {
				if out[i].Exe == "" && exe != "" {
					out[i].Exe = a.Exe
					exes[exe] = true
				}
				continue
			}
			dirs[dir] = len(out)
		}
		if exe != "" {
			exes[exe] = true
		}
		out = append(out, a)
	}
	return out
}

// Each worker owns one entry at a time. Join all workers before reusing the slice.
func visit(ctx context.Context, items []AppEntry, fn func(*AppEntry)) {
	var wg sync.WaitGroup
	jobs := make(chan *AppEntry)
	for range min(8, len(items)) {
		wg.Go(func() {
			for item := range jobs {
				if ctx.Err() != nil {
					return
				}
				fn(item)
			}
		})
	}
	defer wg.Wait()
	defer close(jobs)
	for i := range items {
		select {
		case jobs <- &items[i]:
		case <-ctx.Done():
			return
		}
	}
}
