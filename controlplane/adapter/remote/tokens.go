package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
)

const (
	tokensVersion = 1
	maxTokens     = 64
	maxNameRunes  = 64
)

// Errors a token request can fail with.
var (
	ErrInvalidName = errors.New("name must be 1 to 64 characters without control characters")
	ErrInvalidRole = errors.New("role must be readonly, operator or admin")
	ErrTooMany     = errors.New("too many remote tokens; revoke one first")
)

// TokenInfo is a token's metadata; the token itself is never stored.
type TokenInfo struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Role      Role      `json:"role"`
	CreatedAt time.Time `json:"createdAt"`
}

type record struct {
	TokenInfo
	Salt string `json:"salt"`
	// Hash is hex sha256(salt || token).
	Hash string `json:"hash"`
}

type tokenFile struct {
	Version int      `json:"version"`
	Tokens  []record `json:"tokens"`
}

// Tokens is the role token list in <dir>/tokens.json (0600). Revocation
// takes effect on the next request: every request is checked against the
// list in memory, which only changes after the file was written.
type Tokens struct {
	mu      sync.RWMutex
	path    string
	records []record
}

// OpenTokens reads dir/tokens.json; a missing file is an empty list and
// nothing is created until a token is issued.
func OpenTokens(dir string) (*Tokens, error) {
	t := &Tokens{path: filepath.Join(dir, "tokens.json")}
	data, err := os.ReadFile(t.path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read remote tokens: %w", err)
	}
	var file tokenFile
	if err := json.Unmarshal(data, &file); err != nil || file.Version != tokensVersion {
		return nil, errors.New("remote tokens file is not a version 1 token list")
	}
	for _, r := range file.Tokens {
		if r.ID == "" || !r.Role.Valid() || len(r.Salt) != 32 || len(r.Hash) != 64 {
			return nil, errors.New("remote tokens file holds an invalid token")
		}
	}
	t.records = file.Tokens
	return t, nil
}

// List returns the tokens' metadata, oldest first.
func (t *Tokens) List() []TokenInfo {
	t.mu.RLock()
	defer t.mu.RUnlock()
	out := make([]TokenInfo, len(t.records))
	for i, r := range t.records {
		out[i] = r.TokenInfo
	}
	return out
}

// Count is the number of issued tokens.
func (t *Tokens) Count() int {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.records)
}

// Issue creates a token for role. The returned secret exists only in this
// answer; the file keeps a salted hash.
func (t *Tokens) Issue(name string, role Role, now time.Time) (TokenInfo, string, error) {
	if !validName(name) {
		return TokenInfo{}, "", ErrInvalidName
	}
	if !role.Valid() {
		return TokenInfo{}, "", ErrInvalidRole
	}
	var id [8]byte
	var salt [16]byte
	var secret [32]byte
	for _, b := range [][]byte{id[:], salt[:], secret[:]} {
		if _, err := rand.Read(b); err != nil {
			return TokenInfo{}, "", err
		}
	}
	token := base64.RawURLEncoding.EncodeToString(secret[:])
	r := record{
		TokenInfo: TokenInfo{ID: hex.EncodeToString(id[:]), Name: name, Role: role, CreatedAt: now.UTC().Truncate(time.Second)},
		Salt:      hex.EncodeToString(salt[:]),
		Hash:      digest(salt[:], token),
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.records) >= maxTokens {
		return TokenInfo{}, "", ErrTooMany
	}
	if err := t.save(append(slices.Clone(t.records), r)); err != nil {
		return TokenInfo{}, "", err
	}
	return r.TokenInfo, token, nil
}

// Revoke deletes the token id; false when there is none.
func (t *Tokens) Revoke(id string) (bool, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	i := slices.IndexFunc(t.records, func(r record) bool { return r.ID == id })
	if i < 0 {
		return false, nil
	}
	return true, t.save(slices.Delete(slices.Clone(t.records), i, i+1))
}

// Authenticate returns the token's metadata when token matches one.
func (t *Tokens) Authenticate(token string) (TokenInfo, bool) {
	if token == "" {
		return TokenInfo{}, false
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var found TokenInfo
	ok := false
	// Every record is compared, so the time taken does not tell which matched.
	for _, r := range t.records {
		salt, err := hex.DecodeString(r.Salt)
		if err == nil && subtle.ConstantTimeCompare([]byte(digest(salt, token)), []byte(r.Hash)) == 1 {
			found, ok = r.TokenInfo, true
		}
	}
	return found, ok
}

func (t *Tokens) save(records []record) error {
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return fmt.Errorf("create remote directory: %w", err)
	}
	data, err := json.MarshalIndent(tokenFile{Version: tokensVersion, Tokens: records}, "", "  ")
	if err != nil {
		return err
	}
	if err := localhost.WritePrivate(t.path, append(data, '\n')); err != nil {
		return err
	}
	t.records = records
	return nil
}

func digest(salt []byte, token string) string {
	h := sha256.New()
	h.Write(salt)
	h.Write([]byte(token))
	return hex.EncodeToString(h.Sum(nil))
}

func validName(name string) bool {
	n := utf8.RuneCountInString(name)
	if n == 0 || n > maxNameRunes || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
