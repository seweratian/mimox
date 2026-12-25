package archive

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
)

func cacheDir(dataDir, override string) string {
	if override != "" {
		return override
	}
	return filepath.Join(dataDir, "mihomo")
}

func excludedCache(name string) bool {
	if strings.HasSuffix(name, ".tmp") || strings.HasPrefix(name, ".mimox-restore-") {
		return true
	}
	switch strings.ToLower(name) {
	case "geosite.dat", "geoip.dat", "geoip.metadb", "country.mmdb", "asn.mmdb", "cache.db", "config.yaml":
		return true
	}
	return false
}

func collectFiles(ctx context.Context, dataDir, mihomoHome string, c *backupContents) (err error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, root.Close()) }()
	remain := int64(maxExpanded)
	copyFile := func(src *os.Root, local, member string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if len(c.files) >= maxEntries-3 {
			return errors.New("backup exceeds file count limit")
		}
		if !safePath(member) {
			return errors.New("unsafe path in catalog backup")
		}
		f, err := src.Open(local)
		if err != nil {
			return fmt.Errorf("open backup member: %w", err)
		}
		info, err := f.Stat()
		if err != nil {
			return errors.Join(err, f.Close())
		}
		if !info.Mode().IsRegular() || info.Size() > remain {
			return errors.Join(errors.New("backup member exceeds file limits"), f.Close())
		}
		data, err := io.ReadAll(io.LimitReader(f, remain+1))
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
		remain -= int64(len(data))
		if remain < 0 {
			return errors.New("backup source and cache files exceed size limit")
		}
		c.files[member] = data
		return nil
	}
	for _, p := range c.tables["profiles"] {
		rel, _ := p["rawRelPath"].(string)
		if rel == "" {
			continue
		}
		if !strings.HasPrefix(rel, "raw/") || !safePath(rel) {
			return errors.New("invalid raw source path")
		}
		if _, ok := c.files[rel]; ok {
			continue
		}
		if err := copyFile(root, rel, rel); err != nil {
			return err
		}
	}
	cache, err := os.OpenRoot(cacheDir(dataDir, mihomoHome))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, cache.Close()) }()
	return fs.WalkDir(cache.FS(), ".", func(name string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if excludedCache(name) {
			if e.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !e.Type().IsRegular() {
			return nil
		}
		return copyFile(cache, name, "mihomo/"+name)
	})
}

// RestoreStage names what a restore stages on disk, so that a restore a
// crash interrupted can be finished or undone by RecoverStage. Every name
// is fixed before anything is created: a caller records it first.
type RestoreStage struct {
	// RawPrefix is raw/restore-<hex> under the data directory: the
	// restored source files, which the restored catalog points at.
	RawPrefix string `json:"rawPrefix,omitempty"`
	// CacheStage is .mimox-restore-<hex> in the provider cache directory.
	// It holds new/<cache> until published, had/<cache> before and
	// old/<cache> after a publish moves a live cache aside, and
	// publishingMarker once publishing began.
	CacheStage string `json:"cacheStage,omitempty"`
	// Caches are the provider cache files the restore publishes.
	Caches []string `json:"caches,omitempty"`
}

// publishingMarker in the cache stage says live caches may have moved:
// until it exists, no file outside the stage was touched.
const publishingMarker = "publishing"

// ErrStageSettleFailed is wrapped in a restore's error when its staged files
// could not be settled: the stage, and the record naming it, must be kept.
var ErrStageSettleFailed = errors.New("restore stage could not be settled")

var (
	rawPrefixPattern  = regexp.MustCompile(`^raw/restore-[0-9a-f]{32}$`)
	cacheStagePattern = regexp.MustCompile(`^\.mimox-restore-[0-9a-f]{32}$`)
)

// valid refuses a stage that would reach outside its directories, as a
// damaged or forged journal could.
func (s RestoreStage) valid() error {
	if s.RawPrefix != "" && !rawPrefixPattern.MatchString(s.RawPrefix) {
		return fmt.Errorf("restore stage raw prefix %q is not a restore directory", s.RawPrefix)
	}
	if s.CacheStage != "" && !cacheStagePattern.MatchString(s.CacheStage) {
		return fmt.Errorf("restore stage cache directory %q is not a restore directory", s.CacheStage)
	}
	if len(s.Caches) > 0 && s.CacheStage == "" {
		return errors.New("restore stage lists caches without a cache directory")
	}
	seen := make(map[string]bool, len(s.Caches))
	for _, name := range s.Caches {
		if !safePath(name) || excludedCache(name) {
			return fmt.Errorf("restore stage cache %q is not a provider cache file", name)
		}
		if seen[name] {
			return fmt.Errorf("restore stage lists cache %q twice", name)
		}
		seen[name] = true
	}
	return nil
}

type restoreFiles struct {
	raw, cache *os.Root
	stage      RestoreStage
	onStep     func(step string)
}

// planRestore names the stage for c's files without creating anything.
func planRestore(c *backupContents) (RestoreStage, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return RestoreStage{}, err
	}
	suffix := hex.EncodeToString(nonce[:])
	var st RestoreStage
	taken := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(c.files)) {
		if strings.HasPrefix(name, "raw/") {
			st.RawPrefix = "raw/restore-" + suffix
		} else if local, ok := strings.CutPrefix(name, "mihomo/"); ok && !excludedCache(local) {
			// Names that differ only in case are one file on these systems,
			// for mihomo too: the first stays.
			key := local
			if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
				key = strings.ToLower(local)
			}
			if !taken[key] {
				taken[key] = true
				st.CacheStage = ".mimox-restore-" + suffix
				st.Caches = append(st.Caches, local)
			}
		}
	}
	return st, nil
}

// stageRestore writes c's files under the stage, after onStage (when set)
// recorded its names, and points the restored profiles at them.
// A restored source may itself come from a prior restore. Map the full
// archive key to a bounded filename instead of nesting staging prefixes.
func restoredRaw(prefix, local string) string {
	return path.Join(prefix, fmt.Sprintf("%x.txt", sha256.Sum256([]byte(local))))
}

func stageRestore(ctx context.Context, dataDir, mihomoHome string, c *backupContents, onStage func(RestoreStage) error) (_ *restoreFiles, err error) {
	st, err := planRestore(c)
	if err != nil {
		return nil, err
	}
	if onStage != nil {
		if err := onStage(st); err != nil {
			return nil, err
		}
	}
	f := &restoreFiles{stage: st}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.finish(false))
		}
	}()
	if st.RawPrefix != "" {
		if f.raw, err = os.OpenRoot(dataDir); err != nil {
			return nil, err
		}
		if err := f.raw.MkdirAll("raw", 0700); err != nil {
			return nil, err
		}
		if err := f.raw.Mkdir(st.RawPrefix, 0700); err != nil {
			return nil, err
		}
	}
	if st.CacheStage != "" {
		dir := cacheDir(dataDir, mihomoHome)
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
		if f.cache, err = os.OpenRoot(dir); err != nil {
			return nil, err
		}
		if err := f.cache.Mkdir(st.CacheStage, 0700); err != nil {
			return nil, err
		}
	}
	for _, name := range slices.Sorted(maps.Keys(c.files)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if local, ok := strings.CutPrefix(name, "raw/"); ok {
			if err := stageFile(f.raw, restoredRaw(st.RawPrefix, local), c.files[name]); err != nil {
				return nil, err
			}
		}
	}
	for _, local := range st.Caches {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := stageFile(f.cache, path.Join(st.CacheStage, "new", local), c.files["mihomo/"+local]); err != nil {
			return nil, err
		}
	}
	for _, p := range c.tables["profiles"] {
		if rel, ok := p["rawRelPath"].(string); ok && rel != "" {
			p["rawRelPath"] = restoredRaw(st.RawPrefix, strings.TrimPrefix(rel, "raw/"))
		}
	}
	return f, nil
}

func stageFile(root *os.Root, name string, data []byte) error {
	if err := root.MkdirAll(path.Dir(name), 0700); err != nil {
		return fmt.Errorf("create staging directory: %w", err)
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("stage backup member: %w", err)
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	return errors.Join(err, file.Close())
}

func (f *restoreFiles) step(name string) {
	if f.onStep != nil {
		f.onStep(name)
	}
}

// publishCaches moves each cache to old/ and its new copy into place.
func (f *restoreFiles) publishCaches(ctx context.Context) error {
	if len(f.stage.Caches) == 0 {
		return nil
	}
	if err := stageFile(f.cache, path.Join(f.stage.CacheStage, publishingMarker), nil); err != nil {
		return err
	}
	for _, name := range f.stage.Caches {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := f.cache.MkdirAll(path.Dir(name), 0700); err != nil {
			return err
		}
		info, err := f.cache.Lstat(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if info != nil {
			if !info.Mode().IsRegular() {
				return errors.New("provider cache conflicts with a non-regular file")
			}
			// Recorded before the move: a rollback that finds neither old/
			// nor had/ knows the live file is new and may delete it.
			if err := stageFile(f.cache, path.Join(f.stage.CacheStage, "had", name), nil); err != nil {
				return err
			}
			saved := path.Join(f.stage.CacheStage, "old", name)
			if err := f.cache.MkdirAll(path.Dir(saved), 0700); err != nil {
				return err
			}
			if err := f.cache.Rename(name, saved); err != nil {
				return err
			}
		}
		f.step("cache:" + name + ":saved")
		if err := f.cache.Rename(path.Join(f.stage.CacheStage, "new", name), name); err != nil {
			return err
		}
		f.step("cache:" + name + ":published")
	}
	return nil
}

// finish settles the stage and closes the directories.
func (f *restoreFiles) finish(committed bool) error {
	if err := errors.Join(settle(f.cache, f.raw, f.stage, committed), f.close()); err != nil {
		return fmt.Errorf("%w: %w", ErrStageSettleFailed, err)
	}
	return nil
}

func (f *restoreFiles) close() error {
	var err error
	if f.cache != nil {
		err = f.cache.Close()
	}
	if f.raw != nil {
		err = errors.Join(err, f.raw.Close())
	}
	return err
}

// settle ends a stage from what is on disk, so a process that crashed can
// do it as well as the one that staged. Not committed: every cache goes
// back to what it was and both stage directories go. Committed: every
// cache still staged is published, the cache stage goes and the raw files
// stay, since the catalog points at them. Running it again changes
// nothing, also after a crash cut an earlier run short. A failure keeps the
// cache stage, which holds the saved copies.
func settle(cache, raw *os.Root, st RestoreStage, committed bool) error {
	var err error
	if cache != nil && st.CacheStage != "" {
		err = settleCaches(cache, st, committed)
		if err == nil {
			err = cache.RemoveAll(st.CacheStage)
		}
	}
	if raw != nil && st.RawPrefix != "" && !committed {
		err = errors.Join(err, raw.RemoveAll(st.RawPrefix))
	}
	return err
}

func settleCaches(cache *os.Root, st RestoreStage, committed bool) error {
	exists := func(name string) (bool, error) {
		_, err := cache.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return err == nil, err
	}
	replace := func(from, to string) error {
		if err := cache.Remove(to); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := cache.MkdirAll(path.Dir(to), 0700); err != nil {
			return err
		}
		return cache.Rename(from, to)
	}
	publishing, err := exists(path.Join(st.CacheStage, publishingMarker))
	if err != nil || !publishing && !committed {
		return err // nothing outside the stage was touched
	}
	for _, name := range st.Caches {
		saved, staged := path.Join(st.CacheStage, "old", name), path.Join(st.CacheStage, "new", name)
		hasSaved, err := exists(saved)
		if err != nil {
			return err
		}
		hasStaged, err := exists(staged)
		if err != nil {
			return err
		}
		had, err := exists(path.Join(st.CacheStage, "had", name))
		if err != nil {
			return err
		}
		switch {
		case committed && hasStaged:
			err = replace(staged, name)
		case committed:
		case hasSaved:
			err = replace(saved, name)
		case had:
			// The live file is the one from before: never moved, or moved
			// back by a rollback that a crash ended before the stage went.
		case !hasStaged:
			// Published, and there was nothing before it.
			if err = cache.Remove(name); errors.Is(err, os.ErrNotExist) {
				err = nil
			}
		}
		if err != nil {
			return fmt.Errorf("settle provider cache %s: %w", name, err)
		}
	}
	return nil
}

// RecoverStage finishes (committed) or undoes a restore stage a crash
// left behind, as settle does, under dataDir and the provider cache
// directory (mihomoHome, or <dataDir>/mihomo when empty). A stage whose
// names are not restore directories and provider caches is refused before
// anything is touched. A stage already settled is left as it is.
func RecoverStage(dataDir, mihomoHome string, st RestoreStage, committed bool) (err error) {
	if err := st.valid(); err != nil {
		return err
	}
	open := func(dir string) (*os.Root, error) {
		root, err := os.OpenRoot(dir)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return root, err
	}
	f := &restoreFiles{stage: st}
	defer func() { err = errors.Join(err, f.close()) }()
	if st.CacheStage != "" {
		if f.cache, err = open(cacheDir(dataDir, mihomoHome)); err != nil {
			return err
		}
	}
	if st.RawPrefix != "" {
		if f.raw, err = open(dataDir); err != nil {
			return err
		}
	}
	return settle(f.cache, f.raw, st, committed)
}
