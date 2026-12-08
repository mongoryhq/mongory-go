// Layer: utils — runtime reflect, BSON & time.Time helpers
//
// Handles pointer/interface unwrapping, `time.Time` / `timeValuer` extraction,
// typed slices, maps, and ordered BSON documents (`bson.D` / `bson.E`).
package engine

import (
	"encoding/json"
	"math"
	"reflect"
	"regexp"
	"sync"
	"time"
)

// timeValuer matches BSON datetime types such as primitive.DateTime without
// importing the driver.
type timeValuer interface {
	Time() time.Time
}

var (
	timeType        = reflect.TypeOf(time.Time{})
	timeValuerType  = reflect.TypeOf((*timeValuer)(nil)).Elem()
	jsonNumberType  = reflect.TypeOf(json.Number(""))
	regexpType      = reflect.TypeOf((*regexp.Regexp)(nil))
	structInfoCache sync.Map // reflect.Type -> *structInfo
	timeValuerCache sync.Map // reflect.Type -> bool
)

func hasTimeValuer(t reflect.Type) bool {
	if t.PkgPath() == "" {
		return false
	}
	if cached, ok := timeValuerCache.Load(t); ok {
		return cached.(bool)
	}
	impl := t.Implements(timeValuerType)
	timeValuerCache.Store(t, impl)
	return impl
}

// extractTime returns the time.Time if rv is time.Time or implements timeValuer.
func extractTime(rv reflect.Value) (time.Time, bool) {
	t := rv.Type()
	if t == timeType {
		return rv.Interface().(time.Time), true
	}
	if hasTimeValuer(t) {
		return rv.Interface().(timeValuer).Time(), true
	}
	return time.Time{}, false
}

const maxPointerDepth = 64

// unwrapReflect dereferences pointers and interfaces and maps nil containers
// (slice, map, pointer, interface) to ok=false (representing nil).
// *regexp.Regexp is preserved intact, and pointer cycles stop at maxPointerDepth.
func unwrapReflect(rv reflect.Value) (reflect.Value, bool) {
	depth := 0
	for rv.IsValid() {
		switch rv.Kind() {
		case reflect.Pointer, reflect.Interface:
			if rv.IsNil() {
				return reflect.Value{}, false
			}
			if rv.Kind() == reflect.Pointer && rv.Type() == regexpType {
				return rv, true
			}
			depth++
			if depth > maxPointerDepth {
				return reflect.Value{}, false
			}
			rv = rv.Elem()
		case reflect.Slice, reflect.Map:
			if rv.IsNil() {
				return reflect.Value{}, false
			}
			return rv, true
		default:
			return rv, true
		}
	}
	return reflect.Value{}, false
}

// isReflectList reports whether rv should follow the implicit/explicit array
// path. It excludes bson.D ([]bson.E) and identifier byte arrays ([N]byte).
func isReflectList(rv reflect.Value) bool {
	switch rv.Kind() {
	case reflect.Slice:
		return !rv.IsNil() && !isKeyValueStruct(rv.Type().Elem())
	case reflect.Array:
		return rv.Type().Elem().Kind() != reflect.Uint8
	}
	return false
}

func normalizeLeafReflect(rv reflect.Value) (any, bool) {
	if t, ok := extractTime(rv); ok {
		return t, true
	}
	switch rv.Kind() {
	case reflect.Bool:
		return rv.Bool(), true
	case reflect.String:
		if rv.Type() == jsonNumberType {
			return parseJSONNumberString(rv.String()), true
		}
		return rv.String(), true
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int(), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		if u := rv.Uint(); u <= math.MaxInt64 {
			return int64(u), true
		}
		return float64(rv.Uint()), true
	case reflect.Float32, reflect.Float64:
		return rv.Float(), true
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return rv.Interface(), true // identifier (ObjectID, UUID), not a list
		}
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return rv.Interface(), true
		}
	case reflect.Struct:
		if isRegexStruct(rv.Type()) {
			return map[string]any{"$regex": rv.Field(0).String(), "$options": rv.Field(1).String()}, true
		}
	}
	return nil, false
}

func reflectMapToAny(rv reflect.Value) map[string]any {
	out := make(map[string]any, rv.Len())
	for it := rv.MapRange(); it.Next(); {
		out[it.Key().String()] = it.Value().Interface()
	}
	return out
}

func normalizeReflect(rv reflect.Value) any {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return nil
	}
	if v, handled := normalizeLeafReflect(rv); handled {
		return v
	}
	switch rv.Kind() {
	case reflect.Slice:
		if isKeyValueStruct(rv.Type().Elem()) {
			return orderedDocToMap(rv)
		}
		return sliceToAny(rv)
	case reflect.Array:
		return sliceToAny(rv)
	case reflect.Map:
		return reflectMapToAny(rv)
	case reflect.Struct:
		return structToMap(rv)
	}
	return rv.Interface()
}

// isRegexStruct recognizes BSON regex values such as primitive.Regex:
// a struct of exactly {Pattern string; Options string}. They become a
// {"$regex", "$options"} condition.
func isRegexStruct(t reflect.Type) bool {
	return t.NumField() == 2 &&
		t.Field(0).Name == "Pattern" && t.Field(0).Type.Kind() == reflect.String &&
		t.Field(1).Name == "Options" && t.Field(1).Type.Kind() == reflect.String
}

func sliceToAny(rv reflect.Value) []any {
	out := make([]any, rv.Len())
	for i := range out {
		out[i] = rv.Index(i).Interface()
	}
	return out
}

// isKeyValueStruct recognizes ordered-document elements such as bson.E:
// a struct of exactly {Key string; Value any}.
func isKeyValueStruct(t reflect.Type) bool {
	return t.Kind() == reflect.Struct && t.NumField() == 2 &&
		t.Field(0).Name == "Key" && t.Field(0).Type.Kind() == reflect.String &&
		t.Field(1).Name == "Value" && t.Field(1).Type.Kind() == reflect.Interface
}

// orderedDocToMap converts a bson.D-like slice into a document.
func orderedDocToMap(rv reflect.Value) map[string]any {
	out := make(map[string]any, rv.Len())
	for i := range rv.Len() {
		e := rv.Index(i)
		out[e.Field(0).String()] = e.Field(1).Interface()
	}
	return out
}
