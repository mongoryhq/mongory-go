package engine

import (
	"reflect"
	"sync/atomic"
)

func init() {
	register("$and", func(ctx *compileCtx, c any) (matcher, error) {
		children, err := buildConditionList(ctx, "$and", c)
		if err != nil {
			return nil, err
		}
		flat := make([]matcher, 0, len(children))
		for _, child := range children {
			if sub, ok := child.(*allOf); ok {
				flat = append(flat, sub.slice()...)
				continue
			}
			flat = append(flat, child)
		}
		sortByPriority(flat)
		return newAllOf(flat), nil
	})
	register("$or", func(ctx *compileCtx, c any) (matcher, error) {
		children, err := buildConditionList(ctx, "$or", c)
		if err != nil {
			return nil, err
		}
		return newAnyOf(children), nil
	})
	register("$nor", func(ctx *compileCtx, c any) (matcher, error) {
		children, err := buildConditionList(ctx, "$nor", c)
		if err != nil {
			return nil, err
		}
		return newNoneOf(children), nil
	})
	register("$not", buildNot)
}

// buildConditionList builds one hash condition per element; an empty list
// yields an empty allOf (matches anything) or anyOf (matches nothing).
func buildConditionList(ctx *compileCtx, operator string, condition any) ([]matcher, error) {
	list, ok := condition.([]any)
	if !ok {
		return nil, invalidCondition("%s needs an array, got %T", operator, condition)
	}
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	children := make([]matcher, 0, len(list))
	for _, item := range list {
		sub, ok := item.(map[string]any)
		if !ok {
			return nil, invalidCondition("%s needs an array of objects, got %T", operator, item)
		}
		child, err := buildHashCondition(ctx, sub)
		if err != nil {
			return nil, err
		}
		children = append(children, child)
	}
	sortByPriority(children)
	return children, nil
}

// notMatcher negates a literal condition, so it also matches missing fields.
// documentOnly is set for negated field paths in a document context: a record
// that cannot hold fields (null, a scalar, a non-document array element) never
// matches, as MongoDB never evaluates a field path against it.
type notMatcher struct {
	priorityNode
	inner        matcher
	documentOnly bool
	getters      *getterRegistry
	field        string
	structKind   atomic.Pointer[structContainer] // first struct type seen by matchReflect
}

type structContainer struct {
	typ reflect.Type
	ok  bool
}

func buildNot(ctx *compileCtx, condition any) (matcher, error) {
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	inner, err := buildLiteral(ctx, condition)
	if err != nil {
		return nil, err
	}
	m := &notMatcher{inner: inner}
	attachChild(inner, m)
	return m, nil
}

func (m *notMatcher) hasFieldHook(rv reflect.Value) bool {
	getter, resolvers := m.getters.resolveFor(rv.Type(), m.field)
	if getter != nil {
		return true
	}
	for _, r := range resolvers {
		if _, ok := r.invoke(rv, r.needPtr, m.field); ok {
			return true
		}
	}
	return false
}

func (m *notMatcher) isDocument(record any) bool {
	if isFieldContainer(record) {
		return true
	}
	if m.getters == nil || record == nil || record == missing {
		return false
	}
	rv, ok := unwrapReflect(reflect.ValueOf(record))
	return ok && m.hasFieldHook(rv)
}

func (m *notMatcher) match(record any) bool {
	if m.documentOnly && !m.isDocument(record) {
		return false
	}
	return !m.inner.match(record)
}

func (m *notMatcher) matchReflect(rv reflect.Value) bool {
	if m.documentOnly && !m.isDocumentReflect(rv) {
		return false
	}
	return !m.inner.matchReflect(rv)
}

// isDocumentReflect caches the struct-type lookup of isFieldContainerReflect,
// keeping the struct hot path free of the shared struct-info cache.
func (m *notMatcher) isDocumentReflect(rv reflect.Value) bool {
	u, ok := unwrapReflect(rv)
	if !ok {
		return false
	}
	if u.Kind() != reflect.Struct {
		return isFieldContainerReflect(u) || (m.getters != nil && m.hasFieldHook(u))
	}
	t := u.Type()
	if c := m.structKind.Load(); c != nil && c.typ == t {
		return c.ok
	}
	isDoc := isFieldContainerReflect(u)
	if isDoc || m.getters == nil || len(m.getters.resolvers) == 0 {
		if !isDoc && m.getters != nil {
			isDoc = m.hasFieldHook(u)
		}
		if m.structKind.Load() == nil {
			m.structKind.CompareAndSwap(nil, &structContainer{typ: t, ok: isDoc})
		}
		return isDoc
	}
	return m.hasFieldHook(u)
}

func (m *notMatcher) priority() int { return 2 + m.inner.priority() }
func (m *notMatcher) meta() nodeMeta {
	return nodeMeta{kind: "not", label: "Not", operator: "$not", priority: m.priority()}
}
func (m *notMatcher) explainChildren() []matcher { return []matcher{m.inner} }
func (m *notMatcher) traceNode(record any) (bool, TraceNode) {
	if m.documentOnly && !m.isDocument(record) {
		return false, newTraceNode(m.meta(), false, record)
	}
	return traceWrappedNode(record, m.meta(), m.inner, true)
}
