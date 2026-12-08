// Layer: compile — field matcher construction & MongoDB null-negation lifting
//
// Compiles field paths into `fieldMatcher` / `extFieldMatcher` and lifts
// nested null negations (`$ne: nil`, `$nin` with `nil`) into `notMatcher`.
package engine

import (
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// buildField compiles a field condition. Null negations ($ne: null, $nin with a
// null item), including ones nested under sub-fields, are lifted out and
// compiled as the negation of their positive form over the whole field path,
// so a record with the field missing anywhere along the path never matches
// them, as in MongoDB. Other negative operators stay in place.
func buildField(ctx *compileCtx, field string, condition any) (matcher, error) {
	pos, hasPos, negs := splitNegations(condition)
	if len(negs) == 0 {
		return buildPathField(ctx, field, condition)
	}
	isNested := ctx.inField()
	var getters *getterRegistry
	if !isNested && ctx != nil {
		getters = ctx.getters
	}
	children := make([]matcher, 0, len(negs)+1)
	if hasPos {
		m, err := buildPathField(ctx, field, pos)
		if err != nil {
			return nil, err
		}
		children = append(children, m)
	}
	for _, neg := range negs {
		if err := ctx.addNode(); err != nil {
			return nil, err
		}
		inner, err := buildPathField(ctx, field, neg)
		if err != nil {
			return nil, err
		}
		m := &notMatcher{inner: inner, documentOnly: !isNested, getters: getters, field: field}
		attachChild(inner, m)
		children = append(children, m)
	}
	if len(children) == 1 {
		return children[0], nil
	}
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	sortByPriority(children)
	return newAllOf(children), nil
}

// splitNegations separates null negations from a field condition. Each one is
// returned in its positive form ($eq: null, $in), re-rooted at the field;
// hasPos is false when nothing else remains. Sub-field conditions are searched
// recursively, while operator arguments ($elemMatch, $and, ...) are left as is.
func splitNegations(condition any) (pos any, hasPos bool, negs []any) {
	c, ok := condition.(map[string]any)
	if !ok {
		return condition, true, nil
	}
	rest := make(map[string]any, len(c))
	for _, key := range sortedKeys(c) {
		value := c[key]
		switch {
		case key == "$ne" && value == nil:
			negs = append(negs, map[string]any{"$eq": nil})
		case key == "$nin" && containsNil(value):
			negs = append(negs, map[string]any{"$in": value})
		case strings.HasPrefix(key, "$"):
			rest[key] = value
		default:
			subPos, subHasPos, subNegs := splitNegations(value)
			for _, n := range subNegs {
				negs = append(negs, map[string]any{key: n})
			}
			if subHasPos {
				rest[key] = subPos
			}
		}
	}
	if len(negs) == 0 {
		return condition, true, nil
	}
	if len(rest) == 0 {
		return nil, false, negs
	}
	return rest, true, negs
}

func containsNil(v any) bool {
	items, ok := v.([]any)
	return ok && slices.Contains(items, nil)
}

// buildPathField compiles a condition without negative operators on one field.
func buildPathField(ctx *compileCtx, field string, condition any) (matcher, error) {
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	isNested := ctx.inField()
	ctx.enterField()
	literal, err := buildLiteral(ctx, condition)
	ctx.leaveField()
	if err != nil {
		return nil, err
	}
	index, isIndex := parseIndexKey(field)
	fm := &fieldMatcher{
		field:    field,
		fieldVal: reflect.ValueOf(field),
		index:    index,
		isIndex:  isIndex,
		isNested: isNested,
		literal:  literal,
	}
	attachChild(literal, fm)
	var getters *getterRegistry
	if ctx != nil {
		getters = ctx.getters
	}
	extLit, raw := literal.(*extLiteralMatcher)
	if getters != nil || raw {
		_ = extLit
		return &extFieldMatcher{
			fieldMatcher: fm,
			getters:      getters,
			raw:          raw,
		}, nil
	}
	return fm, nil
}

// parseIndexKey accepts canonical base-10 integers only: "01", "-0" and "+1"
// are field names, not array indexes.
func parseIndexKey(key string) (int, bool) {
	n, err := strconv.Atoi(key)
	if err != nil || strconv.Itoa(n) != key {
		return 0, false
	}
	return n, true
}
