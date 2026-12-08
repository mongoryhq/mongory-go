// Layer: utils — cached struct field & tag reflection metadata
//
// Inspects Go struct layouts once per `reflect.Type` (honoring `mongory`,
// `bson`, and `json` tags plus `,inline` embedding) and caches metadata in `sync.Map`.
package engine

import (
	"reflect"
	"slices"
	"strings"
)

type structField struct {
	name        string
	index       []int
	singleIndex int // index[0] when len(index) == 1, else -1
	inlineMap   bool
}

type structInfo struct {
	fields       []structField
	byName       map[string]structField
	inlineMaps   []structField
	isTimeValuer bool
	isRegex      bool
}

func fieldValue(rv reflect.Value, f structField) (reflect.Value, bool) {
	if f.singleIndex >= 0 {
		return rv.Field(f.singleIndex), true
	}
	cur := rv
	for i, idx := range f.index {
		if i > 0 && cur.Kind() == reflect.Pointer {
			if cur.IsNil() {
				return reflect.Value{}, false
			}
			cur = cur.Elem()
		}
		cur = cur.Field(idx)
	}
	return cur, true
}

func structIsPresent(rv reflect.Value) bool {
	info := getStructInfo(rv.Type())
	for _, f := range info.fields {
		fv, ok := fieldValue(rv, f)
		if !ok {
			continue
		}
		if !f.inlineMap {
			return true
		}
		if fv.Len() > 0 {
			return true
		}
	}
	return false
}

func structToMap(rv reflect.Value) map[string]any {
	info := getStructInfo(rv.Type())
	out := make(map[string]any, len(info.fields))
	var inlineMaps []reflect.Value
	for _, f := range info.fields {
		fv, ok := fieldValue(rv, f)
		if !ok {
			continue // field promoted through a nil inline pointer
		}
		if f.inlineMap {
			inlineMaps = append(inlineMaps, fv)
			continue
		}
		out[f.name] = fv.Interface()
	}
	// Inline map entries never override declared fields.
	for _, m := range inlineMaps {
		for it := m.MapRange(); it.Next(); {
			if k := it.Key().String(); !hasKey(out, k) {
				out[k] = it.Value().Interface()
			}
		}
	}
	return out
}

func hasKey(m map[string]any, k string) bool {
	_, ok := m[k]
	return ok
}

func getStructInfo(t reflect.Type) *structInfo {
	if cached, ok := structInfoCache.Load(t); ok {
		return cached.(*structInfo)
	}
	var fields []structField
	collectStructFields(t, nil, map[string]bool{}, map[reflect.Type]bool{}, &fields)
	byName := make(map[string]structField, len(fields))
	var inlineMaps []structField
	for i := range fields {
		if len(fields[i].index) == 1 {
			fields[i].singleIndex = fields[i].index[0]
		} else {
			fields[i].singleIndex = -1
		}
		if fields[i].inlineMap {
			inlineMaps = append(inlineMaps, fields[i])
		} else {
			byName[fields[i].name] = fields[i]
		}
	}
	info := &structInfo{
		fields:       fields,
		byName:       byName,
		inlineMaps:   inlineMaps,
		isTimeValuer: t == timeType || hasTimeValuer(t),
		isRegex:      isRegexStruct(t),
	}
	cached, _ := structInfoCache.LoadOrStore(t, info)
	return cached.(*structInfo)
}

// collectStructFields resolves exported struct fields only (including exported
// fields promoted through an unexported anonymous ",inline" struct): key
// precedence is mongory tag, bson tag, json tag, bare tag, or the exact Go field
// name (no lowercasing). "-" tags also fall back to the exact Go field name.
// Only fields tagged ",inline" are flattened; direct fields are added before
// inlined ones, so a shallower field shadows a deeper one. visiting guards
// recursive ",inline" pointer types against stack overflow.
func collectStructFields(t reflect.Type, prefix []int, seen map[string]bool, visiting map[reflect.Type]bool, out *[]structField) {
	if visiting[t] {
		return
	}
	visiting[t] = true
	defer delete(visiting, t)

	var inlined []reflect.StructField
	for i := range t.NumField() {
		sf := t.Field(i)
		if !sf.IsExported() {
			if sf.Anonymous && derefType(sf.Type).Kind() == reflect.Struct {
				if _, inline := structFieldKey(sf); inline {
					inlined = append(inlined, sf)
				}
			}
			continue
		}
		name, inline := structFieldKey(sf)
		index := append(slices.Clone(prefix), i)
		if inline {
			switch ft := derefType(sf.Type); {
			case ft.Kind() == reflect.Struct:
				inlined = append(inlined, sf)
				continue
			case ft.Kind() == reflect.Map && ft.Key().Kind() == reflect.String:
				*out = append(*out, structField{index: index, inlineMap: true})
				continue
			}
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		*out = append(*out, structField{name: name, index: index})
	}
	for _, sf := range inlined {
		collectStructFields(derefType(sf.Type), append(slices.Clone(prefix), sf.Index...), seen, visiting, out)
	}
}

func derefType(t reflect.Type) reflect.Type {
	if t.Kind() == reflect.Pointer {
		return t.Elem()
	}
	return t
}

var structTagOrder = []string{"mongory", "bson", "json"}

// structFieldKey resolves a struct field key by checking mongory, bson, json,
// and bare (without "key:") tags in order; the first explicit name wins,
// otherwise it falls back to sf.Name without lowercasing. Empty names (such
// as ",omitempty") and "-" tags yield no name so resolution continues to the
// next tag or sf.Name (json:"-," keeps literal "-").
func structFieldKey(sf reflect.StructField) (name string, inline bool) {
	for _, key := range structTagOrder {
		tag, ok := sf.Tag.Lookup(key)
		if !ok {
			continue
		}
		n, tagInline := parseFieldTag(tag, key == "json")
		inline = inline || tagInline
		if n != "" {
			return n, inline
		}
	}
	if !strings.Contains(string(sf.Tag), ":") {
		n, tagInline := parseFieldTag(string(sf.Tag), false)
		inline = inline || tagInline
		if n != "" {
			return n, inline
		}
	}
	return sf.Name, inline
}

func parseFieldTag(tag string, isJSON bool) (name string, inline bool) {
	if isJSON && tag == "-" {
		return "", false
	}
	n, opts, _ := strings.Cut(tag, ",")
	inline = hasInlineOption(opts)
	if !isJSON && n == "-" {
		return "", inline
	}
	return n, inline
}

func hasInlineOption(opts string) bool {
	for opts != "" {
		var opt string
		opt, opts, _ = strings.Cut(opts, ",")
		if opt == "inline" {
			return true
		}
	}
	return false
}
