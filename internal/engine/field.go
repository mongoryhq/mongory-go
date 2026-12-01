package engine

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// fieldMatcher digs one key out of a map (or one index out of an array) and
// hands the value to its literal matcher.
type fieldMatcher struct {
	priorityNode
	field    string
	fieldVal reflect.Value
	index    int
	isIndex  bool
	isNested bool
	literal  matcher
	slot     atomic.Pointer[fieldSlot]
}

type fieldSlot struct {
	typ           reflect.Type
	found         bool
	isScalar      bool // time.Time or implements timeValuer
	isRegex       bool
	field         structField
	hasInlineMaps bool
	getter        *boundFieldGetter
	resolvers     []boundFieldResolver
}

func (s *fieldSlot) invokeHook(rv reflect.Value, field string) (any, bool) {
	if s.getter != nil {
		return s.getter.invoke(rv, s.getter.needPtr), true
	}
	for _, r := range s.resolvers {
		if val, ok := r.invoke(rv, r.needPtr, field); ok {
			return val, true
		}
	}
	return nil, false
}

// buildField compiles a field condition. Null negations ($ne: null, $nin with a
// null item), including ones nested under sub-fields, are lifted out and
// compiled as the negation of their positive form over the whole field path,
// so a record with the field missing anywhere along the path never matches
// them, as in MongoDB. Other negative operators stay in place.
func buildField(ctx *compileCtx, field string, condition any) (matcher, error) {
	pos, hasPos, negs := splitNegations(condition)
	if len(negs) == 0 {
		return buildPathField(ctx, field, condition)
	}
	isNested := ctx.inField()
	var getters *getterRegistry
	if !isNested && ctx != nil {
		getters = ctx.getters
	}
	children := make([]matcher, 0, len(negs)+1)
	if hasPos {
		m, err := buildPathField(ctx, field, pos)
		if err != nil {
			return nil, err
		}
		children = append(children, m)
	}
	for _, neg := range negs {
		if err := ctx.addNode(); err != nil {
			return nil, err
		}
		inner, err := buildPathField(ctx, field, neg)
		if err != nil {
			return nil, err
		}
		m := &notMatcher{inner: inner, documentOnly: !isNested, getters: getters, field: field}
		attachChild(inner, m)
		children = append(children, m)
	}
	if len(children) == 1 {
		return children[0], nil
	}
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	sortByPriority(children)
	return newAllOf(children), nil
}

// splitNegations separates null negations from a field condition. Each one is
// returned in its positive form ($eq: null, $in), re-rooted at the field;
// hasPos is false when nothing else remains. Sub-field conditions are searched
// recursively, while operator arguments ($elemMatch, $and, ...) are left as is.
func splitNegations(condition any) (pos any, hasPos bool, negs []any) {
	c, ok := condition.(map[string]any)
	if !ok {
		return condition, true, nil
	}
	rest := make(map[string]any, len(c))
	for _, key := range sortedKeys(c) {
		value := c[key]
		switch {
		case key == "$ne" && value == nil:
			negs = append(negs, map[string]any{"$eq": nil})
		case key == "$nin" && containsNil(value):
			negs = append(negs, map[string]any{"$in": value})
		case strings.HasPrefix(key, "$"):
			rest[key] = value
		default:
			subPos, subHasPos, subNegs := splitNegations(value)
			for _, n := range subNegs {
				negs = append(negs, map[string]any{key: n})
			}
			if subHasPos {
				rest[key] = subPos
			}
		}
	}
	if len(negs) == 0 {
		return condition, true, nil
	}
	if len(rest) == 0 {
		return nil, false, negs
	}
	return rest, true, negs
}

func containsNil(v any) bool {
	items, ok := v.([]any)
	return ok && slices.Contains(items, nil)
}

// buildPathField compiles a condition without negative operators on one field.
func buildPathField(ctx *compileCtx, field string, condition any) (matcher, error) {
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	isNested := ctx.inField()
	ctx.enterField()
	literal, err := buildLiteral(ctx, condition)
	ctx.leaveField()
	if err != nil {
		return nil, err
	}
	index, isIndex := parseIndexKey(field)
	fm := &fieldMatcher{
		field:    field,
		fieldVal: reflect.ValueOf(field),
		index:    index,
		isIndex:  isIndex,
		isNested: isNested,
		literal:  literal,
	}
	attachChild(literal, fm)
	var getters *getterRegistry
	if ctx != nil {
		getters = ctx.getters
	}
	extLit, raw := literal.(*extLiteralMatcher)
	if getters != nil || raw {
		_ = extLit
		return &extFieldMatcher{
			fieldMatcher: fm,
			getters:      getters,
			raw:          raw,
		}, nil
	}
	return fm, nil
}

func (m *fieldMatcher) buildSlot(t reflect.Type, getters *getterRegistry) (*fieldSlot, *structInfo) {
	slot := &fieldSlot{typ: t}
	var info *structInfo
	if t.Kind() == reflect.Struct {
		info = getStructInfo(t)
		sf, found := info.byName[m.field]
		slot.found = found
		slot.isScalar = info.isTimeValuer
		slot.isRegex = info.isRegex
		slot.field = sf
		slot.hasInlineMaps = len(info.inlineMaps) > 0
	}
	if getters != nil {
		slot.getter, slot.resolvers = getters.resolveFor(t, m.field)
	}
	return slot, info
}

func (m *fieldMatcher) resolveSlot(t reflect.Type, getters *getterRegistry) (*fieldSlot, *structInfo) {
	if slot := m.slot.Load(); slot != nil && slot.typ == t {
		return slot, nil
	}
	slot, info := m.buildSlot(t, getters)
	if m.slot.Load() == nil {
		m.slot.CompareAndSwap(nil, slot)
	}
	return slot, info
}

func (m *fieldMatcher) resolveIndex(n int) (int, bool) {
	if !m.isIndex {
		return 0, false
	}
	i := m.index
	if i < 0 {
		i += n
	}
	return i, i >= 0 && i < n
}

func (m *fieldMatcher) lookupStructField(rv reflect.Value, slot *fieldSlot, info *structInfo) (reflect.Value, bool) {
	if slot.found {
		if slot.field.singleIndex >= 0 {
			return rv.Field(slot.field.singleIndex), true
		}
		if fv, exists := fieldValue(rv, slot.field); exists {
			return fv, true
		}
	}
	if slot.hasInlineMaps {
		if info == nil {
			info = getStructInfo(rv.Type())
		}
		for _, im := range info.inlineMaps {
			if mv, exists := fieldValue(rv, im); exists && !mv.IsNil() {
				if elem := mv.MapIndex(m.fieldVal); elem.IsValid() {
					return elem, true
				}
			}
		}
	}
	return reflect.Value{}, false
}

// isFieldContainer reports whether a field lookup on record yields a value or
// missing, rather than failing because record cannot hold fields.
func isFieldContainer(record any) bool {
	switch record.(type) {
	case map[string]any, []any:
		return true
	case nil, missingKey, bool, string, int, int64, float64, time.Time, *regexp.Regexp:
		return false
	}
	return isFieldContainerReflect(reflect.ValueOf(record))
}

func isFieldContainerReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return false
	}
	switch rv.Kind() {
	case reflect.Map:
		return rv.Type().Key().Kind() == reflect.String
	case reflect.Slice:
		return true
	case reflect.Array:
		return rv.Type().Elem().Kind() != reflect.Uint8
	case reflect.Struct:
		info := getStructInfo(rv.Type())
		return !info.isTimeValuer && !info.isRegex
	}
	return false
}

func (m *fieldMatcher) extract(record any) (any, bool) {
	switch r := record.(type) {
	case map[string]any:
		v, ok := r[m.field]
		if !ok {
			v = missing
		}
		return v, true
	case []any:
		if m.isIndex {
			i := m.index
			if i < 0 {
				i += len(r)
			}
			if i >= 0 && i < len(r) {
				return r[i], true
			}
		}
		return missing, true
	default:
		return nil, false
	}
}

func (m *fieldMatcher) match(record any) bool {
	value, ok := m.extract(record)
	if !ok {
		return m.isNested && m.literal.match(missing)
	}
	return matchRaw(m.literal, value)
}

func (m *fieldMatcher) matchReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return m.isNested && m.literal.match(missing)
	}
	switch rv.Kind() {
	case reflect.Struct:
		return m.matchStructField(rv)
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return m.isNested && m.literal.match(missing)
		}
		elem := rv.MapIndex(m.fieldVal)
		if !elem.IsValid() {
			return m.literal.match(missing)
		}
		return matchReflectValue(m.literal, elem)
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return m.isNested && m.literal.match(missing)
		}
		return m.matchSliceIndex(rv)
	case reflect.Slice:
		if isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					return matchRaw(m.literal, entry.Field(1).Interface())
				}
			}
			return m.literal.match(missing)
		}
		return m.matchSliceIndex(rv)
	}
	return m.isNested && m.literal.match(missing)
}

func elemInterface(v reflect.Value) (any, bool) {
	if !v.IsValid() || !v.CanInterface() {
		return nil, false
	}
	return v.Interface(), true
}

func (m *fieldMatcher) matchStructField(rv reflect.Value) bool {
	slot, info := m.resolveSlot(rv.Type(), nil)
	if slot.isScalar {
		return m.isNested && m.literal.match(missing)
	}
	if slot.isRegex {
		return m.match(normalizeReflect(rv))
	}
	if slot.found && slot.field.singleIndex >= 0 {
		return matchReflectValue(m.literal, rv.Field(slot.field.singleIndex))
	}
	if fv, ok := m.lookupStructField(rv, slot, info); ok {
		return matchReflectValue(m.literal, fv)
	}
	return m.literal.match(missing)
}

func (m *fieldMatcher) matchSliceIndex(rv reflect.Value) bool {
	if i, ok := m.resolveIndex(rv.Len()); ok {
		return matchReflectValue(m.literal, rv.Index(i))
	}
	return m.literal.match(missing)
}

func (m *fieldMatcher) priority() int { return 1 + m.literal.priority() }
func (m *fieldMatcher) meta() nodeMeta {
	return nodeMeta{kind: "field", label: fmt.Sprintf("Field(%q)", m.field), field: m.field, priority: m.priority()}
}
func (m *fieldMatcher) explainChildren() []matcher { return []matcher{m.literal} }

func (m *fieldMatcher) extractTraceValueWithGetters(record any, getters *getterRegistry) (any, bool) {
	if m.gettersMatchableFast(record, getters) {
		return m.extract(record)
	}
	if record == nil {
		return nil, false
	}
	if _, isMissing := record.(missingKey); isMissing {
		return nil, false
	}
	rv, unwrapped := unwrapReflect(reflect.ValueOf(record))
	if !unwrapped {
		if v, ok := m.extract(record); ok {
			return v, true
		}
		return nil, false
	}
	var cachedSlot *fieldSlot
	var cachedInfo *structInfo
	if getters != nil {
		slot, info := m.resolveSlot(rv.Type(), getters)
		cachedSlot = slot
		cachedInfo = info
		if val, ok := slot.invokeHook(rv, m.field); ok {
			return val, true
		}
	}
	if v, ok := m.extract(record); ok {
		return v, true
	}
	switch rv.Kind() {
	case reflect.Struct:
		slot, info := cachedSlot, cachedInfo
		if slot == nil {
			slot, info = m.resolveSlot(rv.Type(), nil)
		}
		if slot.isScalar {
			return nil, false
		}
		if slot.isRegex {
			return m.extract(normalizeReflect(rv))
		}
		if fv, ok := m.lookupStructField(rv, slot, info); ok {
			return elemInterface(fv)
		}
		return missing, true
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return nil, false
		}
		elem := rv.MapIndex(m.fieldVal)
		if !elem.IsValid() {
			return missing, true
		}
		return elemInterface(elem)
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return nil, false
		}
		return m.extractTraceSliceIndex(rv), true
	case reflect.Slice:
		if isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					return elemInterface(entry.Field(1))
				}
			}
			return missing, true
		}
		return m.extractTraceSliceIndex(rv), true
	}
	return nil, false
}

func (m *fieldMatcher) gettersMatchableFast(record any, getters *getterRegistry) bool {
	if getters != nil {
		return false
	}
	switch record.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func (m *fieldMatcher) extractTraceSliceIndex(rv reflect.Value) any {
	if i, ok := m.resolveIndex(rv.Len()); ok {
		if v, ok := elemInterface(rv.Index(i)); ok {
			return v
		}
	}
	return missing
}

func (m *fieldMatcher) traceNode(record any) (bool, TraceNode) {
	return m.traceField(record, nil)
}

// traceField traces the literal against the extracted field value; when the
// value cannot be extracted and missing does not propagate, the field fails.
func (m *fieldMatcher) traceField(record any, getters *getterRegistry) (bool, TraceNode) {
	value, ok := m.extractTraceValueWithGetters(record, getters)
	if !ok {
		if !m.isNested {
			return false, newTraceNode(m.meta(), false, record)
		}
		value = missing
	}
	return traceWrappedNode(value, m.meta(), m.literal, false)
}

// extFieldMatcher handles field lookup when compile-time getters/resolvers or
// raw custom-operator values are active, leaving the default fieldMatcher free
// of extra checks.
type extFieldMatcher struct {
	*fieldMatcher
	getters *getterRegistry
	raw     bool
}

func (m *extFieldMatcher) evalLiteral(val any) bool {
	if m.raw {
		return evalMatcherOnRaw(m.literal, val)
	}
	return matchRaw(m.literal, val)
}

func (m *extFieldMatcher) match(record any) bool {
	if m.getters != nil && record != nil && record != missing {
		if rv, ok := unwrapReflect(reflect.ValueOf(record)); ok {
			slot, _ := m.resolveSlot(rv.Type(), m.getters)
			if val, ok := slot.invokeHook(rv, m.field); ok {
				return m.evalLiteral(val)
			}
		}
	}
	value, ok := m.extract(record)
	if !ok {
		return m.isNested && m.evalLiteral(missing)
	}
	return m.evalLiteral(value)
}

func (m *extFieldMatcher) matchReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return m.isNested && m.evalLiteral(missing)
	}
	var slot *fieldSlot
	var info *structInfo
	if m.getters != nil {
		slot, info = m.resolveSlot(rv.Type(), m.getters)
		if val, ok := slot.invokeHook(rv, m.field); ok {
			return m.evalLiteral(val)
		}
	}
	if rv.Kind() == reflect.Struct {
		return m.matchStructFieldExt(rv, slot, info)
	}
	if m.raw && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
		if rv.Kind() == reflect.Slice && isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					if v, ok := elemInterface(entry.Field(1)); ok {
						return m.evalLiteral(v)
					}
					return false
				}
			}
			return evalMatcherOnRaw(m.literal, missing)
		}
		if rv.Kind() == reflect.Array && rv.Type().Elem().Kind() == reflect.Uint8 {
			return m.isNested && m.evalLiteral(missing)
		}
		if i, ok := m.resolveIndex(rv.Len()); ok {
			return matchReflectValueRaw(m.literal, rv.Index(i), true)
		}
		return evalMatcherOnRaw(m.literal, missing)
	}
	return m.fieldMatcher.matchReflect(rv)
}

func (m *extFieldMatcher) matchStructFieldExt(rv reflect.Value, slot *fieldSlot, info *structInfo) bool {
	if slot == nil {
		slot, info = m.resolveSlot(rv.Type(), m.getters)
	}
	if slot.isScalar {
		return m.isNested && m.evalLiteral(missing)
	}
	if slot.isRegex {
		return m.match(normalizeReflect(rv))
	}
	if fv, ok := m.lookupStructField(rv, slot, info); ok {
		return matchReflectValueRaw(m.literal, fv, m.raw)
	}
	return m.evalLiteral(missing)
}

func (m *extFieldMatcher) traceNode(record any) (bool, TraceNode) {
	return m.traceField(record, m.getters)
}

func matchReflectValueRaw(m matcher, rv reflect.Value, raw bool) bool {
	if rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return m.match(nil)
		}
		if raw {
			return evalMatcherOnRaw(m, rv.Interface())
		}
		return matchRaw(m, rv.Interface())
	}
	return m.matchReflect(rv)
}

// parseIndexKey accepts canonical base-10 integers only: "01", "-0" and "+1"
// are field names, not array indexes.
func parseIndexKey(key string) (int, bool) {
	n, err := strconv.Atoi(key)
	if err != nil || strconv.Itoa(n) != key {
		return 0, false
	}
	return n, true
}
