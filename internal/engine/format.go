// Layer: utils — deterministic map-key sorting & safe trace value formatting
package engine

import (
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func safeStringer(v any) (string, bool) {
	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return "nil", true
	}
	if rv.Kind() == reflect.Pointer && rv.IsNil() {
		return "nil", true
	}
	if s, ok := v.(fmt.Stringer); ok {
		return truncateString(s.String(), 64), true
	}
	return "", false
}

func formatTraceValue(v any) string {
	switch x := v.(type) {
	case missingKey:
		return "<missing>"
	case nil:
		return "nil"
	case string, bool, int, int64, float64, time.Time, []any, map[string]any:
		return formatValueSeen(x, nil)
	}
	if s, ok := safeStringer(v); ok {
		return s
	}
	if norm, ok := normalizeFast(v); ok {
		return formatValueSeen(norm, nil)
	}
	return formatValueSeen(normalize(v), nil)
}

func formatValue(v any) string {
	return formatValueSeen(v, nil)
}

func formatValueSeen(v any, seen map[cycleKey]bool) string {
	switch x := v.(type) {
	case missingKey:
		return "<missing>"
	case nil:
		return "nil"
	case string:
		return truncateString(strconv.Quote(x), 64)
	case bool, int, int64, float64:
		return fmt.Sprint(x)
	case time.Time:
		return x.Format(time.RFC3339Nano)
	case []any:
		return formatSliceElems(len(x), reflect.ValueOf(x).Pointer(), func(i int) any { return x[i] }, seen)
	case map[string]any:
		return formatStringMap(x, reflect.ValueOf(x).Pointer(), seen)
	default:
		return formatFallbackValue(x, seen)
	}
}

func formatSliceElems(n int, ptr uintptr, elem func(int) any, seen map[cycleKey]bool) string {
	if n > 0 {
		k := cycleKey{kind: reflect.Slice, ptr: ptr, n: n}
		var ok bool
		if seen, ok = enterTraceCycle(seen, k); !ok {
			return "<cycle>"
		}
		defer delete(seen, k)
	}
	var b strings.Builder
	b.WriteByte('[')
	limit := min(n, 4)
	for i := range limit {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(formatValueSeen(elem(i), seen))
	}
	if n > limit {
		fmt.Fprintf(&b, ", ...(+%d)", n-limit)
	}
	b.WriteByte(']')
	return b.String()
}

func formatStringMap(m map[string]any, ptr uintptr, seen map[cycleKey]bool) string {
	if len(m) > 0 {
		k := cycleKey{kind: reflect.Map, ptr: ptr}
		var ok bool
		if seen, ok = enterTraceCycle(seen, k); !ok {
			return "<cycle>"
		}
		defer delete(seen, k)
	}
	var b strings.Builder
	b.WriteByte('{')
	keys := sortedKeys(m)
	limit := min(len(keys), 4)
	for i := range limit {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%s: %s", strconv.Quote(keys[i]), formatValueSeen(m[keys[i]], seen))
	}
	if len(keys) > limit {
		fmt.Fprintf(&b, ", ...(+%d)", len(keys)-limit)
	}
	b.WriteByte('}')
	return b.String()
}

func formatFallbackValue(x any, seen map[cycleKey]bool) string {
	if s, ok := safeStringer(x); ok {
		return s
	}
	rv := reflect.ValueOf(x)
	if rv.IsValid() {
		switch rv.Kind() {
		case reflect.Slice:
			return formatSliceElems(rv.Len(), rv.Pointer(), func(i int) any { return rv.Index(i).Interface() }, seen)
		case reflect.Map:
			if rv.IsNil() {
				return "nil"
			}
			if rv.Type().Key().Kind() == reflect.String {
				return formatStringMap(reflectMapToAny(rv), rv.Pointer(), seen)
			}
			if rv.Len() > 0 {
				k := cycleKey{kind: reflect.Map, ptr: rv.Pointer()}
				var ok bool
				if seen, ok = enterTraceCycle(seen, k); !ok {
					return "<cycle>"
				}
				defer delete(seen, k)
			}
			var b strings.Builder
			b.WriteByte('{')
			i := 0
			for it := rv.MapRange(); it.Next() && i < 4; i++ {
				if i > 0 {
					b.WriteString(", ")
				}
				fmt.Fprintf(&b, "%s: %s", formatValueSeen(it.Key().Interface(), seen), formatValueSeen(it.Value().Interface(), seen))
			}
			if rv.Len() > 4 {
				fmt.Fprintf(&b, ", ...(+%d)", rv.Len()-4)
			}
			b.WriteByte('}')
			return b.String()
		}
	}
	return truncateString(fmt.Sprintf("%v", x), 64)
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max-3] + "..."
}
