// Package catalog reads the legacy SQLite catalog as a frozen, read-only snapshot.
package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Config is a native configuration object, including opaque upstream fields.
type Config = map[string]any

// Profile is the stored configuration source and its rule composition settings.
type Profile struct {
	ID           int64
	Kind, Name   string
	RuleSource   *string
	PrimaryGroup *string
	SoloNode     *int64
	BaseExtra    Config
}

// Node retains a stored identity and both backend representations before policy.
type Node struct {
	ID, OwnerProfile                    int64
	Source, Type, UpstreamName, Engine  string
	Remark                              *string
	MihomoSpec, UserPatch, XrayOutbound Config
	Stale                               bool
	SortOrder                           int64
}

// Member is a reference to a stored node, group, or built-in outbound.
type Member struct {
	Node    *int64
	Group   *string
	Builtin *string
}

// UnmarshalJSON reads the discriminators used by schema v6.
func (m *Member) UnmarshalJSON(data []byte) error {
	var fields struct {
		Node    *int64
		Group   *string
		Builtin *string
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return err
	}
	switch {
	case fields.Node != nil:
		*m = Member{Node: fields.Node}
	case fields.Group != nil:
		*m = Member{Group: fields.Group}
	case fields.Builtin != nil:
		*m = Member{Builtin: fields.Builtin}
	default:
		return fmt.Errorf("invalid member reference")
	}
	return nil
}

// MarshalJSON encodes the frozen Dart reference representation.
func (m Member) MarshalJSON() ([]byte, error) {
	switch {
	case m.Node != nil:
		return json.Marshal(map[string]int64{"node": *m.Node})
	case m.Group != nil:
		return json.Marshal(map[string]string{"group": *m.Group})
	case m.Builtin != nil:
		return json.Marshal(map[string]string{"builtin": *m.Builtin})
	default:
		return nil, fmt.Errorf("invalid member reference")
	}
}

// Group preserves the ordered references and native group fields.
type Group struct {
	Name    string
	Spec    Config
	Members []Member
}

// Addition is a user member anchored to a group by name.
type Addition struct {
	ProfileID int64
	Position  string
	Orphaned  bool
	ID        int64
	GroupName string
	Member    Member
	Head      bool
}

// Selection distinguishes fixed choices from remembered temporary choices.
type Selection struct {
	Member Member
	Fixed  bool
}

// Override is an enabled override in the effective scope.
type Override struct {
	ID                  int64
	Kind, Name, Content string
	Priority            int64
}

// BorrowEntry is a stored borrowing decision for one lender group.
type BorrowEntry struct {
	Mode    string
	NodeIDs []int64
	UserSet bool
}

// ProcessRule is a stored application routing rule.
type ProcessRule struct {
	SortOrder                                   int64
	ID                                          int64
	Name, MatchKind, Pattern, Protocols, Action string
	Children, Enabled                           bool
	TargetProfileID                             *int64
	TargetGroup                                 *string
}

// Issue is a generation or validation diagnostic.
type Issue struct {
	Layer   string `json:"layer"`
	Message string `json:"message"`
}

// Layers are the source-specific parts of a frozen compile snapshot.
type Layers struct {
	Groups                           []Group
	Rules, PrependRules, AppendRules []string
	ProxyProviders, RuleProviders    map[string]Config
}

// Snapshot contains the profile, its eligible lender, and the data needed for
// composition. Nodes are stored in ID order, picks in library order.
type Snapshot struct {
	Profile      Profile
	Layers       Layers
	Lender       *Profile
	LenderLayers Layers
	Nodes        []Node
	LibraryPicks []int64
	Additions    []Addition
	Overrides    []Override
	Selections   map[string]Selection
	BorrowMap    map[string]BorrowEntry
	ProcessRules []ProcessRule
}

func decodeConfig(s string) (Config, error) {
	var cfg Config
	d := json.NewDecoder(bytes.NewBufferString(s))
	d.UseNumber()
	if err := d.Decode(&cfg); err != nil {
		return nil, err
	}
	_, err := normalizeNumbers(cfg)
	return cfg, err
}

// NormalizeNumbers turns the json.Number values of a config decoded with
// UseNumber into int64 or float64, as stored configs hold them.
func NormalizeNumbers(cfg Config) error {
	_, err := normalizeNumbers(cfg)
	return err
}

func normalizeNumbers(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i, nil
		}
		return x.Float64()
	case Config:
		for k, el := range x {
			n, err := normalizeNumbers(el)
			if err != nil {
				return nil, err
			}
			x[k] = n
		}
	case []any:
		for i, el := range x {
			n, err := normalizeNumbers(el)
			if err != nil {
				return nil, err
			}
			x[i] = n
		}
	}
	return v, nil
}
