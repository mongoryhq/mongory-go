package engine

import "reflect"

// convValueMatcher wraps a scalar built-in leaf matcher ($gt, $gte, $lt, $lte,
// $regex, $present) so registered converters transform incoming record values
// while leaving default (no-converter) matcher structs zero-overhead.
type convValueMatcher struct {
	conv  *converterRegistry
	inner matcher
}

func (m convValueMatcher) match(record any) bool {
	if converted, ok := m.conv.applyNormalized(record); ok {
		return m.inner.match(converted)
	}
	return m.inner.match(record)
}

func (m convValueMatcher) matchReflect(rv reflect.Value) bool {
	if converted, ok := m.conv.applyReflectNormalized(rv); ok {
		return m.inner.match(converted)
	}
	return m.inner.matchReflect(rv)
}

func (m convValueMatcher) priority() int                          { return m.inner.priority() }
func (m convValueMatcher) meta() nodeMeta                         { return m.inner.meta() }
func (m convValueMatcher) explainChildren() []matcher             { return explainChildrenOf(m.inner) }
func (m convValueMatcher) traceNode(record any) (bool, TraceNode) { return traceLeafNode(m, record) }
