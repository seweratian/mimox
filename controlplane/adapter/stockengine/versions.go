package stockengine

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"sync"

	"github.com/seweratian/mimox/controlplane"
)

type binaryVersions struct {
	sync.Mutex
	files map[string]os.FileInfo
	tags  map[string]string
}

// InstalledVersions identifies approved binaries without executing either
// file. An unrecognized build never inherits a version from its filename.
func (a *Adapter) InstalledVersions() map[string]string {
	cache := &a.versions
	cache.Lock()
	defer cache.Unlock()
	if cache.files == nil {
		cache.files = map[string]os.FileInfo{}
		cache.tags = map[string]string{}
	}
	out := map[string]string{}
	for name, bin := range map[string]string{"mihomo": a.mihomo, "xray": a.xray} {
		path, err := executable(bin)
		if err != nil {
			out[name] = "missing"
			continue
		}
		fi, err := os.Stat(path)
		out[name] = "unverified"
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 256<<20 {
			continue
		}
		if prev := cache.files[name]; prev != nil && os.SameFile(prev, fi) && prev.Size() == fi.Size() && prev.ModTime().Equal(fi.ModTime()) {
			out[name] = cache.tags[name]
			continue
		}
		f, err := os.Open(path)
		if err != nil {
			continue
		}
		h := sha256.New()
		n, err := io.Copy(h, io.LimitReader(f, fi.Size()+1))
		f.Close()
		if err != nil || n != fi.Size() {
			continue
		}
		if tag := controlplane.VerifiedTag(name, fmt.Sprintf("%x", h.Sum(nil))); tag != "" {
			out[name] = tag
		}
		cache.files[name] = fi
		cache.tags[name] = out[name]
	}
	return out
}
