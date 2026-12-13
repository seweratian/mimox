package archive

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	backupFormat = 1
	backupSchema = 6
	maxEntries   = 4096
	maxExpanded  = 256 << 20
	maxArchive   = maxExpanded + 8<<20
)

type manifest struct {
	App     string                  `json:"app"`
	Format  int                     `json:"format"`
	Schema  int                     `json:"schema"`
	Created time.Time               `json:"created"`
	Members map[string]memberDigest `json:"members,omitempty"`
}

type memberDigest struct {
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

type backupContents struct {
	tables   map[string][]map[string]any
	settings map[string]any
	files    map[string][]byte // Paths relative to files/ in the archive.
}

// StripWebDAV removes device-local connection settings from a private copy
// of the preferences. Legacy URLs can contain userinfo or access tokens.
func StripWebDAV(settings map[string]any) {
	for key := range settings {
		name := strings.TrimPrefix(strings.ToLower(key), "flutter.")
		if name == "webdav" || strings.HasPrefix(name, "webdav.") {
			delete(settings, key)
		}
	}
}

func readBackup(data []byte, passphrase string) (backupContents, error) {
	if len(data) > maxArchive {
		return backupContents{}, errors.New("backup exceeds compressed size limit")
	}
	if bytes.HasPrefix(data, []byte(sealMagic)) {
		var err error
		data, err = Open(data, passphrase)
		if err != nil {
			return backupContents{}, err
		}
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return backupContents{}, fmt.Errorf("read backup ZIP: %w", err)
	}
	if len(zr.File) > maxEntries {
		return backupContents{}, errors.New("backup exceeds entry count limit")
	}
	// Check names and advertised size before opening any entry.
	names := make(map[string]bool, len(zr.File))
	directories := make(map[string]bool)
	var claimed uint64
	for _, f := range zr.File {
		if !safePath(f.Name) || !f.Mode().IsRegular() || !recognizedEntry(f.Name) {
			return backupContents{}, errors.New("unsafe or unsupported backup entry")
		}
		folded := strings.ToLower(f.Name)
		if names[folded] || directories[folded] {
			return backupContents{}, errors.New("duplicate or conflicting backup entry")
		}
		names[folded] = true
		for dir := path.Dir(folded); dir != "."; dir = path.Dir(dir) {
			if names[dir] {
				return backupContents{}, errors.New("conflicting backup directory")
			}
			directories[dir] = true
		}
		if f.UncompressedSize64 > maxExpanded-claimed {
			return backupContents{}, errors.New("backup exceeds expanded size limit")
		}
		claimed += f.UncompressedSize64
	}

	remaining := int64(maxExpanded)
	members := make(map[string][]byte, len(zr.File))
	for _, f := range zr.File {
		reader, err := f.Open()
		if err != nil {
			return backupContents{}, fmt.Errorf("open backup entry: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(reader, min(remaining, int64(f.UncompressedSize64))+1))
		if err := errors.Join(readErr, reader.Close()); err != nil {
			return backupContents{}, fmt.Errorf("read backup entry: %w", err)
		}
		if int64(len(body)) > remaining || uint64(len(body)) != f.UncompressedSize64 {
			return backupContents{}, errors.New("backup entry size does not match its header")
		}
		remaining -= int64(len(body))
		members[f.Name] = body
	}

	var m manifest
	if err := decodeJSON(members["manifest.json"], &m); err != nil {
		return backupContents{}, fmt.Errorf("read backup manifest: %w", err)
	}
	if m.App != "MimoX" || m.Format != backupFormat || m.Schema != backupSchema {
		return backupContents{}, errors.New("unsupported backup format or schema")
	}
	delete(members, "manifest.json")
	if m.Members != nil {
		if len(members) != len(m.Members) {
			return backupContents{}, errors.New("backup member list differs from manifest")
		}
		for name, body := range members {
			if m.Members[name] != digestMember(body) {
				return backupContents{}, errors.New("backup member differs from manifest")
			}
		}
	}

	c := backupContents{files: make(map[string][]byte)}
	if err := decodeJSON(members["db.json"], &c.tables); err != nil {
		return backupContents{}, fmt.Errorf("read backup database: %w", err)
	}
	if err := decodeJSON(members["settings.json"], &c.settings); err != nil {
		return backupContents{}, fmt.Errorf("read backup settings: %w", err)
	}
	if c.settings == nil {
		return backupContents{}, errors.New("backup settings must be an object")
	}
	StripWebDAV(c.settings)
	if len(c.tables) != len(portableTables) {
		return backupContents{}, errors.New("incomplete or unsupported backup table set")
	}
	for _, table := range portableTables {
		if c.tables[table] == nil {
			return backupContents{}, fmt.Errorf("backup table %s must exist as an array", table)
		}
		for _, row := range c.tables[table] {
			if row == nil {
				return backupContents{}, fmt.Errorf("backup table %s has an invalid row", table)
			}
		}
	}
	for name, body := range members {
		if rel, ok := strings.CutPrefix(name, "files/"); ok {
			c.files[rel] = body
		}
	}
	for _, p := range c.tables["profiles"] {
		if p["rawRelPath"] == nil {
			continue
		}
		rel, ok := p["rawRelPath"].(string)
		if !ok {
			return backupContents{}, errors.New("invalid backup raw file reference")
		}
		if rel == "" {
			continue
		}
		if _, exists := c.files[rel]; !exists || !strings.HasPrefix(rel, "raw/") {
			return backupContents{}, errors.New("backup is missing a referenced raw file")
		}
	}
	return c, nil
}

func recognizedEntry(name string) bool {
	switch name {
	case "manifest.json", "db.json", "settings.json":
		return true
	}
	return strings.HasPrefix(name, "files/raw/") || strings.HasPrefix(name, "files/mihomo/")
}

// ZIP paths are validated against the stricter portable subset on every host.
func safePath(name string) bool {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "<>:\"\\|?*") || strings.ContainsFunc(name, unicode.IsControl) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		base, _, _ := strings.Cut(part, ".")
		base = strings.ToUpper(strings.TrimRight(base, " "))
		switch base {
		case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
			return false
		}
		for _, prefix := range []string{"COM", "LPT"} {
			if suffix, ok := strings.CutPrefix(base, prefix); ok && suffix != "" && strings.Contains("123456789¹²³", suffix) && len([]rune(suffix)) == 1 {
				return false
			}
		}
	}
	return true
}

func decodeJSON(data []byte, out any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(out); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected data after JSON object")
	}
	return nil
}

func digestMember(data []byte) memberDigest {
	hash := sha256.Sum256(data)
	return memberDigest{Size: len(data), SHA256: hex.EncodeToString(hash[:])}
}

func buildZIP(c backupContents) ([]byte, error) {
	entries := make(map[string][]byte, len(c.files)+2)
	for k, v := range c.files {
		entries["files/"+k] = v
	}
	db, err := json.Marshal(c.tables)
	if err != nil {
		return nil, fmt.Errorf("encode backup database: %w", err)
	}
	settings, err := json.Marshal(c.settings)
	if err != nil {
		return nil, fmt.Errorf("encode backup settings: %w", err)
	}
	entries["db.json"], entries["settings.json"] = db, settings
	m := manifest{App: "MimoX", Format: backupFormat, Schema: backupSchema, Created: time.Now().UTC(), Members: make(map[string]memberDigest, len(entries))}
	names := make([]string, 0, len(entries)+1)
	total := 0
	for name, body := range entries {
		total += len(body)
		m.Members[name] = digestMember(body)
		names = append(names, name)
	}
	manifestJSON, err := json.Marshal(m)
	if err != nil {
		return nil, fmt.Errorf("encode backup manifest: %w", err)
	}
	if len(entries)+1 > maxEntries || total+len(manifestJSON) > maxExpanded {
		return nil, errors.New("backup exceeds size or entry count limit")
	}
	entries["manifest.json"] = manifestJSON
	slices.Sort(names)
	names = slices.Insert(names, 0, "manifest.json")
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range names {
		file, err := zw.Create(name)
		if err != nil {
			return nil, errors.Join(err, zw.Close())
		}
		if _, err := file.Write(entries[name]); err != nil {
			return nil, errors.Join(err, zw.Close())
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
