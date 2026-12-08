// Layer: explain/trace — runtime TraceNode builders & bounded value snapshotting
package engine

import (
	"fmt"
	"math"
	"reflect"
	"strconv"
	"time"
)

func traceStatus(matched bool) TraceStatus {
	if matched {
		return TracePass
	}
	return TraceFail
}

func boolPtr(b bool) *bool { return &b }

func intPtr(i int) *int { return &i }

func recordExists(record any) bool {
	_, isMissing := record.(missingKey)
	return !isMissing
}

func snapshotTraceValue(v any) any {
	return snapshotTraceValueDepth(v, nil, 0)
}

const maxTraceSnapshotDepth = 8

func snapshotTraceValueDepth(v any, seen map[cycleKey]bool, depth int) any {
	if v == nil {
		return nil
	}
	if _, isMissing := v.(missingKey); isMissing {
		return nil
	}
	if depth >= maxTraceSnapshotDepth {
		return formatTraceValue(v)
	}
	switch x := v.(type) {
	case bool, string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return x
	case float32:
		f := float64(x)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'g', -1, 32)
		}
		return f
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return strconv.FormatFloat(x, 'g', -1, 64)
		}
		return x
	case time.Time:
		return x
	case []any:
		if len(x) > 0 {
			k := cycleKey{kind: reflect.Slice, ptr: reflect.ValueOf(x).Pointer(), n: len(x)}
			var ok bool
			if seen, ok = enterTraceCycle(seen, k); !ok {
				return "[cyclic]"
			}
			defer delete(seen, k)
		}
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = snapshotTraceValueDepth(item, seen, depth+1)
		}
		return out
	case map[string]any:
		if len(x) > 0 {
			k := cycleKey{kind: reflect.Map, ptr: reflect.ValueOf(x).Pointer()}
			var ok bool
			if seen, ok = enterTraceCycle(seen, k); !ok {
				return "[cyclic]"
			}
			defer delete(seen, k)
		}
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = snapshotTraceValueDepth(val, seen, depth+1)
		}
		return out
	}

	rv := reflect.ValueOf(v)
	if !rv.IsValid() {
		return nil
	}
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil
		}
		k := cycleKey{kind: reflect.Pointer, typ: rv.Type(), ptr: rv.Pointer()}
		var ok bool
		if seen, ok = enterTraceCycle(seen, k); !ok {
			return "[cyclic]"
		}
		defer delete(seen, k)
		return snapshotTraceValueDepth(rv.Elem().Interface(), seen, depth+1)
	}
	switch rv.Kind() {
	case reflect.Bool:
		return rv.Bool()
	case reflect.String:
		return rv.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return rv.Int()
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return rv.Uint()
	case reflect.Float32, reflect.Float64:
		f := rv.Float()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return strconv.FormatFloat(f, 'g', -1, 64)
		}
		return f
	case reflect.Slice:
		if rv.IsNil() {
			return nil
		}
		if rv.Len() > 0 {
			k := cycleKey{kind: reflect.Slice, ptr: rv.Pointer(), n: rv.Len()}
			var ok bool
			if seen, ok = enterTraceCycle(seen, k); !ok {
				return "[cyclic]"
			}
			defer delete(seen, k)
		}
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			elem := rv.Index(i)
			if elem.CanInterface() {
				out[i] = snapshotTraceValueDepth(elem.Interface(), seen, depth+1)
			}
		}
		return out
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return formatTraceValue(v)
		}
		out := make([]any, rv.Len())
		for i := range rv.Len() {
			elem := rv.Index(i)
			if elem.CanInterface() {
				out[i] = snapshotTraceValueDepth(elem.Interface(), seen, depth+1)
			}
		}
		return out
	case reflect.Map:
		if rv.IsNil() {
			return nil
		}
		if rv.Len() > 0 {
			k := cycleKey{kind: reflect.Map, ptr: rv.Pointer()}
			var ok bool
			if seen, ok = enterTraceCycle(seen, k); !ok {
				return "[cyclic]"
			}
			defer delete(seen, k)
		}
		out := make(map[string]any, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			k := fmt.Sprint(iter.Key().Interface())
			val := iter.Value()
			if val.CanInterface() {
				out[k] = snapshotTraceValueDepth(val.Interface(), seen, depth+1)
			}
		}
		return out
	case reflect.Struct:
		if t, ok := extractTime(rv); ok {
			return t
		}
		return formatTraceValue(v)
	default:
		return formatTraceValue(v)
	}
}

// newTraceNode builds a TraceNode from md, recording the evaluated value.
func newTraceNode(md nodeMeta, matched bool, record any, children ...TraceNode) TraceNode {
	return TraceNode{
		Kind:      md.kind,
		Status:    traceStatus(matched),
		Label:     md.label,
		Priority:  md.priority,
		Operator:  md.operator,
		Field:     md.field,
		ValueText: formatTraceValue(record),
		Value:     snapshotTraceValue(record),
		Exists:    boolPtr(recordExists(record)),
		Children:  children,
	}
}

func traceLeafNode(m matcher, record any) (bool, TraceNode) {
	matched := matchRaw(m, record)
	return matched, newTraceNode(m.meta(), matched, record)
}

func traceGroupNode(record any, md nodeMeta, children []matcher, stopOn, invert bool) (bool, TraceNode) {
	// Empty And matches (stopOn=false), empty Or never matches (stopOn=true).
	matched := !stopOn
	var childNodes []TraceNode
	if len(children) > 0 {
		childNodes = make([]TraceNode, 0, len(children))
	}
	for i, c := range children {
		res, child := c.traceNode(record)
		childNodes = append(childNodes, child)
		if res == stopOn {
			matched = stopOn
			if rem := len(children) - i - 1; rem > 0 {
				childNodes = append(childNodes, TraceNode{
					Kind:         "skip",
					Status:       TraceSkip,
					Label:        fmt.Sprintf("%d remaining branch(es) (short-circuited)", rem),
					SkippedCount: rem,
				})
			}
			break
		}
	}
	if invert {
		matched = !matched
	}
	return matched, newTraceNode(md, matched, record, childNodes...)
}

func traceWrappedNode(record any, md nodeMeta, inner matcher, invert bool) (bool, TraceNode) {
	matched, child := inner.traceNode(record)
	if invert {
		matched = !matched
	}
	return matched, newTraceNode(md, matched, record, child)
}

func enterTraceCycle(seen map[cycleKey]bool, k cycleKey) (map[cycleKey]bool, bool) {
	if seen[k] {
		return seen, false
	}
	if seen == nil {
		seen = map[cycleKey]bool{}
	}
	seen[k] = true
	return seen, true
}
