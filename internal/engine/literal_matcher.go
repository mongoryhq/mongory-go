// Layer: match — runtime literalMatcher & lazy array-record publication
package engine

import (
	"reflect"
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

func (m *literalMatcher) evalRaw(v any) bool {
	if _, ok := v.([]any); ok {
		m.ensureArrayRecord()
		return m.arrayRecord != nil && evalMatcherOnRaw(m.arrayRecord, v)
	}
	if _, ok := v.(missingKey); !ok && v != nil {
		rv := reflect.ValueOf(v)
		if unwrapped, ok := unwrapReflect(rv); ok && isReflectList(unwrapped) {
			m.ensureArrayRecord()
			return m.arrayRecord != nil && m.arrayRecord.matchReflect(rv)
		}
	}
	return evalMatcherOnRaw(m.dispatched, v)
}

func evalMatcherOnRaw(m matcher, v any) bool {
	switch x := m.(type) {
	case *extLiteralMatcher:
		return x.evalRaw(v)
	case *literalMatcher:
		return x.evalRaw(v)
	case customOpMatcher:
		return x.match(v)
	case *logicGroup:
		for _, c := range *x.children.Load() {
			if evalMatcherOnRaw(c, v) == x.stopOn {
				return x.stopOn != x.invert
			}
		}
		return !x.stopOn != x.invert
	case *notMatcher:
		if x.documentOnly && !x.isDocument(v) {
			return false
		}
		return !evalMatcherOnRaw(x.inner, v)
	case *arrayElemMatcher:
		return matchListElements(v, x.inner, true, x.stopOn)
	default:
		return matchRaw(m, v)
	}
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

func (m *literalMatcher) priority() int { return m.activeMatcher().priority() }

func (m *literalMatcher) meta() nodeMeta { return m.activeMatcher().meta() }

func (m *literalMatcher) explainChildren() []matcher {
	return explainChildrenOf(m.activeMatcher())
}

func (m *literalMatcher) traceNode(record any) (bool, TraceNode) {
	if isListValue(record) {
		m.ensureArrayRecord()
		if m.arrayRecord == nil {
			return false, newTraceNode(arrayRecordFailMeta(m.priority()), false, record)
		}
		return m.arrayRecord.traceNode(record)
	}
	return m.dispatched.traceNode(record)
}
