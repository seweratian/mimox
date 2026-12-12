package apps

import (
	"context"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"
)

func TestManifests(t *testing.T) {
	libs := steamLibraries(`C:\Steam`, []byte(`"0" { "path" "c:\\steam" } "1" { "path" "D:\\Games" } "2" { "path" "\\\\server\\share" }`))
	if !reflect.DeepEqual(libs, []string{`C:\Steam`, `D:\Games`}) {
		t.Fatal(libs)
	}
	a := steamEntry(libs[1], []byte(`"name" "Game" "installdir" "One"`))
	if a.Dir != `D:\Games\steamapps\common\One` || !a.Game || a.Source != "steam" {
		t.Fatal(a)
	}
	if steamEntry(libs[0], []byte(`"name" "Game" "installdir" "../bad"`)).Name != "" {
		t.Fatal("escaped Steam folder")
	}
	e := epicEntry([]byte(`{"DisplayName":"Epic game","InstallLocation":"D:/Epic/Game","LaunchExecutable":"bin/game.exe"}`))
	if e.Exe != `D:\Epic\Game\bin\game.exe` || !e.Game || e.Source != "epic" {
		t.Fatal(e)
	}
	for _, data := range []string{`{`, `{}`, `{"DisplayName":"X","InstallLocation":"D:/Game","LaunchExecutable":"../x.exe"}`} {
		if epicEntry([]byte(data)).Name != "" {
			t.Fatal(data)
		}
	}
}

func TestPickerPathsAndProcesses(t *testing.T) {
	for _, s := range []string{`c:\Windows\System32\x.exe`, `C:\WINNT\x.exe`, `D:/package CACHE/a`, `D:/App/../Windows/x.exe`, `\\server\x`, `C:\`, `C:\Windows.\foo`, `C:\X:y`} {
		if localPath(s, `C:\Winnt`) != "" {
			t.Error(s)
		}
	}
	a := runningEntry(`C:\Apps\A.exe`, "")
	b := runningEntry(`c:/apps/b.EXE`, "")
	if a.Name != "A.exe" || a.Source != "running" {
		t.Fatal(a)
	}
	input := []AppEntry{{Dir: `C:\Apps`, Name: "Game", Source: "steam", Game: true}, {Dir: `C:/apps/.`, Name: "Other", Source: "installed", Exe: a.Exe}, a, b, runningEntry(`C:\Apps\B.exe`, "")}
	out := aggregate(input, "", 8)
	if len(out) != 2 || out[0].Exe != a.Exe || out[1] != b || len(aggregate(input, "", 1)) != 1 {
		t.Fatal(out)
	}
}

func TestScanRejectsBeforeOSAccess(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Scan(ctx, ScanOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Scan(t.Context(), ScanOptions{Kind: "bad"}); err == nil {
		t.Fatal("invalid kind")
	}
}

func TestBoundedWorkersStopOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	visit(ctx, make([]AppEntry, 1024), func(a *AppEntry) {
		calls.Add(1)
		cancel()
	})
	if n := calls.Load(); n < 1 || n > 8 {
		t.Fatalf("started %d jobs", n)
	}
}
