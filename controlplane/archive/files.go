package archive

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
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

type cacheMove struct {
	name             string
	saved, published bool
}

type restoreFiles struct {
	raw, cache            *os.Root
	rawPrefix, cacheStage string
	caches                []string
	moves                 []cacheMove
}

func stageRestore(ctx context.Context, dataDir, mihomoHome string, c *backupContents) (_ *restoreFiles, err error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	suffix := hex.EncodeToString(nonce[:])
	f := &restoreFiles{}
	defer func() {
		if err != nil {
			err = errors.Join(err, f.finish(false))
		}
	}()
	names := slices.Sorted(func(yield func(string) bool) {
		for k := range c.files {
			if !yield(k) {
				return
			}
		}
	})
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		body := c.files[name]
		if local, ok := strings.CutPrefix(name, "raw/"); ok {
			if f.raw == nil {
				f.raw, err = os.OpenRoot(dataDir)
				if err != nil {
					return nil, err
				}
				if err := f.raw.MkdirAll("raw", 0700); err != nil {
					return nil, err
				}
				prefix := "raw/restore-" + suffix
				if err := f.raw.Mkdir(prefix, 0700); err != nil {
					return nil, err
				}
				f.rawPrefix = prefix
			}
			if err := stageFile(f.raw, path.Join(f.rawPrefix, local), body); err != nil {
				return nil, err
			}
		} else if local, ok := strings.CutPrefix(name, "mihomo/"); ok && !excludedCache(local) {
			if f.cache == nil {
				dir := cacheDir(dataDir, mihomoHome)
				if err := os.MkdirAll(dir, 0700); err != nil {
					return nil, err
				}
				f.cache, err = os.OpenRoot(dir)
				if err != nil {
					return nil, err
				}
				stage := ".mimox-restore-" + suffix
				if err := f.cache.Mkdir(stage, 0700); err != nil {
					return nil, err
				}
				f.cacheStage = stage
			}
			if err := stageFile(f.cache, path.Join(f.cacheStage, "new", local), body); err != nil {
				return nil, err
			}
			f.caches = append(f.caches, local)
		}
	}
	for _, p := range c.tables["profiles"] {
		if rel, ok := p["rawRelPath"].(string); ok && rel != "" {
			p["rawRelPath"] = path.Join(f.rawPrefix, strings.TrimPrefix(rel, "raw/"))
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

func (f *restoreFiles) publishCaches(ctx context.Context) error {
	for _, name := range f.caches {
		if err := ctx.Err(); err != nil {
			return err
		}
		f.moves = append(f.moves, cacheMove{name: name})
		m := &f.moves[len(f.moves)-1]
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
			saved := path.Join(f.cacheStage, "old", name)
			if err := f.cache.MkdirAll(path.Dir(saved), 0700); err != nil {
				return err
			}
			if err := f.cache.Rename(name, saved); err != nil {
				return err
			}
			m.saved = true
		}
		if err := f.cache.Rename(path.Join(f.cacheStage, "new", name), name); err != nil {
			return err
		}
		m.published = true
	}
	return nil
}

func (f *restoreFiles) finish(committed bool) error {
	var err error
	if f.cache != nil {
		var undo error
		if !committed {
			for _, m := range slices.Backward(f.moves) {
				if m.published {
					undo = errors.Join(undo, f.cache.Remove(m.name))
				}
				if m.saved {
					undo = errors.Join(undo, f.cache.Rename(path.Join(f.cacheStage, "old", m.name), m.name))
				}
			}
		}
		// A failed rollback keeps saved copies in place for recovery.
		if undo == nil && f.cacheStage != "" {
			err = errors.Join(err, f.cache.RemoveAll(f.cacheStage))
		}
		err = errors.Join(err, undo, f.cache.Close())
	}
	if f.raw != nil {
		if !committed && f.rawPrefix != "" {
			err = errors.Join(err, f.raw.RemoveAll(f.rawPrefix))
		}
		err = errors.Join(err, f.raw.Close())
	}
	return err
}
