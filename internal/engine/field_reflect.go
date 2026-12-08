// Layer: match — reflect & atomic fieldSlot fast-path lookup
//
// Evaluates struct fields and typed slices via lock-free `atomic.Pointer[fieldSlot]`
// caching to achieve `0 allocs/op` on repeated struct matching.
package engine

import (
	"reflect"
)

type fieldSlot struct {
	typ           reflect.Type
	found         bool
	isScalar      bool // time.Time or implements timeValuer
	isRegex       bool
	field         structField
	hasInlineMaps bool
	getter        *boundFieldGetter
	resolvers     []boundFieldResolver
}

func (s *fieldSlot) invokeHook(rv reflect.Value, field string) (any, bool) {
	if s.getter != nil {
		return s.getter.invoke(rv, s.getter.needPtr), true
	}
	for _, r := range s.resolvers {
		if val, ok := r.invoke(rv, r.needPtr, field); ok {
			return val, true
		}
	}
	return nil, false
}

func (m *fieldMatcher) buildSlot(t reflect.Type, getters *getterRegistry) (*fieldSlot, *structInfo) {
	slot := &fieldSlot{typ: t}
	var info *structInfo
	if t.Kind() == reflect.Struct {
		info = getStructInfo(t)
		sf, found := info.byName[m.field]
		slot.found = found
		slot.isScalar = info.isTimeValuer
		slot.isRegex = info.isRegex
		slot.field = sf
		slot.hasInlineMaps = len(info.inlineMaps) > 0
	}
	if getters != nil {
		slot.getter, slot.resolvers = getters.resolveFor(t, m.field)
	}
	return slot, info
}

func (m *fieldMatcher) resolveSlot(t reflect.Type, getters *getterRegistry) (*fieldSlot, *structInfo) {
	if slot := m.slot.Load(); slot != nil && slot.typ == t {
		return slot, nil
	}
	slot, info := m.buildSlot(t, getters)
	if m.slot.Load() == nil {
		m.slot.CompareAndSwap(nil, slot)
	}
	return slot, info
}

func (m *fieldMatcher) lookupStructField(rv reflect.Value, slot *fieldSlot, info *structInfo) (reflect.Value, bool) {
	if slot.found {
		if slot.field.singleIndex >= 0 {
			return rv.Field(slot.field.singleIndex), true
		}
		if fv, exists := fieldValue(rv, slot.field); exists {
			return fv, true
		}
	}
	if slot.hasInlineMaps {
		if info == nil {
			info = getStructInfo(rv.Type())
		}
		for _, im := range info.inlineMaps {
			if mv, exists := fieldValue(rv, im); exists && !mv.IsNil() {
				if elem := mv.MapIndex(m.fieldVal); elem.IsValid() {
					return elem, true
				}
			}
		}
	}
	return reflect.Value{}, false
}

func isFieldContainerReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return false
	}
	switch rv.Kind() {
	case reflect.Map:
		return rv.Type().Key().Kind() == reflect.String
	case reflect.Slice:
		return true
	case reflect.Array:
		return rv.Type().Elem().Kind() != reflect.Uint8
	case reflect.Struct:
		info := getStructInfo(rv.Type())
		return !info.isTimeValuer && !info.isRegex
	}
	return false
}

func (m *fieldMatcher) matchReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return m.isNested && m.literal.match(missing)
	}
	switch rv.Kind() {
	case reflect.Struct:
		return m.matchStructField(rv)
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return m.isNested && m.literal.match(missing)
		}
		elem := rv.MapIndex(m.fieldVal)
		if !elem.IsValid() {
			return m.literal.match(missing)
		}
		return matchReflectValue(m.literal, elem)
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return m.isNested && m.literal.match(missing)
		}
		return m.matchSliceIndex(rv)
	case reflect.Slice:
		if isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					return matchRaw(m.literal, entry.Field(1).Interface())
				}
			}
			return m.literal.match(missing)
		}
		return m.matchSliceIndex(rv)
	}
	return m.isNested && m.literal.match(missing)
}

func elemInterface(v reflect.Value) (any, bool) {
	if !v.IsValid() || !v.CanInterface() {
		return nil, false
	}
	return v.Interface(), true
}

func (m *fieldMatcher) matchStructField(rv reflect.Value) bool {
	slot, info := m.resolveSlot(rv.Type(), nil)
	if slot.isScalar {
		return m.isNested && m.literal.match(missing)
	}
	if slot.isRegex {
		return m.match(normalizeReflect(rv))
	}
	if slot.found && slot.field.singleIndex >= 0 {
		return matchReflectValue(m.literal, rv.Field(slot.field.singleIndex))
	}
	if fv, ok := m.lookupStructField(rv, slot, info); ok {
		return matchReflectValue(m.literal, fv)
	}
	return m.literal.match(missing)
}

func (m *fieldMatcher) matchSliceIndex(rv reflect.Value) bool {
	if i, ok := m.resolveIndex(rv.Len()); ok {
		return matchReflectValue(m.literal, rv.Index(i))
	}
	return m.literal.match(missing)
}

func matchReflectValueRaw(m matcher, rv reflect.Value, raw bool) bool {
	if rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return m.match(nil)
		}
		if raw {
			return evalMatcherOnRaw(m, rv.Interface())
		}
		return matchRaw(m, rv.Interface())
	}
	return m.matchReflect(rv)
}
