package compiler

import (
	"errors"
	"fmt"
	"io"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/seweratian/mimox/controlplane/catalog"
	"go.yaml.in/yaml/v3"
)

// Keep YAML insertion order while interpreting operators. For example, an
// append and a replacement targeting the same key need not commute.
type overrideField struct {
	key   string
	value any
}

type overrideMap []overrideField

func (m overrideMap) get(key string) any {
	for _, field := range m {
		if field.key == key {
			return field.value
		}
	}
	return nil
}

func (m *overrideMap) set(key string, value any) {
	for i := range *m {
		if (*m)[i].key == key {
			(*m)[i].value = value
			return
		}
	}
	*m = append(*m, overrideField{key, value})
}

func readOverrideMap(content string) (overrideMap, error) {
	decode := yaml.NewDecoder(strings.NewReader(content))
	var doc yaml.Node
	if err := decode.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		return nil, fmt.Errorf("YAML 格式错误：%w", err)
	}
	if err := decode.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		if err == nil {
			err = errors.New("Only expected one document.")
		}
		return nil, fmt.Errorf("YAML 格式错误：%w", err)
	}
	value, err := readOverrideNode(doc.Content[0], make(map[*yaml.Node]bool))
	if err != nil {
		return nil, fmt.Errorf("YAML 格式错误：%w", err)
	}
	if value == nil {
		return nil, nil
	}
	out, ok := value.(overrideMap)
	if !ok {
		return nil, errors.New("内容必须是键值对（映射）")
	}
	return out, nil
}

func readOverrideNode(node *yaml.Node, active map[*yaml.Node]bool) (any, error) {
	if active[node] {
		return nil, errors.New("Self-referential collections are not supported.")
	}
	switch node.Kind {
	case yaml.AliasNode:
		return readOverrideNode(node.Alias, active)
	case yaml.ScalarNode:
		return readOverrideScalar(node)
	case yaml.SequenceNode, yaml.MappingNode:
		active[node] = true
		defer delete(active, node)
		if node.Kind == yaml.SequenceNode {
			if node.Style&yaml.TaggedStyle != 0 && node.Tag != "!!seq" && node.Tag != "!" {
				return nil, errors.New("Invalid tag for sequence.")
			}
			result := make([]any, 0, len(node.Content))
			for _, child := range node.Content {
				value, err := readOverrideNode(child, active)
				if err != nil {
					return nil, err
				}
				result = append(result, value)
			}
			return result, nil
		}
		if node.Style&yaml.TaggedStyle != 0 && node.Tag != "!!map" && node.Tag != "!" {
			return nil, errors.New("Invalid tag for mapping.")
		}
		var result overrideMap
		var keys []any
		for i := 0; i < len(node.Content); i += 2 {
			key, err := readOverrideNode(node.Content[i], active)
			if err != nil {
				return nil, err
			}
			value, err := readOverrideNode(node.Content[i+1], active)
			if err != nil {
				return nil, err
			}
			for _, earlier := range keys {
				if overrideKeyEqual(earlier, key) {
					return nil, errors.New("Duplicate mapping key.")
				}
			}
			keys = append(keys, key)
			result.set(overrideString(key), value)
		}
		return result, nil
	default:
		return nil, errors.New("unsupported YAML node")
	}
}

func overrideKeyEqual(a, b any) bool {
	switch a := a.(type) {
	case int64:
		if b, ok := b.(float64); ok {
			return float64(a) == b && a == int64(b)
		}
	case float64:
		if b, ok := b.(int64); ok {
			return a == float64(b) && int64(a) == b
		}
		if b, ok := b.(float64); ok {
			return a == b || (math.IsNaN(a) && math.IsNaN(b))
		}
	case []any:
		b, ok := b.([]any)
		if !ok || len(a) != len(b) {
			return false
		}
		for i := range a {
			if !overrideKeyEqual(a[i], b[i]) {
				return false
			}
		}
		return true
	case overrideMap:
		b, ok := b.(overrideMap)
		if !ok || len(a) != len(b) {
			return false
		}
		for _, left := range a {
			found := false
			for _, right := range b {
				if left.key == right.key && overrideKeyEqual(left.value, right.value) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

var overrideDecimal = regexp.MustCompile(`^[-+]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][-+]?[0-9]+)?$`)

// Dart's YAML 1.2 scalar resolution treats leading zeroes as decimal, and
// treats date literals, <<, numeric separators, and binary-looking values as
// strings. Decode scalars here instead of using Go YAML's 1.1 compatibility.
func readOverrideScalar(node *yaml.Node) (any, error) {
	value, tag := node.Value, ""
	if node.Style&yaml.TaggedStyle != 0 {
		tag = node.Tag
	}
	if tag == "!!str" || tag == "!" || (tag == "" && node.Style != 0) {
		return value, nil
	}
	if tag == "" || tag == "!!null" {
		switch value {
		case "", "~", "null", "Null", "NULL":
			return nil, nil
		}
	}
	if tag == "" || tag == "!!bool" {
		switch value {
		case "true", "True", "TRUE":
			return true, nil
		case "false", "False", "FALSE":
			return false, nil
		}
	}
	if tag == "" || tag == "!!int" {
		switch {
		case strings.HasPrefix(value, "0x"):
			if v, err := strconv.ParseUint(value[2:], 16, 64); err == nil {
				return int64(v), nil
			}
		case strings.HasPrefix(value, "0o"):
			if v, err := strconv.ParseInt(value[2:], 8, 64); err == nil {
				return v, nil
			}
		default:
			if v, err := strconv.ParseInt(value, 10, 64); err == nil {
				return v, nil
			}
		}
	}
	if tag == "" || tag == "!!float" {
		switch value {
		case ".inf", ".Inf", ".INF", "+.inf", "+.Inf", "+.INF":
			return math.Inf(1), nil
		case "-.inf", "-.Inf", "-.INF":
			return math.Inf(-1), nil
		case ".nan", ".NaN", ".NAN":
			return math.NaN(), nil
		}
		if overrideDecimal.MatchString(value) {
			v, err := strconv.ParseFloat(value, 64)
			if err == nil || errors.Is(err, strconv.ErrRange) {
				return v, nil
			}
		}
	}
	switch tag {
	case "":
		return value, nil
	case "!!null", "!!bool", "!!int", "!!float":
		return nil, fmt.Errorf("Invalid %s scalar.", tag[2:])
	default:
		return nil, fmt.Errorf("Undefined tag: %s.", node.LongTag())
	}
}

func overrideString(value any) string {
	switch value := value.(type) {
	case nil:
		return "null"
	case []any:
		parts := make([]string, len(value))
		for i, item := range value {
			parts[i] = overrideString(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case overrideMap:
		parts := make([]string, len(value))
		for i, item := range value {
			parts[i] = item.key + ": " + overrideString(item.value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case float64:
		s := strconv.FormatFloat(value, 'g', -1, 64)
		if math.IsInf(value, 1) {
			return "Infinity"
		}
		if math.IsInf(value, -1) {
			return "-Infinity"
		}
		if !math.IsNaN(value) && !strings.ContainsAny(s, ".e") {
			return s + ".0"
		}
		return s
	default:
		return fmt.Sprint(value)
	}
}

func plainOverride(value any) any {
	switch value := value.(type) {
	case overrideMap:
		out := make(catalog.Config, len(value))
		for _, entry := range value {
			out[entry.key] = plainOverride(entry.value)
		}
		return out
	case []any:
		out := make([]any, len(value))
		for i, item := range value {
			out[i] = plainOverride(item)
		}
		return out
	default:
		return value
	}
}
