package engine

import (
	"fmt"
	"reflect"
	"strings"
)

func init() {
	register("$eq", func(ctx *compileCtx, c any) (matcher, error) {
		if c == nil {
			return buildNull(ctx)
		}
		return addNodeMatcher(ctx, eqMatcher{condition: c, conv: ctx.convOrNil()})
	})
	register("$ne", func(ctx *compileCtx, c any) (matcher, error) {
		if c == nil {
			// Not lifted here (e.g. under $not or $elemMatch): negate the null condition.
			if err := ctx.addNode(); err != nil {
				return nil, err
			}
			inner, err := buildNull(ctx)
			if err != nil {
				return nil, err
			}
			m := &notMatcher{inner: inner}
			attachChild(inner, m)
			return m, nil
		}
		return addNodeMatcher(ctx, eqMatcher{condition: c, conv: ctx.convOrNil(), negate: true})
	})
	register("$gt", buildOrder("Gt", func(c int) bool { return c > 0 }))
	register("$gte", buildOrder("Gte", func(c int) bool { return c >= 0 }))
	register("$lt", buildOrder("Lt", func(c int) bool { return c < 0 }))
	register("$lte", buildOrder("Lte", func(c int) bool { return c <= 0 }))
}

// eqMatcher matches a value equal to the condition (or an array containing it),
// or its negation when negate is true.
type eqMatcher struct {
	condition any
	conv      *converterRegistry
	negate    bool
}

func (m eqMatcher) matchEq(record any) bool {
	if valuesEqualWith(record, m.condition, m.conv) {
		return true
	}
	if arr, ok := record.([]any); ok {
		for _, e := range arr {
			if valuesEqualWith(e, m.condition, m.conv) {
				return true
			}
		}
	}
	return false
}

func (m eqMatcher) matchEqReflect(rv reflect.Value) bool {
	if valuesEqualReflectWith(rv, m.condition, m.conv) {
		return true
	}
	if list, ok := unwrapReflect(rv); ok && isReflectList(list) {
		for i := range list.Len() {
			if valuesEqualReflectWith(list.Index(i), m.condition, m.conv) {
				return true
			}
		}
	}
	return false
}

func (m eqMatcher) match(record any) bool              { return m.matchEq(record) != m.negate }
func (m eqMatcher) matchReflect(rv reflect.Value) bool { return m.matchEqReflect(rv) != m.negate }
func (m eqMatcher) priority() int {
	if m.negate {
		return 2
	}
	return 1
}
func (m eqMatcher) label() string {
	op := "Eq"
	if m.negate {
		op = "Ne"
	}
	return fmt.Sprintf("%s(%s)", op, formatValue(m.condition))
}
func (m eqMatcher) operator() string {
	if m.negate {
		return "$ne"
	}
	return "$eq"
}
func (m eqMatcher) meta() nodeMeta {
	return nodeMeta{kind: "operator", label: m.label(), operator: m.operator(), priority: m.priority()}
}
func (m eqMatcher) traceNode(record any) (bool, TraceNode) { return traceLeafNode(m, record) }

// orderMatcher implements $gt/$gte/$lt/$lte; incomparable pairs never match.
type orderMatcher struct {
	op        string
	condition any
	accept    func(cmp int) bool
}

func buildOrder(op string, accept func(cmp int) bool) builderFunc {
	return func(ctx *compileCtx, c any) (matcher, error) {
		m := orderMatcher{op: op, condition: c, accept: accept}
		if conv := ctx.convOrNil(); conv != nil {
			return addNodeMatcher(ctx, convValueMatcher{conv: conv, inner: m})
		}
		return addNodeMatcher(ctx, m)
	}
}

func (m orderMatcher) match(record any) bool {
	cmp, ok := compareValues(record, m.condition)
	return ok && m.accept(cmp)
}

func (m orderMatcher) matchReflect(rv reflect.Value) bool {
	cmp, ok := compareReflect(rv, m.condition)
	return ok && m.accept(cmp)
}

func (orderMatcher) priority() int { return 2 }
func (m orderMatcher) label() string {
	return fmt.Sprintf("%s(%s)", m.op, formatValue(m.condition))
}
func (m orderMatcher) meta() nodeMeta {
	return nodeMeta{kind: "operator", label: m.label(), operator: "$" + strings.ToLower(m.op), priority: m.priority()}
}
func (m orderMatcher) traceNode(record any) (bool, TraceNode) { return traceLeafNode(m, record) }
