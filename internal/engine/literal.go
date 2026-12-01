package engine

import (
	"maps"
	"reflect"
	"regexp"
	"sync"
	"sync/atomic"
)

// literalMatcher matches a field value against a condition that is a plain
// value or a nested condition object. Array values take the MongoDB implicit
// array path instead. When compile-time extensions (converters, getters, or
// custom operators) are active, arrayCtx and hasCustomOp preserve them lazily.
type literalMatcher struct {
	priorityNode
	condition  any
	dispatched matcher
	arrayCtx   *compileCtx // nil limits; nil when no extensions are active

	arrayOnce   sync.Once
	arrayReady  atomic.Bool
	arrayRecord matcher
}

func containsCustomOp(m matcher) bool {
	switch x := m.(type) {
	case customOpMatcher:
		return true
	case *extLiteralMatcher:
		return x.hasCustomOp
	case *allOf:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *anyOf:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *noneOf:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *notMatcher:
		return containsCustomOp(x.inner)
	case *elemMatchMatcher:
		return x.raw
	case *everyMatcher:
		return x.raw
	}
	return false
}

func buildLiteral(ctx *compileCtx, condition any) (matcher, error) {
	var (
		dispatched matcher
		err        error
	)
	conv := ctx.convOrNil()
	switch c := condition.(type) {
	case map[string]any:
		dispatched, err = buildHashCondition(ctx, c)
	case *regexp.Regexp:
		if c == nil {
			dispatched, err = buildNull(ctx)
		} else {
			m, merr := addNodeMatcher(ctx, regexMatcher{re: c})
			if merr == nil && conv != nil {
				m = convValueMatcher{conv: conv, inner: m}
			}
			dispatched, err = m, merr
		}
	case nil:
		dispatched, err = buildNull(ctx)
	default:
		dispatched, err = addNodeMatcher(ctx, eqMatcher{condition: c, conv: conv})
	}
	if err != nil {
		return nil, err
	}
	extCtx := ctx.withoutLimits()
	hasCustom := extCtx != nil && len(extCtx.customOps) > 0 && containsCustomOp(dispatched)
	lit := &literalMatcher{
		condition:  condition,
		dispatched: dispatched,
		arrayCtx:   extCtx,
	}
	if !hasCustom {
		attachChild(dispatched, lit)
		return lit, nil
	}
	m := &extLiteralMatcher{literalMatcher: lit, hasCustomOp: true}
	attachChild(dispatched, m)
	return m, nil
}

type extLiteralMatcher struct {
	*literalMatcher
	hasCustomOp bool
}

func (m *extLiteralMatcher) match(record any) bool {
	if _, ok := record.([]any); ok {
		m.ensureArrayRecord()
		return m.arrayRecord != nil && evalMatcherOnRaw(m.arrayRecord, record)
	}
	return evalMatcherOnRaw(m.dispatched, record)
}

func (m *extLiteralMatcher) matchReflect(rv reflect.Value) bool {
	if unwrapped, ok := unwrapReflect(rv); ok && isReflectList(unwrapped) {
		m.ensureArrayRecord()
		return m.arrayRecord != nil && m.arrayRecord.matchReflect(rv)
	}
	return m.dispatched.matchReflect(rv)
}

func publishArrayRecord(pn *priorityNode, ar matcher, dst *matcher, ready *atomic.Bool) {
	if ar == nil {
		return
	}
	attachChild(ar, pn)
	*dst = ar
	ready.Store(true)
	pn.onPriorityChanged()
}

func (m *literalMatcher) ensureArrayRecord() {
	m.arrayOnce.Do(func() {
		if ar, err := buildArrayRecord(m.condition, m.arrayCtx); err == nil && ar != nil {
			publishArrayRecord(&m.priorityNode, ar, &m.arrayRecord, &m.arrayReady)
		}
	})
}

func (m *literalMatcher) activeMatcher() matcher {
	if m.arrayReady.Load() {
		return m.arrayRecord
	}
	return m.dispatched
}

func evalMatcherOnRaw(m matcher, v any) bool {
	switch x := m.(type) {
	case *extLiteralMatcher:
		if _, ok := v.([]any); ok {
			x.ensureArrayRecord()
			return x.arrayRecord != nil && evalMatcherOnRaw(x.arrayRecord, v)
		}
		if _, ok := v.(missingKey); !ok && v != nil {
			rv := reflect.ValueOf(v)
			if unwrapped, ok := unwrapReflect(rv); ok && isReflectList(unwrapped) {
				x.ensureArrayRecord()
				return x.arrayRecord != nil && x.arrayRecord.matchReflect(rv)
			}
		}
		return evalMatcherOnRaw(x.dispatched, v)
	case *literalMatcher:
		if _, ok := v.([]any); ok {
			x.ensureArrayRecord()
			return x.arrayRecord != nil && evalMatcherOnRaw(x.arrayRecord, v)
		}
		if _, ok := v.(missingKey); !ok && v != nil {
			rv := reflect.ValueOf(v)
			if unwrapped, ok := unwrapReflect(rv); ok && isReflectList(unwrapped) {
				x.ensureArrayRecord()
				return x.arrayRecord != nil && x.arrayRecord.matchReflect(rv)
			}
		}
		return evalMatcherOnRaw(x.dispatched, v)
	case customOpMatcher:
		return x.match(v)
	case *allOf:
		for _, c := range *x.children.Load() {
			if !evalMatcherOnRaw(c, v) {
				return false
			}
		}
		return true
	case *anyOf:
		for _, c := range *x.children.Load() {
			if evalMatcherOnRaw(c, v) {
				return true
			}
		}
		return false
	case *noneOf:
		for _, c := range *x.children.Load() {
			if evalMatcherOnRaw(c, v) {
				return false
			}
		}
		return true
	case *notMatcher:
		if x.documentOnly && !x.isDocument(v) {
			return false
		}
		return !evalMatcherOnRaw(x.inner, v)
	case *elemMatchMatcher:
		return evalListElementsRaw(v, x.inner, true)
	case *everyMatcher:
		return evalListElementsRaw(v, x.inner, false)
	default:
		return matchRaw(m, v)
	}
}

func evalListElementsRaw(v any, inner matcher, stopOn bool) bool {
	if arr, ok := v.([]any); ok {
		if len(arr) == 0 {
			return false
		}
		for _, e := range arr {
			if evalMatcherOnRaw(inner, e) == stopOn {
				return stopOn
			}
		}
		return !stopOn
	}
	if v == nil {
		return false
	}
	if _, isMissing := v.(missingKey); isMissing {
		return false
	}
	return matchListElementsReflect(reflect.ValueOf(v), inner, true, stopOn)
}

func (m *literalMatcher) match(record any) bool {
	if _, ok := record.([]any); ok {
		// Built lazily: building it eagerly at every level doubles the tree
		// per nesting depth.
		m.ensureArrayRecord()
		return m.arrayRecord != nil && m.arrayRecord.match(record)
	}
	return m.dispatched.match(record)
}

func (m *literalMatcher) matchReflect(rv reflect.Value) bool {
	if unwrapped, ok := unwrapReflect(rv); ok {
		if unwrapped.Kind() == reflect.String && unwrapped.Type() == jsonNumberType {
			return m.match(parseJSONNumberString(unwrapped.String()))
		}
		if isReflectList(unwrapped) {
			m.ensureArrayRecord()
			if m.arrayRecord == nil {
				return false
			}
			if m.arrayCtx != nil {
				return m.arrayRecord.matchReflect(rv)
			}
			return m.arrayRecord.matchReflect(unwrapped)
		}
		if m.arrayCtx == nil {
			return m.dispatched.matchReflect(unwrapped)
		}
		return m.dispatched.matchReflect(rv)
	}
	if m.arrayCtx != nil {
		return m.dispatched.matchReflect(rv)
	}
	return m.dispatched.match(nil)
}

func (m *literalMatcher) priority() int  { return m.activeMatcher().priority() }
func (m *literalMatcher) meta() nodeMeta { return m.activeMatcher().meta() }
func (m *literalMatcher) explainChildren() []matcher {
	return explainChildrenOf(m.activeMatcher())
}

func isArrayRecordValue(v any) bool {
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

func (m *literalMatcher) traceNode(record any) (bool, TraceNode) {
	if isArrayRecordValue(record) {
		m.ensureArrayRecord()
		if m.arrayRecord == nil {
			return false, newTraceNode(arrayRecordFailMeta(m.priority()), false, record)
		}
		return m.arrayRecord.traceNode(record)
	}
	return m.dispatched.traceNode(record)
}

// buildNull compiles a null condition, converting record values first when
// converters are registered (e.g. a sql.NullString-like type mapping to nil).
func buildNull(ctx *compileCtx) (matcher, error) {
	return addNodeMatcher(ctx, nullMatcher{conv: ctx.convOrNil()})
}

// nullMatcher implements a null condition (literal null, $eq: null): missing,
// explicit nil, or an array containing a nil element.
type nullMatcher struct {
	conv *converterRegistry
}

func (m nullMatcher) match(record any) bool {
	if record == nil || record == missing {
		return true
	}
	if m.conv != nil {
		if converted, ok := m.conv.applyNormalized(record); ok {
			return (nullMatcher{}).match(converted)
		}
	}
	if arr, ok := record.([]any); ok {
		for _, e := range arr {
			if e == nil {
				return true
			}
			if m.conv != nil {
				if ce, ok := m.conv.applyNormalized(e); ok {
					if ce == nil {
						return true
					}
					continue
				}
			}
			if nv, ok := normalizeFast(e); ok {
				if nv == nil {
					return true
				}
				continue
			}
			if _, ok := unwrapReflect(reflect.ValueOf(e)); !ok {
				return true
			}
		}
	}
	return false
}

func (m nullMatcher) matchReflect(rv reflect.Value) bool {
	u, ok := unwrapReflect(rv)
	if !ok {
		return true
	}
	if m.conv != nil {
		if converted, ok := m.conv.applyReflectNormalized(rv); ok {
			return (nullMatcher{}).match(converted)
		}
	}
	if isReflectList(u) {
		for i := range u.Len() {
			elem := u.Index(i)
			if _, eok := unwrapReflect(elem); !eok {
				return true
			}
			if m.conv != nil {
				if ce, ok := m.conv.applyReflectNormalized(elem); ok && ce == nil {
					return true
				}
			}
		}
	}
	return false
}
func (nullMatcher) priority() int { return 2 }
func (m nullMatcher) meta() nodeMeta {
	return nodeMeta{kind: "null", label: "Eq(nil) | NotExists", priority: m.priority()}
}
func (m nullMatcher) traceNode(record any) (bool, TraceNode) { return traceLeafNode(m, record) }

// buildArrayRecord applies a literal condition to an array value, inheriting
// compile-time extensions (without limits) so converters, getters, and custom
// operators work inside array fields.
func buildArrayRecord(condition any, ctx *compileCtx) (matcher, error) {
	// Index-key fields sit inside the enclosing field path, so a missing
	// element propagates to their sub-fields. Copy: ctx may be shared by
	// concurrent lazy builds.
	local := compileCtx{}
	if ctx != nil {
		local = *ctx
	}
	local.fieldDepth = 1
	ctx = &local
	conv := ctx.convOrNil()
	var children []matcher
	if _, ok := condition.([]any); ok {
		children = append(children, eqMatcher{condition: condition, conv: conv})
	}
	var (
		child matcher
		err   error
	)
	switch c := condition.(type) {
	case map[string]any:
		child, err = buildHashCondition(ctx, splitArrayCondition(ctx, c))
	case *regexp.Regexp:
		if c == nil {
			child, err = buildElemMatch(ctx, map[string]any{"$eq": nil})
		} else {
			child, err = buildElemMatch(ctx, map[string]any{"$regex": c})
		}
	default:
		child, err = buildElemMatch(ctx, map[string]any{"$eq": c})
	}
	if err != nil {
		return nil, err
	}
	children = append(children, child)
	if len(children) == 1 {
		return children[0], nil
	}
	sortByPriority(children)
	return newAnyOf(children), nil
}

// elementOperators apply per element when used directly on an array field.
var elementOperators = map[string]bool{"$gt": true, "$gte": true, "$lt": true, "$lte": true, "$regex": true}

// splitArrayCondition keeps index keys and array-level operators on the array
// itself and groups everything else (including "$options") into an implicit
// $elemMatch.
func splitArrayCondition(ctx *compileCtx, condition map[string]any) map[string]any {
	parsed := map[string]any{}
	elem := map[string]any{}
	explicitElemMatch := false
	for _, key := range sortedKeys(condition) {
		value := condition[key]
		_, isIndex := parseIndexKey(key)
		var (
			customOp  Operator
			isCustom  bool
			isBuiltin bool
		)
		if ctx != nil {
			customOp, isCustom = ctx.customOps[key]
		}
		_, isBuiltin = operators[key]
		switch {
		case isIndex:
			parsed[key] = value
		case key == "$elemMatch":
			if m, ok := value.(map[string]any); ok {
				explicitElemMatch = true
				maps.Copy(elem, m)
			} else {
				parsed[key] = value
			}
		case isCustom:
			if customOp.MatchElements {
				elem[key] = value
			} else {
				parsed[key] = value
			}
		case isBuiltin:
			if isElementOperator(key, value) {
				elem[key] = value
			} else {
				parsed[key] = value
			}
		default:
			elem[key] = value
		}
	}
	// An explicit $elemMatch still needs an element, even when its condition is empty.
	if len(elem) > 0 || explicitElemMatch {
		parsed["$elemMatch"] = elem
	}
	return parsed
}

func isElementOperator(key string, value any) bool {
	if key == "$eq" {
		_, isArray := value.([]any)
		return !isArray
	}
	return elementOperators[key]
}
