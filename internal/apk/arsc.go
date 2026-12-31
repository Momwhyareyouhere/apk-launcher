package apk

import (
	"encoding/binary"
	"fmt"
)

// A reader for resources.arsc, the compiled resource table of an APK: just
// enough to look up a resource id (such as the app's @string/app_name or
// @mipmap/ic_launcher) in every configuration it has.

const (
	chunkTable    = 0x0002
	chunkPackage  = 0x0200
	chunkType     = 0x0201
	chunkTypeSpec = 0x0202

	// TypeReference is a value that points to another resource id.
	TypeReference = 0x01
	// TypeString is a value from the table's string pool.
	TypeString = 0x03
	// TypeFirstColor..TypeLastColor are colors (#aarrggbb in Data).
	TypeFirstColor = 0x1c
	TypeLastColor  = 0x1f
)

// ResValue is one value of a resource in one configuration.
type ResValue struct {
	Density  uint16 // 0 default, 120 ldpi ... 640 xxxhdpi, 0xfffe anydpi
	Language string // "" for the default
	SDK      uint16 // minimum Android version, 0 when not limited
	Type     uint8
	Data     uint32
	String   string // for TypeString: the text (often a file path in the APK)
}

// ResTable maps resource ids to their values in each configuration.
type ResTable struct {
	values  map[uint32][]ResValue
	strings map[string]uint32 // the ids of the @string resources, by name
}

// Lookup gives every value the table has for id.
func (t *ResTable) Lookup(id uint32) []ResValue {
	if t == nil {
		return nil
	}
	return t.values[id]
}

// ParseResTable reads a resources.arsc.
func ParseResTable(b []byte) (*ResTable, error) {
	if len(b) < 12 || binary.LittleEndian.Uint16(b) != chunkTable {
		return nil, fmt.Errorf("arsc: not a resource table")
	}
	t := &ResTable{values: map[uint32][]ResValue{}, strings: map[string]uint32{}}
	var global *stringPool
	off := int(binary.LittleEndian.Uint16(b[2:]))
	for off+8 <= len(b) {
		typ := binary.LittleEndian.Uint16(b[off:])
		size := int(binary.LittleEndian.Uint32(b[off+4:]))
		if size < 8 || off+size > len(b) {
			return nil, fmt.Errorf("arsc: bad chunk at %d", off)
		}
		chunk := b[off : off+size]
		switch typ {
		case chunkStringPool:
			p, err := parseStringPool(chunk)
			if err != nil {
				return nil, fmt.Errorf("arsc: %w", err)
			}
			global = p
		case chunkPackage:
			if err := t.parsePackage(chunk, global); err != nil {
				return nil, err
			}
		}
		off += size
	}
	return t, nil
}

func (t *ResTable) parsePackage(b []byte, global *stringPool) error {
	if len(b) < 284 {
		return fmt.Errorf("arsc: package chunk too short")
	}
	hdr := int(binary.LittleEndian.Uint16(b[2:]))
	pkgID := binary.LittleEndian.Uint32(b[8:])
	// the names of the resource types and of the resources
	pool := func(at int) *stringPool {
		o := int(binary.LittleEndian.Uint32(b[at:]))
		if o < hdr || o+8 > len(b) {
			return nil
		}
		size := int(binary.LittleEndian.Uint32(b[o+4:]))
		if size < 8 || o+size > len(b) {
			return nil
		}
		p, _ := parseStringPool(b[o : o+size])
		return p
	}
	types, keys := pool(268), pool(276)
	off := hdr
	for off+8 <= len(b) {
		typ := binary.LittleEndian.Uint16(b[off:])
		size := int(binary.LittleEndian.Uint32(b[off+4:]))
		if size < 8 || off+size > len(b) {
			return fmt.Errorf("arsc: bad chunk in package at %d", off)
		}
		if typ == chunkType {
			var names *stringPool
			if size >= 20 && types != nil && b[off+8] > 0 && types.at(uint32(b[off+8])-1) == "string" {
				names = keys
			}
			t.parseType(b[off:off+size], pkgID, global, names)
		}
		off += size
	}
	return nil
}

func (t *ResTable) parseType(b []byte, pkgID uint32, global, names *stringPool) {
	if len(b) < 20 {
		return
	}
	hdr := int(binary.LittleEndian.Uint16(b[2:]))
	typeID := uint32(b[8])
	flags := b[9]
	count := int(binary.LittleEndian.Uint32(b[12:]))
	entriesStart := int(binary.LittleEndian.Uint32(b[16:]))
	var v ResValue
	if cfg := b[20:]; len(cfg) >= 28 {
		if l := cfg[8:10]; l[0] != 0 && l[0]&0x80 == 0 {
			v.Language = string(l)
		}
		v.Density = binary.LittleEndian.Uint16(cfg[14:])
		v.SDK = binary.LittleEndian.Uint16(cfg[24:])
	}
	const (
		sparse   = 0x01
		offset16 = 0x02
	)
	entry := func(idx int, eoff int) {
		p := entriesStart + eoff
		if p+8 > len(b) {
			return
		}
		esize := int(binary.LittleEndian.Uint16(b[p:]))
		eflags := binary.LittleEndian.Uint16(b[p+2:])
		val := v
		key := binary.LittleEndian.Uint32(b[p+4:])
		switch {
		case eflags&0x0008 != 0: // compact: the value is in the entry
			key = uint32(esize) // such an entry has its name here
			val.Type = uint8(eflags >> 8)
			val.Data = binary.LittleEndian.Uint32(b[p+4:])
		case eflags&0x0001 != 0: // complex (a style or array): not needed here
			return
		default:
			q := p + esize
			if q+8 > len(b) {
				return
			}
			val.Type = b[q+3]
			val.Data = binary.LittleEndian.Uint32(b[q+4:])
		}
		if val.Type == TypeString && global != nil {
			val.String = global.at(val.Data)
		}
		id := pkgID<<24 | typeID<<16 | uint32(idx)
		t.values[id] = append(t.values[id], val)
		if names != nil {
			t.strings[names.at(key)] = id
		}
	}
	idx := hdr
	for i := 0; i < count; i++ {
		switch {
		case flags&sparse != 0:
			if idx+4 > len(b) {
				return
			}
			entry(int(binary.LittleEndian.Uint16(b[idx:])), int(binary.LittleEndian.Uint16(b[idx+2:]))*4)
			idx += 4
		case flags&offset16 != 0:
			if idx+2 > len(b) {
				return
			}
			if o := binary.LittleEndian.Uint16(b[idx:]); o != 0xffff {
				entry(i, int(o)*4)
			}
			idx += 2
		default:
			if idx+4 > len(b) {
				return
			}
			if o := binary.LittleEndian.Uint32(b[idx:]); o != 0xffffffff {
				entry(i, int(o))
			}
			idx += 4
		}
	}
}

// String resolves id to text: the default language first, then English,
// then any; references are followed. "" when there is none.
func (t *ResTable) String(id uint32) string {
	for depth := 0; depth < 8; depth++ {
		vals := t.Lookup(id)
		if len(vals) == 0 {
			return ""
		}
		best := vals[0]
		for _, v := range vals {
			if v.Language == "" {
				best = v
				break
			}
			if v.Language == "en" {
				best = v
			}
		}
		switch best.Type {
		case TypeString:
			return best.String
		case TypeReference:
			id = best.Data
		default:
			return ""
		}
	}
	return ""
}

// StringNamed is the text of @string/name, "" when there is none.
func (t *ResTable) StringNamed(name string) string {
	if t == nil {
		return ""
	}
	id, ok := t.strings[name]
	if !ok {
		return ""
	}
	return t.String(id)
}
