// Layer: match — core matcher interface, dispatch helpers & priority propagation
package engine

import (
	"reflect"
)

// matcher is one node of the compiled tree. match receives a canonical value
// (or missing); matchReflect evaluates an unnormalized reflect.Value directly
// without allocating intermediate maps or []any slices.
type matcher interface {
	match(record any) bool
	matchReflect(rv reflect.Value) bool
	// priority orders sibling matchers so cheaper ones run first.
	priority() int
	// meta describes the node for explain and trace output.
	meta() nodeMeta
	traceNode(record any) (bool, TraceNode)
}

func matchRaw(m matcher, v any) bool {
	if norm, ok := normalizeFast(v); ok {
		return m.match(norm)
	}
	return m.matchReflect(reflect.ValueOf(v))
}

func matchReflectValue(m matcher, rv reflect.Value) bool {
	if rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return m.match(nil)
		}
		return matchRaw(m, rv.Interface())
	}
	return m.matchReflect(rv)
}

type priorityListener interface {
	onPriorityChanged()
}

type childMatcher interface {
	setParent(parent priorityListener)
}

type priorityNode struct {
	parent priorityListener
}

func (n *priorityNode) setParent(parent priorityListener) {
	n.parent = parent
}

func (n *priorityNode) onPriorityChanged() {
	if n.parent != nil {
		n.parent.onPriorityChanged()
	}
}

func attachChild(child matcher, parent priorityListener) {
	if cm, ok := child.(childMatcher); ok {
		cm.setParent(parent)
	}
}
