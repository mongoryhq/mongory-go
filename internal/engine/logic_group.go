// Layer: match — runtime compositeGroup ($and/$or/$nor) & priority sorting
package engine

import (
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
)

type compositeGroup struct {
	priorityNode
	resortMu sync.Mutex
	children atomic.Pointer[[]matcher]
}

func (g *compositeGroup) init(children []matcher, owner priorityListener) {
	g.children.Store(&children)
	for _, c := range children {
		attachChild(c, owner)
	}
}

func (g *compositeGroup) slice() []matcher {
	return *g.children.Load()
}

func (g *compositeGroup) explainChildren() []matcher { return g.slice() }

// groupMeta labels an empty group "<label> (empty)".
func (g *compositeGroup) groupMeta(kind, operator, label string, priority int) nodeMeta {
	if len(g.slice()) == 0 {
		label += " (empty)"
	}
	return nodeMeta{kind: kind, label: label, operator: operator, priority: priority}
}

func (g *compositeGroup) onPriorityChanged() {
	g.resortMu.Lock()
	cur := *g.children.Load()
	next := make([]matcher, len(cur))
	copy(next, cur)
	sortByPriority(next)
	g.children.Store(&next)
	parent := g.parent
	g.resortMu.Unlock()
	if parent != nil {
		parent.onPriorityChanged()
	}
}

// logicGroup implements $and (stopOn=false, invert=false), $or (stopOn=true,
// invert=false), and $nor (stopOn=true, invert=true).
type logicGroup struct {
	compositeGroup
	stopOn bool
	invert bool
}

func newLogicGroup(children []matcher, stopOn, invert bool) *logicGroup {
	m := &logicGroup{stopOn: stopOn, invert: invert}
	m.init(children, m)
	return m
}

func newAllOf(children []matcher) *logicGroup { return newLogicGroup(children, false, false) }

func newAnyOf(children []matcher) *logicGroup { return newLogicGroup(children, true, false) }

func newNoneOf(children []matcher) *logicGroup { return newLogicGroup(children, true, true) }

func (m *logicGroup) isAnd() bool { return !m.stopOn && !m.invert }

func (m *logicGroup) match(record any) bool {
	for _, c := range *m.children.Load() {
		if c.match(record) == m.stopOn {
			return m.stopOn != m.invert
		}
	}
	return !m.stopOn != m.invert
}

func (m *logicGroup) matchReflect(rv reflect.Value) bool {
	for _, c := range *m.children.Load() {
		if c.matchReflect(rv) == m.stopOn {
			return m.stopOn != m.invert
		}
	}
	return !m.stopOn != m.invert
}

func (m *logicGroup) priority() int {
	base := 1
	if m.invert {
		base = 2
	}
	return base + sumPriority(*m.children.Load())
}

func (m *logicGroup) meta() nodeMeta {
	switch {
	case m.invert:
		return m.groupMeta("nor", "$nor", "Nor", m.priority())
	case m.stopOn:
		return m.groupMeta("or", "$or", "Or", m.priority())
	default:
		return m.groupMeta("and", "$and", "And", m.priority())
	}
}

func (m *logicGroup) traceNode(record any) (bool, TraceNode) {
	return traceGroupNode(record, m.meta(), m.slice(), m.stopOn, m.invert)
}

func sumPriority(ms []matcher) int {
	total := 0
	for _, c := range ms {
		total += c.priority()
	}
	return total
}

func sortByPriority(ms []matcher) {
	slices.SortStableFunc(ms, func(a, b matcher) int { return a.priority() - b.priority() })
}
