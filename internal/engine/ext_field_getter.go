// Layer: extensions — WithField / WithFieldResolver registration & getterRegistry
package engine

import (
	"reflect"
	"strings"
	"unsafe"
)

type boundFieldGetter struct {
	needPtr bool
	invoke  func(elemRV reflect.Value, needPtr bool) any
}

type boundFieldResolver struct {
	needPtr bool
	invoke  func(elemRV reflect.Value, needPtr bool, field string) (any, bool)
}

type targetMatcher struct {
	typ     reflect.Type
	isIface bool
	isPtr   bool
	elemTyp reflect.Type
}

func newTargetMatcher[T any]() targetMatcher {
	typ := reflect.TypeFor[T]()
	var elemTyp reflect.Type
	if typ.Kind() == reflect.Pointer {
		elemTyp = typ.Elem()
	}
	return targetMatcher{
		typ:     typ,
		isIface: typ.Kind() == reflect.Interface,
		isPtr:   typ.Kind() == reflect.Pointer,
		elemTyp: elemTyp,
	}
}

func (m targetMatcher) matches(concreteType, ptrConcreteType reflect.Type) (matched, needPtr bool) {
	if m.isIface {
		if concreteType.Implements(m.typ) {
			return true, false
		}
		if ptrConcreteType.Implements(m.typ) {
			return true, true
		}
		return false, false
	}
	if m.isPtr {
		return m.elemTyp == concreteType, true
	}
	return m.typ == concreteType, false
}

type fieldGetterEntry struct {
	seq    int
	target targetMatcher
	field  string
	invoke func(elemRV reflect.Value, needPtr bool) any
}

type fieldResolverEntry struct {
	seq    int
	target targetMatcher
	invoke func(elemRV reflect.Value, needPtr bool, field string) (any, bool)
}

type getterRegistry struct {
	nextSeq   int
	fields    []fieldGetterEntry
	resolvers []fieldResolverEntry
}

func validateCustomTargetType(optName string, typ reflect.Type) error {
	if typ == nil || (typ.Kind() == reflect.Interface && typ.NumMethod() == 0) {
		return invalidOption("%s: catch-all empty interface `any` is not supported", optName)
	}
	elem := typ
	for elem.Kind() == reflect.Pointer {
		elem = elem.Elem()
	}
	if elem.Kind() == reflect.Interface && elem.NumMethod() == 0 {
		return invalidOption("%s: pointer to empty interface is not supported", optName)
	}
	if elem.Kind() != reflect.Struct && elem.Kind() != reflect.Interface && elem.PkgPath() == "" {
		return invalidOption("%s: canonical unnamed type %v is not supported", optName, typ)
	}
	return nil
}

func extractTypedArg[T any](elemRV reflect.Value, needPtr bool) (T, bool) {
	typ := reflect.TypeFor[T]()
	if needPtr {
		if elemRV.CanAddr() && elemRV.CanInterface() {
			if v, ok := elemRV.Addr().Interface().(T); ok {
				return v, true
			}
		}
		if elemRV.CanInterface() {
			cp := reflect.New(elemRV.Type())
			cp.Elem().Set(elemRV)
			if v, ok := cp.Interface().(T); ok {
				return v, true
			}
		}
		var zero T
		return zero, false
	}
	if elemRV.CanAddr() && elemRV.Type() == typ && elemRV.CanInterface() {
		return *(*T)(unsafe.Pointer(elemRV.Addr().UnsafePointer())), true
	}
	if elemRV.CanInterface() {
		if v, ok := elemRV.Interface().(T); ok {
			return v, true
		}
	}
	var zero T
	return zero, false
}

func makeTypedValueInvoker[T any](fn func(T) any) func(elemRV reflect.Value, needPtr bool) any {
	return func(elemRV reflect.Value, needPtr bool) any {
		arg, ok := extractTypedArg[T](elemRV, needPtr)
		if !ok {
			return missing
		}
		return fn(arg)
	}
}

func makeTypedResolverInvoker[T any](fn func(T, string) (any, bool)) func(elemRV reflect.Value, needPtr bool, field string) (any, bool) {
	return func(elemRV reflect.Value, needPtr bool, field string) (any, bool) {
		arg, ok := extractTypedArg[T](elemRV, needPtr)
		if !ok {
			return nil, false
		}
		return fn(arg, field)
	}
}

// WithField binds an explicit getter function to a single field segment on
// values matching T (concrete type, pointer *T, or interface T).
func WithField[T any](name string, get func(T) any) Option {
	typ := reflect.TypeFor[T]()
	return optionFunc(func(c *CompileConfig) {
		if name == "" || strings.HasPrefix(name, "$") {
			c.addOptionError(invalidOption("WithField: invalid field name %q", name))
			return
		}
		if get == nil {
			c.addOptionError(invalidOption("WithField: nil getter for field %q", name))
			return
		}
		if err := validateCustomTargetType("WithField", typ); err != nil {
			c.addOptionError(err)
			return
		}
		if c.getters == nil {
			c.getters = &getterRegistry{}
		}
		c.getters.nextSeq++
		c.getters.fields = append(c.getters.fields, fieldGetterEntry{
			seq:    c.getters.nextSeq,
			target: newTargetMatcher[T](),
			field:  name,
			invoke: makeTypedValueInvoker(get),
		})
	})
}

// WithFieldResolver registers a dynamic per-segment resolver for values matching
// T (concrete type, pointer *T, or interface T). Returning ok=false falls back
// to earlier resolvers and then struct tag / map lookup.
func WithFieldResolver[T any](fn func(rec T, field string) (val any, ok bool)) Option {
	typ := reflect.TypeFor[T]()
	return optionFunc(func(c *CompileConfig) {
		if fn == nil {
			c.addOptionError(invalidOption("WithFieldResolver: nil function for type %v", typ))
			return
		}
		if err := validateCustomTargetType("WithFieldResolver", typ); err != nil {
			c.addOptionError(err)
			return
		}
		if c.getters == nil {
			c.getters = &getterRegistry{}
		}
		c.getters.nextSeq++
		c.getters.resolvers = append(c.getters.resolvers, fieldResolverEntry{
			seq:    c.getters.nextSeq,
			target: newTargetMatcher[T](),
			invoke: makeTypedResolverInvoker(fn),
		})
	})
}

// resolveFor returns the matching static getter (if any) and ordered dynamic
// resolvers (most recently registered first) for (concreteType, field).
func (r *getterRegistry) resolveFor(concreteType reflect.Type, field string) (*boundFieldGetter, []boundFieldResolver) {
	if r == nil || concreteType == nil {
		return nil, nil
	}
	ptrType := reflect.PointerTo(concreteType)
	var staticBest *boundFieldGetter
	// Static fields beat dynamic resolvers; within static fields, exact concrete/*T
	// beats interface match, and latest registration wins ties.
	bestRank := -1
	bestSeq := -1
	for i := range r.fields {
		e := &r.fields[i]
		if e.field != field {
			continue
		}
		matched, needPtr := e.target.matches(concreteType, ptrType)
		if !matched {
			continue
		}
		rank := 1
		if e.target.isIface {
			rank = 0
		}
		if rank > bestRank || (rank == bestRank && e.seq > bestSeq) {
			bestRank = rank
			bestSeq = e.seq
			staticBest = &boundFieldGetter{needPtr: needPtr, invoke: e.invoke}
		}
	}
	var resolvers []boundFieldResolver
	for i := len(r.resolvers) - 1; i >= 0; i-- {
		e := r.resolvers[i]
		if matched, needPtr := e.target.matches(concreteType, ptrType); matched {
			resolvers = append(resolvers, boundFieldResolver{needPtr: needPtr, invoke: e.invoke})
		}
	}
	return staticBest, resolvers
}
