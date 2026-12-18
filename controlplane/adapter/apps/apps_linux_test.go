package apps

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopEntry(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	program, script := filepath.Join(dir, "my app"), filepath.Join(dir, "wrapper")
	for path, content := range map[string]string{program: "\x7fELF", script: "#!/bin/sh"} {
		if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(extra, command string) AppEntry {
		return desktopEntry([]byte("[Desktop Entry]\nType=Application\nName=App\n" + extra + "Exec=" + command + "\n[Desktop Action x]\nName=Other\nExec=/bin/false\n"))
	}
	if got := entry("", `"`+program+`" --flag %U`); got.Name != "App" || got.Exe != program || got.Dir != dir {
		t.Fatalf("%+v", got)
	}
	for _, got := range []AppEntry{
		entry("NoDisplay=true\n", `"`+program+`"`), entry("", script), entry("", "no-such-program-here"), entry("", "env A=b x"),
	} {
		if got.Name != "" {
			t.Errorf("%+v", got)
		}
	}
}
