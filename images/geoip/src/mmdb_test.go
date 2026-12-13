package main

// A MaxMind DB writer for the tests: an IPv6 search tree of 24-bit records,
// the data section, and the metadata, as the format's specification has them
// (https://maxmind.github.io/MaxMind-DB/). Enough for a handful of networks
// that do not overlap, holding maps, arrays, strings, doubles and unsigned
// integers.

import (
	"bytes"
	"encoding/binary"
	"math"
	"net/netip"
	"slices"
	"testing"
)

// mmdb builds a database of the given type from records keyed by network,
// such as "203.0.113.0/24"; an IPv4 network sits at ::a.b.c.d/96+bits, where
// a reader of an IPv6 database looks up an IPv4 address.
func mmdb(t testing.TB, dbType string, records map[string]map[string]any) []byte {
	t.Helper()
	type node struct {
		kid  [2]*node
		data [2]int // 1 + the record's offset in the data section; 0 for none
	}
	root := &node{}
	var data bytes.Buffer
	nets := make([]string, 0, len(records))
	for n := range records {
		nets = append(nets, n)
	}
	slices.Sort(nets)
	for _, n := range nets {
		p := netip.MustParsePrefix(n)
		ip, bits := p.Addr().As16(), p.Bits()
		if p.Addr().Is4() {
			ip, bits = [16]byte{}, bits+96
			a4 := p.Addr().As4()
			copy(ip[12:], a4[:])
		}
		bit := func(i int) int { return int(ip[i/8]>>(7-i%8)) & 1 }
		at := root
		for i := 0; i < bits-1; i++ {
			if at.kid[bit(i)] == nil {
				at.kid[bit(i)] = &node{}
			}
			at = at.kid[bit(i)]
		}
		at.data[bit(bits-1)] = data.Len() + 1
		encode(&data, records[n])
	}
	// Numbered breadth first, the root 0.
	order := []*node{root}
	id := map[*node]int{root: 0}
	for i := 0; i < len(order); i++ {
		for _, k := range order[i].kid {
			if k != nil {
				id[k] = len(order)
				order = append(order, k)
			}
		}
	}
	count := len(order)
	var out bytes.Buffer
	for _, n := range order {
		for side := range 2 {
			v := count // no record
			switch {
			case n.kid[side] != nil:
				v = id[n.kid[side]]
			case n.data[side] != 0:
				v = count + 16 + n.data[side] - 1
			}
			out.Write([]byte{byte(v >> 16), byte(v >> 8), byte(v)})
		}
	}
	out.Write(make([]byte, 16))
	out.Write(data.Bytes())
	out.WriteString("\xab\xcd\xefMaxMind.com")
	encode(&out, map[string]any{
		"binary_format_major_version": uint16(2),
		"binary_format_minor_version": uint16(0),
		"build_epoch":                 uint64(1796083200),
		"database_type":               dbType,
		"description":                 map[string]any{"en": "test fixture"},
		"ip_version":                  uint16(6),
		"languages":                   []any{"en"},
		"node_count":                  uint32(count),
		"record_size":                 uint16(24),
	})
	return out.Bytes()
}

func encode(b *bytes.Buffer, v any) {
	switch v := v.(type) {
	case string:
		control(b, 2, len(v))
		b.WriteString(v)
	case float64:
		control(b, 3, 8)
		binary.Write(b, binary.BigEndian, math.Float64bits(v))
	case uint16:
		control(b, 5, 2)
		binary.Write(b, binary.BigEndian, v)
	case uint32:
		control(b, 6, 4)
		binary.Write(b, binary.BigEndian, v)
	case uint64:
		control(b, 9, 8)
		binary.Write(b, binary.BigEndian, v)
	case []any:
		control(b, 11, len(v))
		for _, e := range v {
			encode(b, e)
		}
	case map[string]any:
		control(b, 7, len(v))
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			encode(b, k)
			encode(b, v[k])
		}
	default:
		panic("mmdb: cannot encode a value of this type")
	}
}

// control writes a field's control byte: its type in the top three bits, or
// 0 there and the type less 7 in the next byte, and its size, which below
// 29 fits the low five bits and up to 284 takes one byte more.
func control(b *bytes.Buffer, typ, size int) {
	first := byte(typ) << 5
	if typ > 7 {
		first = 0
	}
	extra := -1
	switch {
	case size < 29:
		first |= byte(size)
	case size < 285:
		first |= 29
		extra = size - 29
	default:
		panic("mmdb: a value too large for this writer")
	}
	b.WriteByte(first)
	if typ > 7 {
		b.WriteByte(byte(typ - 7))
	}
	if extra >= 0 {
		b.WriteByte(byte(extra))
	}
}
