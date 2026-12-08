// Layer: match — semantic $in / $nin matcher (linear scan + set delegation)
//
// O(1) type-bucketed hash lookup for large sets lives in `op_inclusion_set.go`.
package engine

import (
	"fmt"
	"reflect"
	"slices"
)

const inSetThreshold = 16

func init() {
	register("$in", func(ctx *compileCtx, c any) (matcher, error) { return buildIn(ctx, "$in", c, false) })
	register("$nin", func(ctx *compileCtx, c any) (matcher, error) { return buildIn(ctx, "$nin", c, true) })
}

// inMatcher matches a value equal to any listed item; an array value matches
// when it shares at least one element with the list. A null item also matches
// a missing field, as in MongoDB. $nin negates it.
type inMatcher struct {
	items   []any
	set     *inLookup // populated when len(items) >= inSetThreshold
	conv    *converterRegistry
	negate  bool
	hasNull bool
}

func buildIn(ctx *compileCtx, operator string, condition any, negate bool) (matcher, error) {
	items, ok := condition.([]any)
	if !ok {
		return nil, invalidCondition("%s needs an array, got %T", operator, condition)
	}
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	var set *inLookup
	if len(items) >= inSetThreshold {
		set = buildInLookup(items)
	}
	return inMatcher{
		items:   items,
		set:     set,
		conv:    ctx.convOrNil(),
		negate:  negate,
		hasNull: slices.Contains(items, nil),
	}, nil
}

func (m inMatcher) match(record any) bool {
	found := false
	if arr, ok := record.([]any); ok {
		for _, e := range arr {
			if found = m.contains(e); found {
				break
			}
		}
	} else {
		found = m.contains(record)
	}
	return found != m.negate
}

func (m inMatcher) matchReflect(rv reflect.Value) bool {
	found := false
	if list, ok := unwrapReflect(rv); ok && isReflectList(list) {
		for i := range list.Len() {
			if found = m.containsReflect(list.Index(i)); found {
				break
			}
		}
	} else {
		found = m.containsReflect(rv)
	}
	return found != m.negate
}

func (m inMatcher) contains(v any) bool {
	if v == missing {
		return m.hasNull
	}
	if m.conv != nil {
		if converted, ok := m.conv.applyNormalized(v); ok {
			return m.containsWith(converted, nil)
		}
	}
	return m.containsWith(v, m.conv)
}

func (m inMatcher) containsWith(v any, conv *converterRegistry) bool {
	if m.set != nil {
		return m.set.containsWith(v, conv)
	}
	for _, item := range m.items {
		if valuesEqualWith(v, item, conv) {
			return true
		}
	}
	return false
}

func (m inMatcher) containsReflect(rv reflect.Value) bool {
	if m.conv != nil {
		if converted, ok := m.conv.applyReflectNormalized(rv); ok {
			return m.containsWith(converted, nil)
		}
	}
	if m.set != nil {
		return m.set.containsReflectWith(rv, m.conv)
	}
	for _, item := range m.items {
		if valuesEqualReflectWith(rv, item, m.conv) {
			return true
		}
	}
	return false
}

func (m inMatcher) priority() int {
	base := 2 + len(m.items)/8
	if m.set != nil {
		base = 3 + len(m.set.fallback)/8
	}
	if m.negate {
		return base + 1
	}
	return base
}

func (m inMatcher) label() string {
	op := "In"
	if m.negate {
		op = "Nin"
	}
	return fmt.Sprintf("%s(%s)", op, formatValue(m.items))
}

func (m inMatcher) operator() string {
	if m.negate {
		return "$nin"
	}
	return "$in"
}

func (m inMatcher) meta() nodeMeta {
	return nodeMeta{kind: "operator", label: m.label(), operator: m.operator(), priority: m.priority()}
}

func (m inMatcher) traceNode(record any) (bool, TraceNode) { return traceLeafNode(m, record) }
