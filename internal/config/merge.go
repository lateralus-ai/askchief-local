package config

import (
	"bytes"
	"encoding/json"
	"reflect"
)

// absent is a field or list item that isn't there.
type absentT struct{}

var absent any = absentT{}

// merge3 is now (the file as it is) with the changes from base to mine
// applied: what mine left as it was in base stays as now has it (another
// writer's change, or a field this version doesn't know); what mine changed
// is mine's. Objects merge field by field, and lists of named items (the
// connections, a selection's objects) item by item, by their name; any
// other value changed on both sides is mine's.
func merge3(base, mine, now []byte) ([]byte, error) {
	var b, m, n any
	for _, p := range []struct {
		raw []byte
		v   *any
	}{{base, &b}, {mine, &m}, {now, &n}} {
		d := json.NewDecoder(bytes.NewReader(p.raw))
		d.UseNumber()
		if err := d.Decode(p.v); err != nil {
			return nil, err
		}
	}
	return json.Marshal(mergeValue(b, m, n))
}

func mergeValue(b, m, n any) any {
	if reflect.DeepEqual(m, b) {
		return n
	}
	if reflect.DeepEqual(n, b) {
		return m
	}
	if mo, ok := m.(map[string]any); ok {
		if no, ok := n.(map[string]any); ok {
			bo, _ := b.(map[string]any)
			out := map[string]any{}
			for _, keys := range []map[string]any{bo, mo, no} {
				for k := range keys {
					if _, done := out[k]; done {
						continue
					}
					if v := mergeValue(field(bo, k), field(mo, k), field(no, k)); v != absent {
						out[k] = v
					}
				}
			}
			return out
		}
	}
	if ml, ok := m.([]any); ok {
		if nl, ok := n.([]any); ok {
			bl, _ := b.([]any)
			if out, ok := mergeList(bl, ml, nl); ok {
				return out
			}
		}
	}
	return m
}

func field(o map[string]any, k string) any {
	if v, ok := o[k]; ok {
		return v
	}
	return absent
}

// mergeList merges lists whose items are all named (see itemID), each item
// with its namesake: mine's items in mine's order, then those another writer
// added. False when an item has no name or two share one.
func mergeList(b, m, n []any) ([]any, bool) {
	bi, ok1 := byID(b)
	mi, ok2 := byID(m)
	ni, ok3 := byID(n)
	if !ok1 || !ok2 || !ok3 {
		return nil, false
	}
	out := []any{}
	for _, item := range m {
		id := itemID(item)
		if v := mergeValue(lookup(bi, id), item, lookup(ni, id)); v != absent {
			out = append(out, v)
		}
	}
	for _, item := range n {
		id := itemID(item)
		_, inBase := bi[id]
		_, inMine := mi[id]
		if !inBase && !inMine {
			out = append(out, item)
		}
	}
	return out, true
}

func lookup(index map[string]any, id string) any {
	if v, ok := index[id]; ok {
		return v
	}
	return absent
}

func byID(l []any) (map[string]any, bool) {
	out := map[string]any{}
	for _, item := range l {
		id := itemID(item)
		if id == "" {
			return nil, false
		}
		if _, dup := out[id]; dup {
			return nil, false
		}
		out[id] = item
	}
	return out, true
}

// itemID names a list item by its database, schema and name fields (a
// connection, a granted object); "" when it has none.
func itemID(item any) string {
	o, ok := item.(map[string]any)
	if !ok {
		return ""
	}
	var id string
	named := false
	for _, k := range []string{"database", "schema", "name"} {
		s, _ := o[k].(string)
		named = named || s != ""
		id += s + "\x00"
	}
	if !named {
		return ""
	}
	return id
}
