//go:build windows

package apps

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"

	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// A blocked native call must neither hold the HTTP request open nor let
// subsequent requests create unbounded background workers.
var scanSlot = make(chan struct{}, 1)

func scan(ctx context.Context, o ScanOptions) (Result, error) {
	select {
	case scanSlot <- struct{}{}:
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	done := make(chan []AppEntry, 1)
	go func() {
		defer func() { <-scanSlot }()
		done <- collect(ctx, o)
	}()
	select {
	case <-ctx.Done():
		return Result{}, ctx.Err()
	case entries := <-done:
		return Result{Supported: true, Apps: entries}, ctx.Err()
	}
}

func collect(ctx context.Context, o ScanOptions) []AppEntry {
	root := os.Getenv("SystemRoot")
	var items []AppEntry
	if o.Kind != "running" {
		add := func(a AppEntry) bool {
			if ctx.Err() != nil || len(items) >= maxEntries {
				return false
			}
			a.Dir = localPath(a.Dir, root)
			a.Exe = localPath(a.Exe, root)
			if a.Name != "" && len(a.Name) <= 4096 && len(a.Publisher) <= 4096 && a.Dir != "" && isDir(a.Dir) {
				items = append(items, a)
			}
			return len(items) < maxEntries
		}
		games(ctx, root, add)
		uninstall(ctx, add)
	}
	out := aggregate(items, root, o.MaxEntries)
	visit(ctx, out, func(a *AppEntry) {
		if a.Exe == "" || !strings.EqualFold(filepath.Ext(a.Exe), ".exe") || !isFile(a.Exe) {
			a.Exe = mainExe(ctx, a.Dir, root)
		}
	})
	if o.Kind != "installed" && len(out) < o.MaxEntries && ctx.Err() == nil {
		out = aggregate(append(out, running(ctx, root)...), root, o.MaxEntries)
	}
	if o.IncludeIcons {
		visit(ctx, out, func(a *AppEntry) {
			if a.Exe != "" {
				a.Icon = iconPNG(a.Exe, 0, 48)
			}
		})
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func running(ctx context.Context, root string) []AppEntry {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	var out []AppEntry
	buf := make([]uint16, 32768)
	seen := map[string]bool{}
	for err = windows.Process32First(snap, &entry); err == nil && ctx.Err() == nil && len(out) < maxEntries; err = windows.Process32Next(snap, &entry) {
		h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, entry.ProcessID)
		if e != nil {
			continue
		}
		size := uint32(len(buf))
		e = windows.QueryFullProcessImageName(h, 0, &buf[0], &size)
		windows.CloseHandle(h)
		if e != nil {
			continue
		}
		a := runningEntry(windows.UTF16ToString(buf[:size]), root)
		k := strings.ToLower(a.Exe)
		if k != "" && !seen[k] {
			out = append(out, a)
			seen[k] = true
		}
	}
	return out
}

func manifest(ctx context.Context, file string) []byte {
	if ctx.Err() != nil {
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(b) > limit || ctx.Err() != nil {
		return nil
	}
	return b
}

func entries(ctx context.Context, dir string) []os.DirEntry {
	if ctx.Err() != nil || dir == "" {
		return nil
	}
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	list, _ := f.ReadDir(4096)
	return list
}

func games(ctx context.Context, root string, add func(AppEntry) bool) {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Valve\Steam`, registry.QUERY_VALUE)
	if err == nil {
		steam, _, _ := k.GetStringValue("SteamPath")
		k.Close()
		if steam = localPath(steam, root); steam != "" {
			data := manifest(ctx, filepath.Join(steam, "steamapps", "libraryfolders.vdf"))
			for _, lib := range steamLibraries(steam, data) {
				if localPath(lib, root) == "" {
					continue
				}
				dir := filepath.Join(lib, "steamapps")
				for _, e := range entries(ctx, dir) {
					if ctx.Err() != nil {
						return
					}
					n := strings.ToLower(e.Name())
					if !e.IsDir() && strings.HasPrefix(n, "appmanifest_") && strings.HasSuffix(n, ".acf") {
						if !add(steamEntry(lib, manifest(ctx, filepath.Join(dir, e.Name())))) {
							return
						}
					}
				}
			}
		}
	}
	pd := os.Getenv("ProgramData")
	if pd == "" {
		pd = `C:\ProgramData`
	}
	dir := localPath(filepath.Join(pd, "Epic", "EpicGamesLauncher", "Data", "Manifests"), root)
	for _, e := range entries(ctx, dir) {
		if ctx.Err() != nil {
			return
		}
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".item") {
			if !add(epicEntry(manifest(ctx, filepath.Join(dir, e.Name())))) {
				return
			}
		}
	}
}

// Prefer a top-level executable, falling back to one level of subfolders.
func mainExe(ctx context.Context, dir, root string) string {
	var best string
	var size int64
	var children []string
	inspect := func(folder string) {
		for _, e := range entries(ctx, folder) {
			if ctx.Err() != nil {
				return
			}
			if e.IsDir() {
				if dir == folder && len(children) < 32 && e.Type()&os.ModeSymlink == 0 {
					if child := localPath(filepath.Join(dir, e.Name()), root); child != "" {
						children = append(children, child)
					}
				}
				continue
			}
			if !strings.EqualFold(filepath.Ext(e.Name()), ".exe") || helperExe.MatchString(e.Name()) {
				continue
			}
			if st, err := e.Info(); err == nil && st.Mode().IsRegular() && st.Size() > size {
				best, size = localPath(filepath.Join(folder, e.Name()), root), st.Size()
			}
		}
	}
	inspect(dir)
	if best == "" {
		for _, child := range children {
			if ctx.Err() != nil {
				return ""
			}
			inspect(child)
		}
	}
	return best
}

func isDir(p string) bool  { st, err := os.Stat(p); return err == nil && st.IsDir() }
func isFile(p string) bool { st, err := os.Stat(p); return err == nil && !st.IsDir() }

var skipNames = regexp.MustCompile(`(?i)redistributable|runtime|update for|security update|hotfix|\bsdk\b|language pack`)

func uninstall(ctx context.Context, add func(AppEntry) bool) {
	roots := []struct {
		k    registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
		{registry.CURRENT_USER, `SOFTWARE\Microsoft\Windows\CurrentVersion\Uninstall`},
	}
	for _, r := range roots {
		if ctx.Err() != nil {
			return
		}
		k, err := registry.OpenKey(r.k, r.path, registry.READ)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(8192)
		k.Close()
		for _, n := range names {
			if ctx.Err() != nil {
				return
			}
			sk, err := registry.OpenKey(r.k, r.path+`\`+n, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			str := func(v string) string { s, _, _ := sk.GetStringValue(v); return strings.TrimSpace(s) }
			num := func(v string) uint64 { x, _, _ := sk.GetIntegerValue(v); return x }
			name := str("DisplayName")
			if name == "" || num("SystemComponent") == 1 || str("ParentKeyName") != "" ||
				str("ReleaseType") != "" || skipNames.MatchString(name) {
				sk.Close()
				continue
			}
			icon, _ := splitIcon(str("DisplayIcon"))
			dir := str("InstallLocation")
			if dir == "" && strings.EqualFold(filepath.Ext(icon), ".exe") {
				dir = filepath.Dir(icon)
			}
			pub := str("Publisher")
			exe := ""
			if strings.EqualFold(filepath.Ext(icon), ".exe") && !helperExe.MatchString(filepath.Base(icon)) {
				exe = icon
			}
			low := strings.ToLower(dir)
			sk.Close()
			if !add(AppEntry{
				Name: name, Publisher: pub, Dir: dir, Exe: exe, Source: "installed",
				Game: strings.Contains(low, `\steamapps\common\`) || strings.EqualFold(pub, "GOG.com") ||
					strings.Contains(low, `\gog games\`) || strings.Contains(low, `\epic games\`),
			}) {
				return
			}
		}
	}
}

// splitIcon: `"C:\x\app.exe",0` → (C:\x\app.exe, 0).
func splitIcon(s string) (string, int) {
	s = strings.TrimSpace(s)
	idx := 0
	if i := strings.LastIndex(s, ","); i > 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(s[i+1:])); err == nil {
			idx, s = n, s[:i]
		}
	}
	return strings.Trim(strings.TrimSpace(s), `"`), idx
}

var helperExe = regexp.MustCompile(`(?i)^(unins|uninst|setup|install|update|crash|report|helper|redist|vc_|dxsetup|dotnet|ue4prereq|launcherprereq)`)

// ---- icons: the exe's own icon as a PNG (GDI), for the picker lists

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	gdi32                   = windows.NewLazySystemDLL("gdi32.dll")
	procPrivateExtractIcons = user32.NewProc("PrivateExtractIconsW")
	procGetIconInfo         = user32.NewProc("GetIconInfo")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	procGetDC               = user32.NewProc("GetDC")
	procReleaseDC           = user32.NewProc("ReleaseDC")
	procGetDIBits           = gdi32.NewProc("GetDIBits")
	procDeleteObject        = gdi32.NewProc("DeleteObject")
)

type iconInfo struct {
	fIcon              int32
	xHotspot, yHotspot uint32
	hbmMask, hbmColor  windows.Handle
}

type bitmapInfo struct {
	Size                         uint32
	Width, Height                int32
	Planes, BitCount             uint16
	Compression, SizeImage       uint32
	XPelsPerMeter, YPelsPerMeter int32
	ClrUsed, ClrImportant        uint32
	Colors                       [256]uint32 // room for a palette, unused at 32 bpp
}

func iconPNG(path string, index, size int) string {
	for _, proc := range []*windows.LazyProc{procPrivateExtractIcons, procGetIconInfo, procDestroyIcon, procGetDC, procReleaseDC, procGetDIBits, procDeleteObject} {
		if proc.Find() != nil {
			return ""
		}
	}
	if size < 1 || size > 64 {
		return ""
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 512<<20 {
		return ""
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return ""
	}
	var hicon windows.Handle
	var id uint32
	n, _, _ := procPrivateExtractIcons.Call(uintptr(unsafe.Pointer(p)), uintptr(index), uintptr(size), uintptr(size),
		uintptr(unsafe.Pointer(&hicon)), uintptr(unsafe.Pointer(&id)), 1, 0)
	if n == 0 || n == 0xFFFFFFFF || hicon == 0 {
		return ""
	}
	defer procDestroyIcon.Call(uintptr(hicon))
	var ii iconInfo
	if r, _, _ := procGetIconInfo.Call(uintptr(hicon), uintptr(unsafe.Pointer(&ii))); r == 0 {
		return ""
	}
	if ii.hbmMask != 0 {
		defer procDeleteObject.Call(uintptr(ii.hbmMask))
	}
	if ii.hbmColor == 0 {
		return ""
	}
	defer procDeleteObject.Call(uintptr(ii.hbmColor))
	// GetDC and ReleaseDC must run on the same OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	dc, _, _ := procGetDC.Call(0)
	if dc == 0 {
		return ""
	}
	defer procReleaseDC.Call(0, dc)
	read := func(bm windows.Handle) []byte {
		bi := bitmapInfo{Size: 40, Width: int32(size), Height: -int32(size), Planes: 1, BitCount: 32}
		buf := make([]byte, size*size*4)
		r, _, _ := procGetDIBits.Call(dc, uintptr(bm), 0, uintptr(size), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&bi)), 0)
		if r == 0 {
			return nil
		}
		return buf
	}
	px := read(ii.hbmColor)
	if px == nil {
		return ""
	}
	hasAlpha := false
	for i := 3; i < len(px); i += 4 {
		if px[i] != 0 {
			hasAlpha = true
			break
		}
	}
	var mask []byte
	if !hasAlpha && ii.hbmMask != 0 {
		mask = read(ii.hbmMask)
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			i := (y*size + x) * 4
			a := px[i+3]
			if !hasAlpha {
				a = 255
				if mask != nil && mask[i] != 0 { // white in the AND mask: transparent
					a = 0
				}
			}
			img.SetNRGBA(x, y, color.NRGBA{R: px[i+2], G: px[i+1], B: px[i], A: a})
		}
	}
	var b bytes.Buffer
	if png.Encode(&b, img) != nil || b.Len() > 32<<10 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(b.Bytes())
}
