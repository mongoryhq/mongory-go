// Layer: match — extension-aware field matcher (`WithField` / `WithFieldResolver`)
//
// Isolates custom field-getter and converter overhead so default `fieldMatcher`
// pays zero extension cost on the hot path.
package engine

import (
	"reflect"
)

// extFieldMatcher handles field lookup when compile-time getters/resolvers or
// raw custom-operator values are active, leaving the default fieldMatcher free
// of extra checks.
type extFieldMatcher struct {
	*fieldMatcher
	getters *getterRegistry
	raw     bool
}

func (m *extFieldMatcher) evalLiteral(val any) bool {
	if m.raw {
		return evalMatcherOnRaw(m.literal, val)
	}
	return matchRaw(m.literal, val)
}

func (m *extFieldMatcher) match(record any) bool {
	if m.getters != nil && record != nil && record != missing {
		if rv, ok := unwrapReflect(reflect.ValueOf(record)); ok {
			slot, _ := m.resolveSlot(rv.Type(), m.getters)
			if val, ok := slot.invokeHook(rv, m.field); ok {
				return m.evalLiteral(val)
			}
		}
	}
	value, ok := m.extract(record)
	if !ok {
		return m.isNested && m.evalLiteral(missing)
	}
	return m.evalLiteral(value)
}

func (m *extFieldMatcher) matchReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return m.isNested && m.evalLiteral(missing)
	}
	var slot *fieldSlot
	var info *structInfo
	if m.getters != nil {
		slot, info = m.resolveSlot(rv.Type(), m.getters)
		if val, ok := slot.invokeHook(rv, m.field); ok {
			return m.evalLiteral(val)
		}
	}
	if rv.Kind() == reflect.Struct {
		return m.matchStructFieldExt(rv, slot, info)
	}
	if m.raw && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
		if rv.Kind() == reflect.Slice && isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					if v, ok := elemInterface(entry.Field(1)); ok {
						return m.evalLiteral(v)
					}
					return false
				}
			}
			return evalMatcherOnRaw(m.literal, missing)
		}
		if rv.Kind() == reflect.Array && rv.Type().Elem().Kind() == reflect.Uint8 {
			return m.isNested && m.evalLiteral(missing)
		}
		if i, ok := m.resolveIndex(rv.Len()); ok {
			return matchReflectValueRaw(m.literal, rv.Index(i), true)
		}
		return evalMatcherOnRaw(m.literal, missing)
	}
	return m.fieldMatcher.matchReflect(rv)
}

func (m *extFieldMatcher) matchStructFieldExt(rv reflect.Value, slot *fieldSlot, info *structInfo) bool {
	if slot == nil {
		slot, info = m.resolveSlot(rv.Type(), m.getters)
	}
	if slot.isScalar {
		return m.isNested && m.evalLiteral(missing)
	}
	if slot.isRegex {
		return m.match(normalizeReflect(rv))
	}
	if fv, ok := m.lookupStructField(rv, slot, info); ok {
		return matchReflectValueRaw(m.literal, fv, m.raw)
	}
	return m.evalLiteral(missing)
}

func (m *extFieldMatcher) traceNode(record any) (bool, TraceNode) {
	return m.traceField(record, m.getters)
}
