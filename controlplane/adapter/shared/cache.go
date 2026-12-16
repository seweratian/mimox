package shared

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/seweratian/mimox/controlplane/session"
)

// A profile's HTTP provider downloads live in generations under the engine
// home: providers/<profileID>/<generation>/... Each deployment writes only
// its own generation, so a download of an older deployment that finishes
// late lands in that older generation and never in the one a later
// deployment runs. A generation starts as a copy of the profile's committed
// one, file times kept, so a reconnect is as fast and an offline start
// reads the last downloads; it becomes the committed one once its engine
// is ready.

// committedFile names the committed generation of a profile's cache.
const committedFile = "current"

// SeedProviderCache fills the generation at cache, a path relative to home,
// with the profile's committed generation. A profile with none starts
// empty.
func SeedProviderCache(home, cache string) error {
	profile := filepath.Join(home, filepath.Dir(cache))
	committed, err := os.ReadFile(filepath.Join(profile, committedFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	from, to := filepath.Join(profile, filepath.Base(strings.TrimSpace(string(committed)))), filepath.Join(home, cache)
	err = filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		return copyCacheFile(path, filepath.Join(to, rel))
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil // the committed generation was removed by hand
	}
	return err
}

func copyCacheFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	info, err := os.Stat(from)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(to, data, 0o600); err != nil {
		return err
	}
	// The engine refreshes a cached provider by its file time.
	return os.Chtimes(to, info.ModTime(), info.ModTime())
}

// CommitProviderCache makes the generation at cache the profile's committed
// one and removes every generation but it and the one it replaces, which
// a rollback may still run.
func CommitProviderCache(home, cache string) error {
	profile, generation := filepath.Join(home, filepath.Dir(cache)), filepath.Base(cache)
	previous, err := os.ReadFile(filepath.Join(profile, committedFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	tmp := filepath.Join(profile, committedFile+".tmp")
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, []byte(generation), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(profile, committedFile)); err != nil {
		return err
	}
	entries, err := os.ReadDir(profile)
	if err != nil {
		return err
	}
	keep := map[string]bool{generation: true, strings.TrimSpace(string(previous)): true}
	for _, entry := range entries {
		if entry.IsDir() && !keep[entry.Name()] {
			err = errors.Join(err, os.RemoveAll(filepath.Join(profile, entry.Name())))
		}
	}
	return err
}

// DiscardPrepared removes a deployment that was prepared only to be
// checked and will never run: its directory and the provider cache
// generation seeded for it. The profile's committed generation is not
// touched.
func DiscardPrepared(d session.Deployment) error {
	err := os.RemoveAll(filepath.Dir(d.ConfigPath))
	if d.ProviderCache != "" { // never the engine home itself
		err = errors.Join(err, os.RemoveAll(filepath.Join(d.WorkDir, filepath.FromSlash(d.ProviderCache))))
	}
	return err
}
