// Layer: utils — runtime fast-path value normalization
//
// Converts common Go scalar types (`int*`, `uint*`, `float32`, `json.Number`)
// into canonical comparison values with zero reflection on the fast path.
// Keep `normalizeFast` small so Go inlines it on hot matching paths.
package engine

import (
	"encoding/json"
	"reflect"
	"regexp"
	"time"
)

// missingKey marks a field absent from its parent, distinct from an explicit nil.
type missingKey struct{}

var missing any = missingKey{}

// normalize shallowly collapses a Go value into one of the canonical matching
// types: nil, bool, string, int64, float64, time.Time, map[string]any, []any,
// or an opaque comparable value ([N]byte identifiers such as ObjectID).
// Children of maps and slices stay raw; every reader normalizes on access, so
// structs and typed containers are only converted at the levels a query visits.
func normalize(v any) any {
	if norm, ok := normalizeFast(v); ok {
		return norm
	}
	return normalizeReflect(reflect.ValueOf(v))
}

// normalizeFast collapses canonical values, primitive integers/floats, common
// scalar pointers, and json.Number without reflection. It returns ok=false for
// aggregate or custom reflect types (structs, typed slices/maps, interfaces).
func normalizeFast(v any) (any, bool) {
	switch x := v.(type) {
	case nil, missingKey, bool, string, int64, float64, time.Time,
		map[string]any, []any:
		return v, true
	case *regexp.Regexp:
		if x == nil {
			return nil, true
		}
		return x, true
	case int:
		return int64(x), true
	case int32:
		return int64(x), true
	case uint32:
		return int64(x), true
	case float32:
		return float64(x), true
	}
	return normalizeFastExtra(v)
}

func normalizeFastExtra(v any) (any, bool) {
	switch x := v.(type) {
	case int8:
		return int64(x), true
	case int16:
		return int64(x), true
	case uint8:
		return int64(x), true
	case uint16:
		return int64(x), true
	case *int:
		if x == nil {
			return nil, true
		}
		return int64(*x), true
	case *int64:
		if x == nil {
			return nil, true
		}
		return *x, true
	case *float64:
		if x == nil {
			return nil, true
		}
		return *x, true
	case *string:
		if x == nil {
			return nil, true
		}
		return *x, true
	case *bool:
		if x == nil {
			return nil, true
		}
		return *x, true
	case *time.Time:
		if x == nil {
			return nil, true
		}
		return *x, true
	case json.Number:
		return parseJSONNumber(x), true
	}
	return nil, false
}

func parseJSONNumber(x json.Number) any {
	if i, err := x.Int64(); err == nil {
		return i
	}
	if f, err := x.Float64(); err == nil {
		return f
	}
	return string(x)
}

func parseJSONNumberString(s string) any {
	return parseJSONNumber(json.Number(s))
}
