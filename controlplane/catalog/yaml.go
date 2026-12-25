package catalog

import (
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// YAMLMap is a YAML mapping in the order it was written: providers keep
// their order, and the operators of an override need not commute.
type YAMLMap []YAMLField

// YAMLField is one entry of a mapping, its key as text.
type YAMLField struct {
	Key   string
	Value any
}

// Get returns the value of key, nil when there is none.
func (m YAMLMap) Get(key string) any {
	for _, field := range m {
		if field.Key == key {
			return field.Value
		}
	}
	return nil
}

// Set replaces the value of key where it stands, or appends it.
func (m *YAMLMap) Set(key string, value any) {
	for i := range *m {
		if (*m)[i].Key == key {
			(*m)[i].Value = value
			return
		}
	}
	*m = append(*m, YAMLField{key, value})
}

// Plain is the mapping as a configuration object, without its order.
func (m YAMLMap) Plain() Config {
	out := make(Config, len(m))
	for _, field := range m {
		out[field.Key] = PlainYAML(field.Value)
	}
	return out
}

// PlainYAML is a value DecodeYAML read, with plain mappings all through.
func PlainYAML(v any) any {
	switch v := v.(type) {
	case YAMLMap:
		return v.Plain()
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = PlainYAML(item)
		}
		return out
	default:
		return v
	}
}

// DecodeYAML reads the one YAML 1.2 document in text, nil when there is
// none: subscriptions and overrides both go through it. Go YAML resolves
// scalars by 1.1, where dates, "on" and 1_000 are not the strings mihomo's
// users mean, so scalars are resolved here from the nodes. A merge key (<<)
// is the one part of 1.1 kept: mihomo merges it. Alias expansion is bounded
// before the graph is walked.
func DecodeYAML(text string) (any, error) {
	dec := yaml.NewDecoder(strings.NewReader(text))
	var doc yaml.Node
	if err := dec.Decode(&doc); errors.Is(err, io.EOF) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("malformed YAML document: %w", err)
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("expected one YAML document")
	}
	r := yamlReader{remaining: 1024 + 4*len(text), active: map[*yaml.Node]bool{}}
	return r.read(doc.Content[0], 0)
}

type yamlReader struct {
	remaining int
	active    map[*yaml.Node]bool
}

func (r *yamlReader) read(n *yaml.Node, depth int) (any, error) {
	r.remaining--
	if r.remaining < 0 || depth > 1024 {
		return nil, errors.New("YAML structure exceeds expansion limit")
	}
	if r.active[n] {
		return nil, errors.New("recursive YAML alias")
	}
	switch n.Kind {
	case yaml.AliasNode:
		return r.read(n.Alias, depth+1)
	case yaml.SequenceNode:
		if tag := explicitTag(n); tag != "" && tag != "!" && tag != "!!seq" {
			return nil, errors.New("invalid YAML sequence tag")
		}
		r.active[n] = true
		defer delete(r.active, n)
		list := make([]any, len(n.Content))
		for i, item := range n.Content {
			var err error
			if list[i], err = r.read(item, depth+1); err != nil {
				return nil, err
			}
		}
		return list, nil
	case yaml.MappingNode:
		if tag := explicitTag(n); tag != "" && tag != "!" && tag != "!!map" {
			return nil, errors.New("invalid YAML mapping tag")
		}
		r.active[n] = true
		defer delete(r.active, n)
		return r.readMap(n, depth)
	case yaml.ScalarNode:
		return yamlScalar(n)
	default:
		return nil, errors.New("unsupported YAML value")
	}
}

func (r *yamlReader) readMap(n *yaml.Node, depth int) (YAMLMap, error) {
	out := make(YAMLMap, 0, len(n.Content)/2)
	written := make(map[string]bool, len(n.Content)/2) // keys by type and text
	index := make(map[string]int, len(n.Content)/2)    // where a key's text is in out
	var merge *yaml.Node
	for i := 0; i < len(n.Content); i += 2 {
		if n.Content[i].ShortTag() == "!!merge" {
			if merge != nil {
				return nil, errors.New("duplicate YAML key")
			}
			merge = n.Content[i+1]
			continue
		}
		k, err := r.read(n.Content[i], depth+1)
		if err != nil {
			return nil, err
		}
		key := YAMLText(k)
		signature := fmt.Sprintf("%T\x00%s", k, key)
		if written[signature] {
			return nil, errors.New("duplicate YAML key")
		}
		written[signature] = true
		v, err := r.read(n.Content[i+1], depth+1)
		if err != nil {
			return nil, err
		}
		if at, exists := index[key]; exists {
			out[at].Value = v // 1 and "1": the later one stands
			continue
		}
		index[key] = len(out)
		out = append(out, YAMLField{key, v})
	}
	if merge == nil {
		return out, nil
	}
	v, err := r.read(merge, depth+1)
	if err != nil {
		return nil, err
	}
	sources, ok := v.([]any)
	if !ok {
		sources = []any{v}
	}
	// What the mapping holds itself stands, then what an earlier source gave.
	for _, source := range sources {
		fields, ok := source.(YAMLMap)
		if !ok {
			return nil, errors.New("a YAML merge key needs a mapping or a list of mappings")
		}
		for _, field := range fields {
			if _, exists := index[field.Key]; !exists {
				index[field.Key] = len(out)
				out = append(out, field)
			}
		}
	}
	return out, nil
}

func explicitTag(n *yaml.Node) string {
	if n.Style&yaml.TaggedStyle == 0 {
		return ""
	}
	return n.ShortTag()
}

var yamlDecimal = regexp.MustCompile(`^[-+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?$`)

func yamlScalar(n *yaml.Node) (any, error) {
	raw, tag := n.Value, explicitTag(n)
	if tag == "!!str" || tag == "!" || (tag == "" && n.Style != 0) {
		return raw, nil
	}
	if tag == "" || tag == "!!null" {
		switch raw {
		case "", "~", "null", "Null", "NULL":
			return nil, nil
		}
	}
	if tag == "" || tag == "!!bool" {
		switch raw {
		case "true", "True", "TRUE":
			return true, nil
		case "false", "False", "FALSE":
			return false, nil
		}
	}
	if tag == "" || tag == "!!int" {
		// Catalog integers are int64. An integer past that range, hex,
		// octal or decimal ([+-]digits, the only form ParseInt reports out
		// of range), is refused: never wrapped negative, and never read as
		// a float that would lose its last digits. Only a number with a
		// point or an exponent is a float.
		var n int64
		var err error
		switch {
		case strings.HasPrefix(raw, "0x"):
			var u uint64
			if u, err = strconv.ParseUint(raw[2:], 16, 64); err == nil && u > math.MaxInt64 {
				err = strconv.ErrRange
			}
			n = int64(u)
		case strings.HasPrefix(raw, "0o"):
			n, err = strconv.ParseInt(raw[2:], 8, 64)
		default:
			n, err = strconv.ParseInt(raw, 10, 64)
		}
		if err == nil {
			return n, nil
		}
		if errors.Is(err, strconv.ErrRange) {
			return nil, errors.New("YAML integer exceeds catalog range")
		}
	}
	if tag == "" || tag == "!!float" {
		switch raw {
		case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF", "-.inf", "-.Inf", "-.INF", ".nan", ".NaN", ".NAN":
			return nil, errors.New("nonfinite YAML number is not representable in the catalog")
		}
		if yamlDecimal.MatchString(raw) {
			n, err := strconv.ParseFloat(raw, 64)
			if err == nil {
				return n, nil
			}
			return nil, errors.New("YAML number exceeds catalog range")
		}
	}
	if tag != "" {
		return nil, errors.New("invalid YAML scalar tag")
	}
	return raw, nil
}

// YAMLText is a value as the text of a key, a member name or a rule.
func YAMLText(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return v
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = YAMLText(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case YAMLMap:
		parts := make([]string, len(v))
		for i, field := range v {
			parts[i] = field.Key + ": " + YAMLText(field.Value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case float64:
		s := strconv.FormatFloat(v, 'g', -1, 64)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return s
	default:
		return fmt.Sprint(v)
	}
}
