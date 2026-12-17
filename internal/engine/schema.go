// Layer: compile — compile-time struct schema validation (`WithStructSchema`)
package engine

import (
	"reflect"
	"strings"
)

// WithStructSchema validates every field path referenced by a condition at
// Compile time against the exported fields (and mongory/bson/json tags, plus
// any registered WithField / WithFieldResolver hooks) of struct type T (or *T).
// Passing a non-struct type fails Compile with ErrInvalidOption; referencing an
// unknown or misspelled field fails Compile with ErrInvalidCondition.
func WithStructSchema[T any]() Option {
	orig := reflect.TypeFor[T]()
	t := unwrapPtrType(orig)
	return optionFunc(func(c *CompileConfig) {
		if t == nil || t.Kind() != reflect.Struct {
			c.addOptionError(invalidOption("WithStructSchema requires a struct type, got %v", orig))
			return
		}
		c.schemaType = t
	})
}

func unwrapPtrType(t reflect.Type) reflect.Type {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	return t
}

func (r *getterRegistry) allowsFieldOnType(concreteType reflect.Type, field string) bool {
	if r == nil {
		return false
	}
	ptrType := reflect.PointerTo(concreteType)
	for _, f := range r.fields {
		if f.field == field {
			if matched, _ := f.target.matches(concreteType, ptrType); matched {
				return true
			}
		}
	}
	for _, res := range r.resolvers {
		if matched, _ := res.target.matches(concreteType, ptrType); matched {
			return true
		}
	}
	return false
}

func validateStructSchema(doc map[string]any, curType reflect.Type, cfg CompileConfig) error {
	return validateSchemaNode(doc, curType, "", cfg)
}

func validateSchemaNode(node map[string]any, curType reflect.Type, path string, cfg CompileConfig) error {
	curType = unwrapPtrType(curType)
	if curType == nil || curType.Kind() == reflect.Interface || curType.Kind() == reflect.Map {
		return nil
	}

	for _, k := range sortedKeys(node) {
		val := node[k]
		if strings.HasPrefix(k, "$") {
			if err := validateSchemaOp(k, val, curType, path, cfg); err != nil {
				return err
			}
			continue
		}

		fullPath := k
		if path != "" {
			fullPath = path + "." + k
		}

		switch curType.Kind() {
		case reflect.Slice, reflect.Array:
			elemType := unwrapPtrType(curType.Elem())
			if _, isIdx := parseIndexKey(k); isIdx {
				if subDoc, ok := val.(map[string]any); ok {
					if err := validateSchemaNode(subDoc, elemType, fullPath, cfg); err != nil {
						return err
					}
				}
				continue
			}
			if elemType == nil || elemType.Kind() == reflect.Interface || elemType.Kind() == reflect.Map {
				continue
			}
			if elemType.Kind() == reflect.Struct {
				if err := validateStructField(k, val, elemType, fullPath, cfg); err != nil {
					return err
				}
				continue
			}
			return invalidCondition("unknown field %q for schema %s", fullPath, curType)

		case reflect.Struct:
			if err := validateStructField(k, val, curType, fullPath, cfg); err != nil {
				return err
			}

		default:
			return invalidCondition("unknown field %q on non-struct type %s", fullPath, curType)
		}
	}
	return nil
}

func validateStructField(field string, val any, structType reflect.Type, fullPath string, cfg CompileConfig) error {
	info := getStructInfo(structType)
	if sf, ok := info.byName[field]; ok {
		fieldType := structType.FieldByIndex(sf.index).Type
		if subDoc, ok := val.(map[string]any); ok {
			return validateSchemaNode(subDoc, fieldType, fullPath, cfg)
		}
		return nil
	}
	if len(info.inlineMaps) > 0 {
		return nil
	}
	if cfg.getters.allowsFieldOnType(structType, field) {
		return nil
	}
	return invalidCondition("unknown field %q for schema %s", fullPath, structType)
}

func validateSchemaOp(op string, val any, curType reflect.Type, path string, cfg CompileConfig) error {
	switch op {
	case "$and", "$or", "$nor":
		arr, ok := val.([]any)
		if !ok {
			return nil
		}
		for _, item := range arr {
			if subDoc, ok := item.(map[string]any); ok {
				if err := validateSchemaNode(subDoc, curType, path, cfg); err != nil {
					return err
				}
			}
		}
	case "$not":
		if subDoc, ok := val.(map[string]any); ok {
			return validateSchemaNode(subDoc, curType, path, cfg)
		}
	case "$elemMatch", "$every":
		if curType.Kind() == reflect.Slice || curType.Kind() == reflect.Array {
			if subDoc, ok := val.(map[string]any); ok {
				return validateSchemaNode(subDoc, curType.Elem(), path, cfg)
			}
		}
	}
	return nil
}
