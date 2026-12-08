// Layer: extensions — WithTypeConverter registration & runtime converterRegistry
package engine

import (
	"reflect"
	"unsafe"
)

type converterEntry struct {
	typ            reflect.Type
	convertAny     func(any) any
	convertReflect func(reflect.Value) any
}

type converterRegistry struct {
	entries []converterEntry
	byType  map[reflect.Type]int
	ifaces  []converterEntry
}

func (r *converterRegistry) add(e converterEntry) {
	if e.typ.Kind() == reflect.Interface {
		for i := range r.ifaces {
			if r.ifaces[i].typ == e.typ {
				r.ifaces[i] = e
				return
			}
		}
		r.ifaces = append(r.ifaces, e)
		return
	}
	for i := range r.entries {
		if r.entries[i].typ == e.typ {
			r.entries[i] = e
			return
		}
	}
	idx := len(r.entries)
	r.entries = append(r.entries, e)
	if len(r.entries) > 4 {
		if r.byType == nil {
			r.byType = make(map[reflect.Type]int, len(r.entries))
			for i := range r.entries {
				r.byType[r.entries[i].typ] = i
			}
		} else {
			r.byType[e.typ] = idx
		}
	}
}

func (r *converterRegistry) lookupConcrete(t reflect.Type) (converterEntry, bool) {
	if r == nil || t == nil {
		return converterEntry{}, false
	}
	if r.byType != nil {
		if idx, ok := r.byType[t]; ok {
			return r.entries[idx], true
		}
		return converterEntry{}, false
	}
	for i := range r.entries {
		if r.entries[i].typ == t {
			return r.entries[i], true
		}
	}
	return converterEntry{}, false
}

func (r *converterRegistry) lookupIface(t reflect.Type) (converterEntry, bool) {
	if r == nil || t == nil || len(r.ifaces) == 0 {
		return converterEntry{}, false
	}
	for i := range r.ifaces {
		if t.Implements(r.ifaces[i].typ) {
			return r.ifaces[i], true
		}
	}
	return converterEntry{}, false
}

func (r *converterRegistry) lookup(t reflect.Type) (converterEntry, bool) {
	if entry, ok := r.lookupConcrete(t); ok {
		return entry, true
	}
	return r.lookupIface(t)
}

// applyAny applies a registered converter to v and returns the raw (unnormalized)
// converter output alongside matched=true. Nil pointers/interfaces never invoke
// user callbacks and return (nil, false).
func (r *converterRegistry) applyAny(v any) (any, bool) {
	if r == nil || v == nil {
		return nil, false
	}
	if _, ok := v.(missingKey); ok {
		return nil, false
	}
	t := reflect.TypeOf(v)
	if entry, ok := r.lookup(t); ok {
		if t.Kind() == reflect.Pointer && reflect.ValueOf(v).IsNil() {
			return nil, false
		}
		return entry.convertAny(v), true
	}
	if t.Kind() == reflect.Pointer {
		return r.applyReflect(reflect.ValueOf(v))
	}
	return nil, false
}

// applyReflect walks pointers/interfaces (bounded by maxPointerDepth) and runs
// the first matching converter on the pointer type first (*X) then unwrapped X,
// then interface registrations. Nil pointers return (nil, false) before running fn.
func (r *converterRegistry) applyReflect(rv reflect.Value) (any, bool) {
	if r == nil || !rv.IsValid() {
		return nil, false
	}
	depth := 0
	for rv.IsValid() {
		switch rv.Kind() {
		case reflect.Pointer, reflect.Interface:
			if rv.IsNil() {
				return nil, false
			}
			if rv.Kind() == reflect.Pointer {
				if entry, ok := r.lookup(rv.Type()); ok {
					return entry.convertReflect(rv), true
				}
			}
			depth++
			if depth > maxPointerDepth {
				return nil, false
			}
			rv = rv.Elem()
		default:
			if entry, ok := r.lookup(rv.Type()); ok {
				return entry.convertReflect(rv), true
			}
			return nil, false
		}
	}
	return nil, false
}

// applyNormalized converts and canonicalizes a runtime record value using the
// converter registry without re-entering converters on the output.
func (r *converterRegistry) applyNormalized(v any) (any, bool) {
	out, ok := r.applyAny(v)
	if !ok {
		return nil, false
	}
	return normalize(out), true
}

func (r *converterRegistry) applyReflectNormalized(rv reflect.Value) (any, bool) {
	out, ok := r.applyReflect(rv)
	if !ok {
		return nil, false
	}
	return normalize(out), true
}

// WithTypeConverter registers a symmetric converter for values of type T across
// built-in operators and comparisons. Custom operators still receive raw values.
// T must not be the empty interface `any`.
func WithTypeConverter[T any](fn func(T) any) Option {
	typ := reflect.TypeFor[T]()
	return optionFunc(func(c *CompileConfig) {
		if fn == nil {
			c.addOptionError(invalidOption("WithConverter: nil function for type %v", typ))
			return
		}
		if typ == nil || (typ.Kind() == reflect.Interface && typ.NumMethod() == 0) {
			c.addOptionError(invalidOption("WithConverter: catch-all empty interface `any` is not supported"))
			return
		}
		if c.converters == nil {
			c.converters = &converterRegistry{}
		}
		c.converters.add(converterEntry{
			typ: typ,
			convertAny: func(v any) any {
				return fn(v.(T))
			},
			convertReflect: func(rv reflect.Value) any {
				if rv.CanAddr() && rv.Type() == typ && rv.CanInterface() {
					return fn(*(*T)(unsafe.Pointer(rv.Addr().UnsafePointer())))
				}
				if rv.CanInterface() {
					return fn(rv.Interface().(T))
				}
				return nil
			},
		})
	})
}
