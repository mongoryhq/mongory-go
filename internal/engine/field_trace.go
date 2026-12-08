// Layer: explain/trace — field extraction & TraceNode emission
package engine

import (
	"reflect"
)

func (m *fieldMatcher) extractTraceValueWithGetters(record any, getters *getterRegistry) (any, bool) {
	if m.gettersMatchableFast(record, getters) {
		return m.extract(record)
	}
	if record == nil {
		return nil, false
	}
	if _, isMissing := record.(missingKey); isMissing {
		return nil, false
	}
	rv, unwrapped := unwrapReflect(reflect.ValueOf(record))
	if !unwrapped {
		if v, ok := m.extract(record); ok {
			return v, true
		}
		return nil, false
	}
	var cachedSlot *fieldSlot
	var cachedInfo *structInfo
	if getters != nil {
		slot, info := m.resolveSlot(rv.Type(), getters)
		cachedSlot = slot
		cachedInfo = info
		if val, ok := slot.invokeHook(rv, m.field); ok {
			return val, true
		}
	}
	if v, ok := m.extract(record); ok {
		return v, true
	}
	switch rv.Kind() {
	case reflect.Struct:
		slot, info := cachedSlot, cachedInfo
		if slot == nil {
			slot, info = m.resolveSlot(rv.Type(), nil)
		}
		if slot.isScalar {
			return nil, false
		}
		if slot.isRegex {
			return m.extract(normalizeReflect(rv))
		}
		if fv, ok := m.lookupStructField(rv, slot, info); ok {
			return elemInterface(fv)
		}
		return missing, true
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return nil, false
		}
		elem := rv.MapIndex(m.fieldVal)
		if !elem.IsValid() {
			return missing, true
		}
		return elemInterface(elem)
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return nil, false
		}
		return m.extractTraceSliceIndex(rv), true
	case reflect.Slice:
		if isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					return elemInterface(entry.Field(1))
				}
			}
			return missing, true
		}
		return m.extractTraceSliceIndex(rv), true
	}
	return nil, false
}

func (m *fieldMatcher) gettersMatchableFast(record any, getters *getterRegistry) bool {
	if getters != nil {
		return false
	}
	switch record.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

func (m *fieldMatcher) extractTraceSliceIndex(rv reflect.Value) any {
	if i, ok := m.resolveIndex(rv.Len()); ok {
		if v, ok := elemInterface(rv.Index(i)); ok {
			return v
		}
	}
	return missing
}

func (m *fieldMatcher) traceNode(record any) (bool, TraceNode) {
	return m.traceField(record, nil)
}

// traceField traces the literal against the extracted field value; when the
// value cannot be extracted and missing does not propagate, the field fails.
func (m *fieldMatcher) traceField(record any, getters *getterRegistry) (bool, TraceNode) {
	value, ok := m.extractTraceValueWithGetters(record, getters)
	if !ok {
		if !m.isNested {
			return false, newTraceNode(m.meta(), false, record)
		}
		value = missing
	}
	return traceWrappedNode(value, m.meta(), m.literal, false)
}
