package catalog

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"
)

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
