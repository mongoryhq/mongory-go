// Layer: match — null / missing value operator matcher
package engine

import (
	"reflect"
)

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
