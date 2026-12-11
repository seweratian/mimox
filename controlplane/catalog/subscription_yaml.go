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

type subscriptionMap struct {
	values Config
	keys   []string
}

func (m subscriptionMap) plain() Config {
	out := make(Config, len(m.values))
	for k, v := range m.values {
		out[k] = plainSubscriptionValue(v)
	}
	return out
}

func plainSubscriptionValue(v any) any {
	switch v := v.(type) {
	case subscriptionMap:
		return v.plain()
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = plainSubscriptionValue(e)
		}
		return out
	default:
		return v
	}
}

func decodeSubscriptionYAML(text string) (subscriptionMap, error) {
	dec := yaml.NewDecoder(strings.NewReader(text))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil || len(doc.Content) != 1 {
		return subscriptionMap{}, errors.New("malformed YAML document")
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return subscriptionMap{}, errors.New("expected one YAML document")
	}
	// Node-level decoding is needed for ordered providers and YAML 1.2
	// scalars. Bound alias expansion before walking the undecoded graph.
	tree := subscriptionYAMLReader{remaining: 1024 + 4*len(text), active: map[*yaml.Node]bool{}}
	v, err := tree.read(doc.Content[0], 0)
	if err != nil {
		return subscriptionMap{}, err
	}
	m, _ := v.(subscriptionMap)
	return m, nil
}

type subscriptionYAMLReader struct {
	remaining int
	active    map[*yaml.Node]bool
}

func (r *subscriptionYAMLReader) read(n *yaml.Node, depth int) (any, error) {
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
	case yaml.SequenceNode, yaml.MappingNode:
		r.active[n] = true
		defer delete(r.active, n)
		if n.Kind == yaml.SequenceNode {
			if n.Style&yaml.TaggedStyle != 0 && n.ShortTag() != "!!seq" {
				return nil, errors.New("invalid YAML sequence tag")
			}
			list := make([]any, len(n.Content))
			for i, e := range n.Content {
				var err error
				list[i], err = r.read(e, depth+1)
				if err != nil {
					return nil, err
				}
			}
			return list, nil
		}
		if n.Style&yaml.TaggedStyle != 0 && n.ShortTag() != "!!map" {
			return nil, errors.New("invalid YAML mapping tag")
		}
		out := subscriptionMap{values: make(Config, len(n.Content)/2)}
		exact := make(map[string]bool, len(n.Content)/2)
		for i := 0; i < len(n.Content); i += 2 {
			k, err := r.read(n.Content[i], depth+1)
			if err != nil {
				return nil, err
			}
			key := subscriptionText(k)
			signature := fmt.Sprintf("%T\x00%s", k, key)
			if exact[signature] {
				return nil, errors.New("duplicate YAML key")
			}
			exact[signature] = true
			v, err := r.read(n.Content[i+1], depth+1)
			if err != nil {
				return nil, err
			}
			if _, exists := out.values[key]; !exists {
				out.keys = append(out.keys, key)
			}
			out.values[key] = v
		}
		return out, nil
	case yaml.ScalarNode:
		return subscriptionScalar(n)
	default:
		return nil, errors.New("unsupported YAML value")
	}
}

var subscriptionDecimal = regexp.MustCompile(`^[-+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?$`)

func subscriptionScalar(n *yaml.Node) (any, error) {
	raw := n.Value
	tag := ""
	if n.Style&yaml.TaggedStyle != 0 {
		tag = n.ShortTag()
	}
	if tag == "!!str" || (tag == "" && n.Style != 0) {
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
		if subscriptionDecimal.MatchString(raw) {
			n, err := strconv.ParseFloat(raw, 64)
			if err == nil && !math.IsInf(n, 0) {
				return n, nil
			}
			if errors.Is(err, strconv.ErrRange) {
				return nil, errors.New("YAML number exceeds catalog range")
			}
		}
	}
	if tag != "" {
		return nil, errors.New("invalid YAML scalar tag")
	}
	return raw, nil
}

func subscriptionText(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case string:
		return v
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = subscriptionText(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case subscriptionMap:
		parts := make([]string, 0, len(v.keys))
		for _, k := range v.keys {
			parts = append(parts, k+": "+subscriptionText(v.values[k]))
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
