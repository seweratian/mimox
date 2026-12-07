// Package statefile persists private session journal images.
package statefile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/session"
)

const maxState = 8 << 20

// File stores one session journal as an atomic rename in a private directory.
type File struct{ path string }

// New prepares a storage handle. Opening the session reads and checks it.
func New(path string) *File { return &File{path: path} }

// Load reads the complete journal. A missing journal is a new session.
func (f *File) Load(ctx context.Context) (_ session.State, err error) {
	if err := ctx.Err(); err != nil {
		return session.State{}, err
	}
	file, err := os.Open(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return session.State{}, nil
	}
	if err != nil {
		return session.State{}, fmt.Errorf("open session state: %w", err)
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	info, err := file.Stat()
	if err != nil {
		return session.State{}, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxState {
		return session.State{}, errors.New("invalid session state file")
	}
	d := json.NewDecoder(io.LimitReader(file, maxState+1))
	d.UseNumber()
	var s session.State
	if err := d.Decode(&s); err != nil {
		return session.State{}, fmt.Errorf("decode session state: %w", err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return session.State{}, errors.New("unexpected data after session state")
	}
	return s, nil
}

// Save writes temporary bytes, syncs and replaces the live journal.
func (f *File) Save(ctx context.Context, s session.State) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return fmt.Errorf("encode session state: %w", err)
	}
	if len(data) > maxState {
		return errors.New("session state exceeds size limit")
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return localhost.WritePrivate(f.path, data)
}
