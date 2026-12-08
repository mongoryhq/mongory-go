// Layer: compile — condition normalization, validation & dotted-key expansion
//
// Converts raw caller query inputs into canonical `map[string]any` documents
// before AST construction: rejects cycles, enforces `MaxDepth`, expands dotted
// paths, and merges leaf collisions into `$and`.
package engine

import (
	"reflect"
	"strings"
)

// cycleKey identifies an active container or pointer on the recursion stack so
// cyclic references are rejected without false-positiving on shared DAGs or
// overlapping non-cyclic subslices (distinguished by length n).
type cycleKey struct {
	kind reflect.Kind
	typ  reflect.Type
	ptr  uintptr
	n    int
}

type normOpts struct {
	maxDepth  int
	conv      *converterRegistry
	customOps map[string]Operator
}

// convertRootCondition normalizes a top-level query condition document,
// expands dotted keys (turning leaf collisions into $and clauses), coerces
// typed nil slices passed to list operators into empty []any, runs registered
// converters on built-in arguments while preserving raw custom-op arguments,
// enforces maxDepth, and rejects cyclic values with ErrInvalidCondition.
func convertRootCondition(condition any, cfg CompileConfig) (map[string]any, error) {
	if condition == nil {
		return map[string]any{}, nil
	}
	opts := normOpts{
		maxDepth:  cfg.MaxDepth,
		conv:      cfg.converters,
		customOps: cfg.operators,
	}
	if m, ok := condition.(map[string]any); ok {
		if len(m) == 0 {
			return map[string]any{}, nil
		}
		seen := map[cycleKey]bool{}
		res, err := convertConditionWithSeen(m, 0, opts, seen)
		if err != nil {
			return nil, err
		}
		return res, nil
	}
	seen := map[cycleKey]bool{}
	norm, err := convertAny(condition, false, 0, opts, seen)
	if err != nil {
		return nil, err
	}
	switch c := norm.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return c, nil
	default:
		return nil, invalidCondition("condition must be a document, got %T", condition)
	}
}

func checkDepthLimit(depth, maxDepth int) error {
	if maxDepth > 0 && depth > maxDepth {
		return limitExceeded("condition depth %d exceeds max depth %d", depth, maxDepth)
	}
	return nil
}

// convertConditionWithSeen expands dotted keys into nested conditions
// (preserving leaf collisions inside "$and") and normalizes every value. Keys
// are visited in sorted order so overlapping keys merge deterministically.
func convertConditionWithSeen(condition map[string]any, depth int, opts normOpts, seen map[cycleKey]bool) (map[string]any, error) {
	out := make(map[string]any, len(condition))
	var conflicts []any
	for _, key := range sortedKeys(condition) {
		parts := splitKey(key)
		nextDepth := depth + len(parts)
		if err := checkDepthLimit(nextDepth, opts.maxDepth); err != nil {
			return nil, err
		}
		lastKey := parts[len(parts)-1]
		var val any
		if _, isCustom := opts.customOps[lastKey]; isCustom {
			val = condition[key]
		} else {
			listCtx := isListOperator(lastKey)
			var err error
			val, err = convertAny(condition[key], listCtx, nextDepth, opts, seen)
			if err != nil {
				return nil, err
			}
		}
		if res := mergeExpandedNode(out, expandParts(parts, val)); len(res) > 0 {
			conflicts = append(conflicts, res)
		}
	}
	if len(conflicts) > 0 {
		if existing, ok := out["$and"]; ok {
			if arr, isArr := existing.([]any); isArr {
				out["$and"] = append(arr, conflicts...)
			}
		} else {
			out["$and"] = conflicts
		}
	}
	return out, nil
}

func isListOperator(key string) bool {
	switch key {
	case "$in", "$nin", "$and", "$or", "$nor":
		return true
	}
	return false
}

func convertAny(v any, listCtx bool, depth int, opts normOpts, seen map[cycleKey]bool) (any, error) {
	if opts.conv != nil && v != nil {
		if t := reflect.TypeOf(v); t.Kind() != reflect.Pointer {
			if entry, ok := opts.conv.lookup(t); ok {
				noConv := opts
				noConv.conv = nil
				return convertAny(entry.convertAny(v), listCtx, depth, noConv, seen)
			}
		}
	}
	if norm, ok := normalizeFast(v); ok {
		switch x := norm.(type) {
		case map[string]any:
			if len(x) == 0 {
				return map[string]any{}, nil
			}
			k := cycleKey{kind: reflect.Map, ptr: reflect.ValueOf(x).Pointer()}
			if seen[k] {
				return nil, invalidCondition("condition contains a cyclic reference")
			}
			seen[k] = true
			out, err := convertConditionWithSeen(x, depth, opts, seen)
			delete(seen, k)
			return out, err
		case []any:
			if len(x) == 0 {
				return make([]any, 0), nil
			}
			k := cycleKey{kind: reflect.Slice, ptr: reflect.ValueOf(x).Pointer(), n: len(x)}
			if seen[k] {
				return nil, invalidCondition("condition contains a cyclic reference")
			}
			seen[k] = true
			out, err := convertSliceAny(x, depth, opts, seen)
			delete(seen, k)
			return out, err
		default:
			return x, nil
		}
	}
	return convertReflect(reflect.ValueOf(v), listCtx, depth, opts, seen)
}

func convertSliceAny(x []any, depth int, opts normOpts, seen map[cycleKey]bool) ([]any, error) {
	out := make([]any, len(x))
	for i, e := range x {
		v, err := convertListElem(e, depth, opts, seen)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

func convertListElem(e any, depth int, opts normOpts, seen map[cycleKey]bool) (any, error) {
	// Direct list elements inherit depth since the enclosing key already counted +1;
	// deeper nested arrays/containers increment on entry so [[...]] bombs fail cleanly.
	nextDepth := depth
	if isListValue(e) {
		nextDepth++
		if err := checkDepthLimit(nextDepth, opts.maxDepth); err != nil {
			return nil, err
		}
	}
	return convertAny(e, false, nextDepth, opts, seen)
}

func isListValue(v any) bool {
	if _, ok := v.([]any); ok {
		return true
	}
	if v == nil {
		return false
	}
	if _, ok := v.(missingKey); ok {
		return false
	}
	rv, ok := unwrapReflect(reflect.ValueOf(v))
	return ok && isReflectList(rv)
}

func convertReflect(rv reflect.Value, listCtx bool, depth int, opts normOpts, seen map[cycleKey]bool) (any, error) {
	var pushedBuf [4]cycleKey
	pushed := pushedBuf[:0]
	defer func() {
		for _, k := range pushed {
			delete(seen, k)
		}
	}()

	for rv.IsValid() && (rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface) {
		if rv.IsNil() {
			return nil, nil
		}
		if rv.Kind() == reflect.Pointer {
			t := rv.Type()
			if t == regexpType {
				return rv.Interface(), nil
			}
			k := cycleKey{kind: reflect.Pointer, typ: t, ptr: rv.Pointer()}
			if seen[k] {
				return nil, invalidCondition("condition contains a cyclic reference")
			}
			seen[k] = true
			pushed = append(pushed, k)
			if opts.conv != nil {
				if entry, ok := opts.conv.lookup(t); ok {
					noConv := opts
					noConv.conv = nil
					return convertAny(entry.convertReflect(rv), listCtx, depth, noConv, seen)
				}
			}
		}
		rv = rv.Elem()
	}
	if !rv.IsValid() {
		return nil, nil
	}
	if opts.conv != nil {
		if entry, ok := opts.conv.lookup(rv.Type()); ok {
			noConv := opts
			noConv.conv = nil
			return convertAny(entry.convertReflect(rv), listCtx, depth, noConv, seen)
		}
	}
	if v, handled := normalizeLeafReflect(rv); handled {
		return v, nil
	}
	switch rv.Kind() {
	case reflect.Slice:
		if rv.IsNil() {
			// Typed nil slices passed to array operators ($in/$nin/$and/$or) behave
			// identically to empty slices instead of failing with got <nil>.
			if listCtx && !isKeyValueStruct(rv.Type().Elem()) {
				return make([]any, 0), nil
			}
			return nil, nil
		}
		isKV := isKeyValueStruct(rv.Type().Elem())
		if rv.Len() == 0 {
			if isKV {
				return map[string]any{}, nil
			}
			return make([]any, 0), nil
		}
		k := cycleKey{kind: reflect.Slice, ptr: rv.Pointer(), n: rv.Len()}
		if seen[k] {
			return nil, invalidCondition("condition contains a cyclic reference")
		}
		seen[k] = true
		pushed = append(pushed, k)
		if isKV {
			return convertConditionWithSeen(orderedDocToMap(rv), depth, opts, seen)
		}
		return convertReflectSlice(rv, depth, opts, seen)
	case reflect.Array:
		return convertReflectSlice(rv, depth, opts, seen)
	case reflect.Map:
		if rv.IsNil() {
			return nil, nil
		}
		if rv.Len() == 0 {
			return map[string]any{}, nil
		}
		k := cycleKey{kind: reflect.Map, ptr: rv.Pointer()}
		if seen[k] {
			return nil, invalidCondition("condition contains a cyclic reference")
		}
		seen[k] = true
		pushed = append(pushed, k)
		return convertConditionWithSeen(reflectMapToAny(rv), depth, opts, seen)
	case reflect.Struct:
		return convertConditionWithSeen(structToMap(rv), depth, opts, seen)
	}
	return rv.Interface(), nil
}

func convertReflectSlice(rv reflect.Value, depth int, opts normOpts, seen map[cycleKey]bool) ([]any, error) {
	out := make([]any, rv.Len())
	for i := range out {
		v, err := convertListElem(rv.Index(i).Interface(), depth, opts, seen)
		if err != nil {
			return nil, err
		}
		out[i] = v
	}
	return out, nil
}

// expandParts turns ["a", "b.c"] into {"a": {"b.c": value}}.
func expandParts(parts []string, value any) map[string]any {
	result := map[string]any{parts[len(parts)-1]: value}
	for i := len(parts) - 2; i >= 0; i-- {
		result = map[string]any{parts[i]: result}
	}
	return result
}

// splitKey splits on unescaped dots and unescapes "\.".
func splitKey(key string) []string {
	var parts []string
	var b strings.Builder
	for i := 0; i < len(key); i++ {
		switch {
		case key[i] == '\\' && i+1 < len(key) && key[i+1] == '.':
			b.WriteByte('.')
			i++
		case key[i] == '.':
			parts = append(parts, b.String())
			b.Reset()
		default:
			b.WriteByte(key[i])
		}
	}
	return append(parts, b.String())
}

// mergeExpandedNode merges src (a single dotted-path expansion tree) into dst
// during condition normalization. Non-colliding sub-objects merge recursively;
// leaf collisions return the non-merged residual branch so the caller appends
// it as an explicit $and clause instead of silently overwriting.
func mergeExpandedNode(dst, src map[string]any) map[string]any {
	var residual map[string]any
	for k, sv := range src {
		dv, exists := dst[k]
		if !exists {
			dst[k] = sv
			continue
		}
		if reflect.DeepEqual(dv, sv) {
			continue
		}
		dm, dok := dv.(map[string]any)
		sm, sok := sv.(map[string]any)
		if dok && sok {
			if subResidual := mergeExpandedNode(dm, sm); len(subResidual) > 0 {
				if residual == nil {
					residual = make(map[string]any)
				}
				residual[k] = subResidual
			}
			continue
		}
		if residual == nil {
			residual = make(map[string]any)
		}
		residual[k] = sv
	}
	return residual
}
