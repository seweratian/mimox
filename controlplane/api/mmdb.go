package api

import (
	"bytes"
	"net/netip"
	"strings"
)

// Read the country-only subset of MetaCubeX's MMDB. All offsets, pointers,
// allocations and nesting are bounded even for a corrupt local database.
type geoIP struct {
	b                           []byte
	nodes, width, version, base int
}

func openGeoIP(b []byte) (geoIP, error) {
	marker := []byte("\xab\xcd\xefMaxMind.com")
	i := bytes.LastIndex(b, marker)
	if i < 16 || len(b)-i > 128<<10 {
		return geoIP{}, errGeo
	}
	metadata := b[i+len(marker):]
	d := decoder{b: metadata, budget: 4096}
	value, _, ok := d.read(0, 0)
	meta, _ := value.(map[string]any)
	count, _ := meta["node_count"].(int)
	bits, _ := meta["record_size"].(int)
	version, _ := meta["ip_version"].(int)
	if !ok || count <= 0 || count > i/6 || (bits != 24 && bits != 28 && bits != 32) || (version != 4 && version != 6) {
		return geoIP{}, errGeo
	}
	width := bits / 4
	base := count*width + 16
	if base >= i || !bytes.Equal(b[base-16:base], make([]byte, 16)) {
		return geoIP{}, errGeo
	}
	db := geoIP{b[:i], count, width, version, base}
	if _, err := db.country(netip.MustParseAddr("8.8.8.8")); err != nil {
		return geoIP{}, err
	}
	return db, nil
}

func number(b []byte) int {
	v := 0
	for _, x := range b {
		v = v<<8 | int(x)
	}
	return v
}

func (db geoIP) country(addr netip.Addr) (string, error) {
	addr = addr.Unmap()
	raw := addr.AsSlice()
	if db.version == 4 && addr.Is6() {
		return "", nil
	}
	if db.version == 6 && addr.Is4() {
		raw = append(make([]byte, 12), raw...)
	}
	node := 0
	for i := 0; i < len(raw)*8 && node < db.nodes; i++ {
		row := db.b[node*db.width:][:db.width]
		bit := int(raw[i/8] >> (7 - i%8) & 1)
		if db.width == 7 {
			node = number(row[bit*4:bit*4+3]) | (int(row[3]>>(4-4*bit))&15)<<24
		} else {
			n := db.width / 2
			node = number(row[bit*n : bit*n+n])
		}
		if node < 0 {
			return "", errGeo
		}
	}
	if node == db.nodes {
		return "", nil
	}
	if node < db.nodes+16 || node-db.nodes-16 >= len(db.b)-db.base {
		return "", errGeo
	}
	d := decoder{b: db.b[db.base:], budget: 4096}
	record, _, ok := d.read(node-db.nodes-16, 0)
	if !ok {
		return "", errGeo
	}
	return isoCode(record), nil
}
func isoCode(v any) string {
	switch x := v.(type) {
	case string:
		if len(x) == 2 && x[0] >= 'a' && x[0] <= 'z' && x[1] >= 'a' && x[1] <= 'z' {
			return strings.ToUpper(x)
		}
		if len(x) == 2 && x[0] >= 'A' && x[0] <= 'Z' && x[1] >= 'A' && x[1] <= 'Z' {
			return x
		}
	case []any:
		for _, item := range x {
			if code := isoCode(item); code != "" {
				return code
			}
		}
	case map[string]any:
		if code := isoCode(x["country"]); code != "" {
			return code
		}
		return isoCode(x["iso_code"])
	}
	return ""
}

type decoder struct {
	b      []byte
	budget int
}

func (d *decoder) read(pos, depth int) (any, int, bool) {
	if depth > 16 || d.budget <= 0 || pos < 0 || pos >= len(d.b) {
		return nil, 0, false
	}
	d.budget--
	control := int(d.b[pos])
	pos++
	kind, size := control>>5, control&31
	if kind == 1 {
		n := 1 + size/8
		if len(d.b)-pos < n {
			return nil, 0, false
		}
		p := number(d.b[pos : pos+n])
		if n < 4 {
			p += (size&7)<<(8*n) + [...]int{0, 0, 2048, 526336}[n]
		}
		v, _, ok := d.read(p, depth+1)
		return v, pos + n, ok
	}
	if kind == 0 {
		if pos >= len(d.b) {
			return nil, 0, false
		}
		kind = int(d.b[pos]) + 7
		pos++
	}
	if size >= 29 {
		n := size - 28
		if len(d.b)-pos < n {
			return nil, 0, false
		}
		size = [...]int{0, 29, 285, 65821}[n] + number(d.b[pos:pos+n])
		pos += n
	}
	if kind == 14 {
		return size == 1, pos, size <= 1
	}
	if size > len(d.b)-pos {
		return nil, 0, false
	}
	end := pos + size
	switch kind {
	case 2:
		if size > 4096 {
			return nil, 0, false
		}
		return string(d.b[pos:end]), end, true
	case 5, 6, 9, 10, 8:
		if size > 16 {
			return nil, 0, false
		}
		return number(d.b[pos:end]), end, true
	case 3, 4, 15:
		return nil, end, true
	case 7, 11:
		var list []any
		m := map[string]any{}
		for i := 0; i < size; i++ {
			var key string
			if kind == 7 {
				k, next, ok := d.read(pos, depth+1)
				var str bool
				key, str = k.(string)
				if !ok || !str {
					return nil, 0, false
				}
				pos = next
			}
			v, next, ok := d.read(pos, depth+1)
			if !ok {
				return nil, 0, false
			}
			pos = next
			if kind == 7 {
				m[key] = v
			} else {
				list = append(list, v)
			}
		}
		if kind == 7 {
			return m, pos, true
		}
		return list, pos, true
	}
	return nil, 0, false
}
