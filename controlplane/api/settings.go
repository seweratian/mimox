package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sync"

	"github.com/seweratian/mimox/controlplane/adapter/localhost"
	"github.com/seweratian/mimox/controlplane/adapter/scriptjs"
	"github.com/seweratian/mimox/controlplane/catalog"
	"github.com/seweratian/mimox/controlplane/compiler"
	"github.com/seweratian/mimox/controlplane/session"
	"go.yaml.in/yaml/v3"
)

const maxSettingsBytes = 4 << 20

// Settings owns the portable preferences for the daemon's data directory.
type Settings struct {
	path    string
	mu      sync.RWMutex
	current preferences
}

type preferences struct {
	raw     catalog.Config
	managed compiler.ManagedSettings
}

// OpenSettings loads settings.json or publishes the default preferences.
func OpenSettings(dataDir string) (*Settings, error) {
	s := &Settings{path: filepath.Join(dataDir, "settings.json")}
	var raw catalog.Config
	f, err := os.Open(s.path)
	if errors.Is(err, os.ErrNotExist) {
		raw = catalog.Config{"managed": compiler.DefaultManagedSettings()}
		p, err := decodePreferences(raw)
		if err != nil {
			return nil, err
		}
		if err := s.replace(p); err != nil {
			return nil, err
		}
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("open settings: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(f, maxSettingsBytes+1))
	if err := errors.Join(readErr, f.Close()); err != nil {
		return nil, fmt.Errorf("read settings: %w", err)
	}
	if len(data) > maxSettingsBytes {
		return nil, errors.New("settings exceed size limit")
	}
	if err := compiler.DecodeJSON(data, &raw); err != nil {
		return nil, fmt.Errorf("decode settings: %w", err)
	}
	if raw == nil {
		return nil, errors.New("settings must be a JSON object")
	}
	s.current, err = decodePreferences(raw)
	return s, err
}

func (s *Settings) snapshot() preferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.current
}

func (s *Settings) replace(p preferences) error {
	data, err := json.MarshalIndent(p.raw, "", "  ")
	if err != nil {
		return fmt.Errorf("encode settings: %w", err)
	}
	if len(data)+1 > maxSettingsBytes {
		return errors.New("settings exceed size limit")
	}
	if err := localhost.WritePrivate(s.path, append(data, '\n')); err != nil {
		return err
	}
	s.mu.Lock()
	s.current = p
	s.mu.Unlock()
	return nil
}

var managedPreferenceKeys = [][2]string{
	{"mixedPort", "net.mixedPort"}, {"allowLan", "net.allowLan"}, {"lanUser", "net.lanUser"},
	{"lanPassword", "net.lanPassword"}, {"ipv6", "net.ipv6"}, {"mode", "run.mode"},
	{"tunStack", "tun.stack"}, {"tunMtu", "tun.mtu"}, {"dnsForce", "dns.force"}, {"sniffer", "net.sniffer"},
}

func decodePreferences(raw catalog.Config) (preferences, error) {
	raw = maps.Clone(raw)
	delete(raw, "webdav.pass")
	m := compiler.DefaultManagedSettings()
	entries := catalog.Config{}
	for _, key := range managedPreferenceKeys {
		if value, ok := raw[key[1]]; ok {
			entries[key[0]] = value
		}
	}
	if v, ok := raw["adv.json"].(string); ok {
		var adv catalog.Config
		if compiler.DecodeJSON([]byte(v), &adv) == nil {
			entries["advanced"] = adv
		}
	}
	if v, ok := raw["dns.yaml"].(string); ok {
		var dns catalog.Config
		if yaml.Unmarshal([]byte(v), &dns) == nil {
			entries["dns"] = dns
		}
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return preferences{}, err
	}
	if err := compiler.DecodeJSON(data, &m); err != nil {
		return preferences{}, fmt.Errorf("decode legacy managed settings: %w", err)
	}
	if nested, ok := raw["managed"]; ok {
		data, err := json.Marshal(nested)
		if err != nil {
			return preferences{}, err
		}
		var obj catalog.Config
		if err := compiler.DecodeJSON(data, &obj); err != nil || obj == nil {
			return preferences{}, errors.New("managed settings must be an object")
		}
		if err := compiler.DecodeJSON(data, &m); err != nil {
			return preferences{}, fmt.Errorf("decode managed settings: %w", err)
		}
	}
	if m.MixedPort < 0 || m.MixedPort > 65535 {
		return preferences{}, errors.New("mixed port is out of range")
	}
	switch m.Mode {
	case "rule", "global", "direct":
	default:
		return preferences{}, errors.New("unsupported managed mode")
	}
	return preferences{raw: raw, managed: m}, nil
}

func (p preferences) export() (catalog.Config, error) {
	// Store a flat SharedPreferences map in ZIP v1 for older Dart readers.
	raw := maps.Clone(p.raw)
	delete(raw, "managed")
	data, err := json.Marshal(p.managed)
	if err != nil {
		return nil, err
	}
	var entries catalog.Config
	if err := compiler.DecodeJSON(data, &entries); err != nil {
		return nil, err
	}
	for _, key := range managedPreferenceKeys {
		if value := entries[key[0]]; value != nil {
			raw[key[1]] = value
		} else {
			delete(raw, key[1])
		}
	}
	for _, key := range [][2]string{{"advanced", "adv.json"}, {"dns", "dns.yaml"}} {
		// JSON maps are also valid YAML and preserve opaque settings.
		if value := entries[key[0]]; value != nil {
			encoded, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			raw[key[1]] = string(encoded)
		} else {
			delete(raw, key[1])
		}
	}
	return raw, nil
}

func (s *Settings) compile(ctx context.Context, store *catalog.Store, profileID int64) (compiler.Result, error) {
	snapshot, err := store.Snapshot(ctx, profileID)
	if err != nil {
		return compiler.Result{}, err
	}
	m := s.snapshot().managed
	return compiler.Compile(ctx, snapshot, compiler.Options{Managed: &m, Script: scriptjs.Run})
}

// Plan freezes the current catalog and settings for a session deployment.
func (s *Settings) Plan(ctx context.Context, store *catalog.Store, profileID int64) (session.Candidate, error) {
	compiled, err := s.compile(ctx, store, profileID)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return session.Candidate{}, err
		}
		return session.Candidate{}, errors.New("unable to compile profile")
	}
	if compiled.Error != nil || compiled.PlanID == nil {
		return session.Candidate{}, errors.New("profile could not produce a usable plan")
	}
	return session.Candidate{PlanID: *compiled.PlanID, Plan: compiled.Plan, Bindings: compiled.Bindings,
		Unbound: compiled.Unbound, Selections: compiled.Selections}, nil
}
