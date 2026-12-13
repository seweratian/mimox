package api

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

const geoLimit = 32 << 20

var geoNames = []string{"GeoSite.dat", "geoip.metadb"}
var errGeo = errors.New("invalid geographic database")

func (s *Server) geoDir() string {
	if provider, ok := s.runtime.(interface{ GeoDirectory() string }); ok {
		return provider.GeoDirectory()
	}
	return filepath.Join(filepath.Dir(s.settings.path), "mihomo")
}

func fetchGeo(ctx context.Context, name string, max int64) ([]byte, error) {
	const base = "https://github.com/MetaCubeX/meta-rules-dat/releases/latest/download/"
	req, err := http.NewRequestWithContext(ctx, "GET", base+name, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{CheckRedirect: func(next *http.Request, via []*http.Request) error {
		u := next.URL
		if len(via) > 5 || u.Scheme != "https" || u.User != nil || (u.Host != "github.com" && u.Host != "release-assets.githubusercontent.com" && u.Host != "objects.githubusercontent.com") {
			return errGeo
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > max {
		return nil, errGeo
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil || int64(len(b)) > max {
		return nil, errGeo
	}
	return b, nil
}

func validateGeo(name string, b []byte) error {
	if len(b) == 0 || len(b) > geoLimit {
		return errGeo
	}
	if name == "geoip.metadb" {
		_, err := openGeoIP(b)
		return err
	}
	if name != "GeoSite.dat" {
		return errGeo
	}
	// GeoSiteList: repeated length-delimited GeoSite messages, each with a code.
	for len(b) > 0 {
		msg, rest, ok := siteField(b, 10)
		if !ok {
			return errGeo
		}
		code, msg, ok := siteField(msg, 10)
		if !ok || len(code) > 256 {
			return errGeo
		}
		for len(msg) > 0 {
			_, msg, ok = siteField(msg, 18)
			if !ok {
				return errGeo
			}
		}
		b = rest
	}
	return nil
}
func siteField(data []byte, tag byte) ([]byte, []byte, bool) {
	if len(data) < 2 || data[0] != tag {
		return nil, nil, false
	}
	size, n := binary.Uvarint(data[1:])
	if n <= 0 || size == 0 || size > uint64(len(data)-1-n) {
		return nil, nil, false
	}
	start := 1 + n
	return data[start : start+int(size)], data[start+int(size):], true
}

func readGeo(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > geoLimit {
		return nil, errGeo
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, geoLimit+1))
	if len(b) > geoLimit {
		return nil, errGeo
	}
	return b, err
}

type geoFile struct {
	Name     string `json:"name"`
	Exists   bool   `json:"exists"`
	Valid    bool   `json:"valid"`
	Size     int64  `json:"size,string"`
	Modified int64  `json:"modifiedMs,string"`
	SHA256   string `json:"sha256,omitempty"`
}

// A status poll must not load and hash both databases on every request.
// A same-directory replacement changes file identity, even at equal size.
type geoCache struct {
	mu     sync.Mutex
	info   [2]os.FileInfo
	status [2]geoFile
	ip     geoIP
}

func (s *Server) geoFile(index int, lookup bool) (geoFile, geoIP) {
	cache := &s.geo
	cache.mu.Lock()
	defer cache.mu.Unlock()
	name := geoNames[index]
	path := filepath.Join(s.geoDir(), name)
	cur, err := os.Lstat(path)
	entry := geoFile{Name: name}
	old := cache.info[index]
	if err == nil && old != nil && cur.Size() == old.Size() && cur.ModTime().Equal(old.ModTime()) && os.SameFile(cur, old) && (!lookup || cache.ip.b != nil) {
		return cache.status[index], cache.ip
	}
	if index == 1 {
		cache.ip = geoIP{}
	}
	if err == nil {
		entry.Exists = true
		entry.Modified = cur.ModTime().UnixMilli()
		entry.Size = cur.Size()
		if b, e := readGeo(path); e == nil {
			entry.SHA256 = fmt.Sprintf("%x", sha256.Sum256(b))
			if lookup {
				db, e := openGeoIP(b)
				entry.Valid = e == nil
				cache.ip = db
			} else {
				entry.Valid = validateGeo(name, b) == nil
			}
		} else {
			cur = nil
		}
	}
	cache.info[index] = cur
	cache.status[index] = entry
	return entry, cache.ip
}

func (s *Server) geoFiles() []geoFile {
	files := make([]geoFile, len(geoNames))
	for i := range geoNames {
		files[i], _ = s.geoFile(i, false)
	}
	return files
}

func (s *Server) geoStatus(w http.ResponseWriter, _ *http.Request) {
	respond(w, 200, map[string]any{"files": s.geoFiles(), "updating": s.geoBusy.Load()})
}

func (s *Server) downloadGeo(ctx context.Context, name string) ([]byte, error) {
	remote := strings.ToLower(name)
	sum, err := s.geoFetch(ctx, remote+".sha256sum", 1024)
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(sum))
	if len(fields) < 1 || len(fields) > 2 || len(fields) == 2 && strings.TrimPrefix(fields[1], "*") != remote {
		return nil, errGeo
	}
	expected, err := hex.DecodeString(fields[0])
	if err != nil || len(expected) != sha256.Size {
		return nil, errGeo
	}
	b, err := s.geoFetch(ctx, remote, geoLimit)
	if err != nil {
		return nil, err
	}
	if sha256.Sum256(b) != [32]byte(expected) || validateGeo(name, b) != nil {
		return nil, errGeo
	}
	return b, nil
}

func (s *Server) geoUpdate(w http.ResponseWriter, r *http.Request) {
	var req *struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req, maxJSON) {
		return
	}
	if req == nil {
		invalidEdit(w, "expected update object")
		return
	}
	names := geoNames
	if req.Name != "" {
		if req.Name != geoNames[0] && req.Name != geoNames[1] {
			invalidEdit(w, "unknown database")
			return
		}
		names = []string{req.Name}
	}
	if !s.geoBusy.CompareAndSwap(false, true) {
		fail(w, 409, "UpdateBusy", "update already running")
		return
	}
	defer s.geoBusy.Store(false)
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	// Check the entire download before publishing any file. The stock engine
	// opens two independent filenames, each published by same-directory rename.
	files := map[string][]byte{}
	for _, name := range names {
		b, err := s.downloadGeo(ctx, name)
		if err != nil {
			fail(w, 502, "GeoDataRejected", "database download or verification failed")
			return
		}
		files[name] = b
	}
	if ctx.Err() != nil {
		transportError(w, ctx.Err())
		return
	}
	// Check the recovery fence again after the potentially long downloads.
	if err := s.acquire(ctx); err != nil {
		transportError(w, err)
		return
	}
	defer s.release()
	dir := s.geoDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		fail(w, 500, "GeoWriteFailed", "cannot open engine directory")
		return
	}
	for _, name := range names {
		if err := localhost.WritePrivate(filepath.Join(dir, name), files[name]); err != nil {
			fail(w, 500, "GeoWriteFailed", "check database status before retrying")
			return
		}
	}
	respond(w, 200, map[string]any{"files": s.geoFiles(), "updated": names})
}
