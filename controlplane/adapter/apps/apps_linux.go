package apps

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Folders many programs share: a rule must not cover them whole.
var sharedDirs = []string{"/bin", "/sbin", "/usr/bin", "/usr/sbin", "/usr/local/bin", "/usr/games", "/usr/lib", "/opt"}

// installed reads the desktop's menu entries.
func installed(ctx context.Context) []AppEntry {
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		home, _ := os.UserHomeDir()
		data = filepath.Join(home, ".local/share")
	}
	dirs := os.Getenv("XDG_DATA_DIRS")
	if dirs == "" {
		dirs = "/usr/local/share:/usr/share"
	}
	var out []AppEntry
	for _, dir := range append([]string{data}, filepath.SplitList(dirs)...) {
		files, _ := filepath.Glob(filepath.Join(dir, "applications", "*.desktop"))
		for _, file := range files {
			if ctx.Err() != nil {
				return out
			}
			if content, err := os.ReadFile(file); err == nil {
				if a := desktopEntry(content); a.Name != "" {
					out = append(out, a)
				}
			}
		}
	}
	return out
}

// desktopEntry is empty for hidden entries and those whose process is
// another program than the one named: flatpak, env and shell wrappers.
// Those can still be picked while they run.
func desktopEntry(content []byte) AppEntry {
	fields := map[string]string{}
	inEntry := false
	for line := range strings.Lines(string(content)) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inEntry = line == "[Desktop Entry]"
		} else if key, value, ok := strings.Cut(line, "="); ok && inEntry {
			fields[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	command := fields["Exec"]
	if fields["Type"] != "Application" || fields["NoDisplay"] == "true" || fields["Hidden"] == "true" || command == "" {
		return AppEntry{}
	}
	if rest, ok := strings.CutPrefix(command, `"`); ok {
		command, _, _ = strings.Cut(rest, `"`)
	} else {
		command, _, _ = strings.Cut(command, " ")
	}
	exe, err := exec.LookPath(command)
	if err != nil {
		return AppEntry{}
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil || !isProgram(exe) ||
		slices.Contains([]string{"env", "flatpak", "snap"}, filepath.Base(exe)) {
		return AppEntry{}
	}
	a := AppEntry{Name: fields["Name"], Exe: exe, Source: "installed"}
	if dir := filepath.Dir(exe); !slices.Contains(sharedDirs, dir) {
		a.Dir = dir
	}
	return a
}

// isProgram: an ELF file, so the process runs under this very path.
func isProgram(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 4)
	_, err = io.ReadFull(f, magic)
	return err == nil && bytes.Equal(magic, []byte("\x7fELF"))
}

func running(ctx context.Context) []string {
	links, _ := filepath.Glob("/proc/[0-9]*/exe")
	var out []string
	for _, link := range links {
		if ctx.Err() != nil {
			break
		}
		if path, err := os.Readlink(link); err == nil {
			out = append(out, strings.TrimSuffix(path, " (deleted)"))
		}
	}
	return out
}
