// Layer: match — map & slice fast-path field matcher
//
// Handles `map[string]any` and `[]any` field extraction with zero reflection.
// Reflect/struct fast paths live in `field_reflect.go`; custom hooks in `field_ext.go`.
package engine

import (
	"fmt"
	"reflect"
	"regexp"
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

func (m *fieldMatcher) priority() int { return 1 + m.literal.priority() }

func (m *fieldMatcher) meta() nodeMeta {
	return nodeMeta{kind: "field", label: fmt.Sprintf("Field(%q)", m.field), field: m.field, priority: m.priority()}
}

func (m *fieldMatcher) explainChildren() []matcher { return []matcher{m.literal} }
