package compiler

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/seweratian/mimox/controlplane/catalog"
)

// PlanFormatVersion, GeneratorVersion and BackendCompatVersion are part of the
// Dart plan digest contract. They identify the encoding and backend semantics.
const (
	PlanFormatVersion    = 3
	GeneratorVersion     = "mimox-gen-1"
	BackendCompatVersion = "mihomo/v1.19.34+xray-core/v1.260327.0"
	slotKey              = "x-mimox-slot"
)

// PlanNode identifies the generated mihomo proxy for an Xray outbound.
type PlanNode struct {
	ID   int64
	Name string
}

// SemanticPlan separates the canonical configuration from runtime bindings.
type SemanticPlan struct {
	ID       string
	Body     catalog.Config
	Bindings catalog.Config
	Unbound  []string
}

// ExtractPlan finds only the typed binding locations recognized by Dart.
func ExtractPlan(config catalog.Config, xrayNodes []PlanNode) (SemanticPlan, error) {
	body := asMap(rewriteSlotKeys(config, true))
	p := SemanticPlan{Body: body, Bindings: catalog.Config{}, Unbound: []string{}}
	bind := func(id string, value any) any {
		raw := rewriteSlotKeys(value, false)
		if before, exists := p.Bindings[id]; exists && !canonicalEqual(before, raw) {
			p.Unbound = append(p.Unbound, id+" (two different values)")
			return value
		}
		p.Bindings[id] = raw
		return catalog.Config{slotKey: id}
	}
	for _, key := range []string{"mixed-port", "port", "socks-port", "authentication"} {
		if value, exists := body[key]; exists {
			body[key] = bind("managed."+key, value)
		}
	}
	proxies := listOf(body["proxies"])
	inbounds := listOf(asMap(body[xrayKey])["inbounds"])
	for i, node := range xrayNodes {
		key := fmt.Sprintf("xray.%d", node.ID)
		var proxy catalog.Config
		count := 0
		for _, raw := range proxies {
			m := asMap(raw)
			if m["name"] == node.Name && m["type"] == "socks5" && m["server"] == "127.0.0.1" {
				proxy = m
				count++
			}
		}
		if count != 1 {
			p.Unbound = append(p.Unbound, fmt.Sprintf("%s (proxy \"%s\" not found once)", key, node.Name))
			continue
		}
		proxy["port"] = bind(key+".port", proxy["port"])
		proxy["username"] = bind(key+".user", proxy["username"])
		proxy["password"] = bind(key+".pass", proxy["password"])
		tag := fmt.Sprintf("in-%d", i+1)
		if i >= len(inbounds) || asMap(inbounds[i])["tag"] != tag {
			p.Unbound = append(p.Unbound, fmt.Sprintf("%s (plugin inbound %s not found)", key, tag))
			continue
		}
		inbound := asMap(inbounds[i])
		inbound["port"] = bind(key+".port", inbound["port"])
		accounts := listOf(asMap(inbound["settings"])["accounts"])
		if len(accounts) != 1 || asMap(accounts[0]) == nil {
			p.Unbound = append(p.Unbound, key+" (plugin account not found)")
			continue
		}
		a := asMap(accounts[0])
		a["user"] = bind(key+".user", a["user"])
		a["pass"] = bind(key+".pass", a["pass"])
	}
	var err error
	p.ID, err = digest(catalog.Config{"format": PlanFormatVersion, "generator": GeneratorVersion, "backend": BackendCompatVersion, "plan": body})
	return p, err
}

func slotLike(k string) bool {
	return strings.HasPrefix(k, slotKey) && strings.Trim(k[len(slotKey):], "~") == ""
}

func rewriteSlotKeys(v any, escape bool) any {
	if m := asMap(v); m != nil {
		out := make(catalog.Config, len(m))
		for k, e := range m {
			key := k
			if slotLike(k) {
				if escape {
					key += "~"
				} else if k != slotKey {
					key = strings.TrimSuffix(k, "~")
				}
			}
			out[key] = rewriteSlotKeys(e, escape)
		}
		return out
	}
	if l := listOf(v); l != nil {
		out := make([]any, len(l))
		for i, e := range l {
			out[i] = rewriteSlotKeys(e, escape)
		}
		return out
	}
	return v
}

// Materialize fills typed slots with bindings. A nil argument uses the
// extracted bindings. A non-nil map supplies the entire set of bindings.
func (p SemanticPlan) Materialize(bindings catalog.Config) (catalog.Config, error) {
	if bindings == nil {
		bindings = p.Bindings
	}
	var fill func(any) (any, error)
	fill = func(v any) (any, error) {
		if m := asMap(v); m != nil {
			if id, exists := m[slotKey]; exists && len(m) == 1 {
				name, ok := id.(string)
				if !ok {
					return nil, fmt.Errorf("invalid binding slot")
				}
				raw, exists := bindings[name]
				if !exists {
					return nil, fmt.Errorf("no value for binding %s", name)
				}
				return cloneJSON(raw), nil
			}
			out := make(catalog.Config, len(m))
			for k, e := range m {
				if k != slotKey && slotLike(k) {
					k = strings.TrimSuffix(k, "~")
				}
				value, err := fill(e)
				if err != nil {
					return nil, err
				}
				out[k] = value
			}
			return out, nil
		}
		if l := listOf(v); l != nil {
			out := make([]any, len(l))
			for i, e := range l {
				value, err := fill(e)
				if err != nil {
					return nil, err
				}
				out[i] = value
			}
			return out, nil
		}
		return v, nil
	}
	out, err := fill(p.Body)
	return asMap(out), err
}

func cloneJSON(v any) any {
	if m := asMap(v); m != nil {
		out := make(catalog.Config, len(m))
		for k, e := range m {
			out[k] = cloneJSON(e)
		}
		return out
	}
	if l := listOf(v); l != nil {
		out := make([]any, len(l))
		for i, e := range l {
			out[i] = cloneJSON(e)
		}
		return out
	}
	return v
}

// DecodeJSON reads JSON without coercing integers to double precision.
func DecodeJSON(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	if err := d.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON value")
		}
		return err
	}
	return nil
}

func canonicalEqual(a, b any) bool {
	x, e1 := CanonicalJSON(a)
	y, e2 := CanonicalJSON(b)
	return e1 == nil && e2 == nil && x == y
}

func digest(v any) (string, error) {
	encoded, err := CanonicalJSON(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(encoded))
	return hex.EncodeToString(sum[:]), nil
}

// CanonicalJSON orders keys by UTF-16 code unit, preserves list order, and keeps the
// integer/double distinction in JSON. Go's default JSON encoder differs in
// those details and also escapes HTML and line separators.
func CanonicalJSON(v any) (string, error) {
	var b strings.Builder
	var encode func(reflect.Value) error
	encode = func(rv reflect.Value) error {
		if !rv.IsValid() {
			b.WriteString("null")
			return nil
		}
		if rv.Kind() == reflect.Interface || rv.Kind() == reflect.Pointer {
			return encode(rv.Elem())
		}
		if number, ok := rv.Interface().(json.Number); ok {
			if i, err := number.Int64(); err == nil {
				b.WriteString(strconv.FormatInt(i, 10))
				return nil
			}
			f, err := number.Float64()
			if err != nil {
				return err
			}
			return encode(reflect.ValueOf(f))
		}
		switch rv.Kind() {
		case reflect.Map:
			if rv.IsNil() {
				b.WriteString("null")
				return nil
			}
			if rv.Type().Key().Kind() != reflect.String {
				return fmt.Errorf("non-string configuration key")
			}
			keys := rv.MapKeys()
			slices.SortFunc(keys, func(a, b reflect.Value) int {
				return slices.Compare(utf16.Encode([]rune(a.String())), utf16.Encode([]rune(b.String())))
			})
			b.WriteByte('{')
			for i, k := range keys {
				if i > 0 {
					b.WriteByte(',')
				}
				quoteJSON(&b, k.String())
				b.WriteByte(':')
				if err := encode(rv.MapIndex(k)); err != nil {
					return err
				}
			}
			b.WriteByte('}')
		case reflect.Slice, reflect.Array:
			if rv.Kind() == reflect.Slice && rv.IsNil() {
				b.WriteString("null")
				return nil
			}
			b.WriteByte('[')
			for i := 0; i < rv.Len(); i++ {
				if i > 0 {
					b.WriteByte(',')
				}
				if err := encode(rv.Index(i)); err != nil {
					return err
				}
			}
			b.WriteByte(']')
		case reflect.String:
			quoteJSON(&b, rv.String())
		case reflect.Bool:
			b.WriteString(strconv.FormatBool(rv.Bool()))
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			b.WriteString(strconv.FormatInt(rv.Int(), 10))
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			b.WriteString(strconv.FormatUint(rv.Uint(), 10))
		case reflect.Float64, reflect.Float32:
			f := rv.Float()
			if math.IsNaN(f) || math.IsInf(f, 0) {
				return fmt.Errorf("non-finite configuration number")
			}
			abs := math.Abs(f)
			if abs >= 1e21 || abs != 0 && abs < 1e-6 {
				mantissa, exp, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
				n, _ := strconv.Atoi(exp)
				fmt.Fprintf(&b, "%se%+d", mantissa, n)
			} else {
				s := strconv.FormatFloat(f, 'f', -1, 64)
				b.WriteString(s)
				if !strings.Contains(s, ".") {
					b.WriteString(".0")
				}
			}
		default:
			return fmt.Errorf("unsupported configuration value of type %s", rv.Type())
		}
		return nil
	}
	if err := encode(reflect.ValueOf(v)); err != nil {
		return "", err
	}
	return b.String(), nil
}

func quoteJSON(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}

// Dart extracts the plan after writing and reading YAML. The writer emits
// non-finite doubles as Dart words that the YAML reader resolves as strings.
// Apply that conversion after scripts have seen the original scalar types.
func emittedConfig(config catalog.Config) catalog.Config {
	var convert func(any) any
	convert = func(value any) any {
		switch v := value.(type) {
		case catalog.Config:
			for key, item := range v {
				v[key] = convert(item)
			}
		case []any:
			for i, item := range v {
				v[i] = convert(item)
			}
		case float64:
			switch {
			case math.IsNaN(v):
				return "NaN"
			case math.IsInf(v, 1):
				return "Infinity"
			case math.IsInf(v, -1):
				return "-Infinity"
			}
		}
		return value
	}
	return asMap(convert(cloneJSON(config)))
}
