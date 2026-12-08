// Layer: compile — literal & implicit array-record AST builders
package engine

import (
	"maps"
	"regexp"
)

func containsCustomOp(m matcher) bool {
	switch x := m.(type) {
	case customOpMatcher:
		return true
	case *extLiteralMatcher:
		return x.hasCustomOp
	case *logicGroup:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *notMatcher:
		return containsCustomOp(x.inner)
	case *arrayElemMatcher:
		return x.raw
	}
	return false
}

func buildLiteral(ctx *compileCtx, condition any) (matcher, error) {
	var (
		dispatched matcher
		err        error
	)
	conv := ctx.convOrNil()
	switch c := condition.(type) {
	case map[string]any:
		dispatched, err = buildHashCondition(ctx, c)
	case *regexp.Regexp:
		if c == nil {
			dispatched, err = buildNull(ctx)
		} else {
			m, merr := addNodeMatcher(ctx, regexMatcher{re: c})
			if merr == nil && conv != nil {
				m = convValueMatcher{conv: conv, inner: m}
			}
			dispatched, err = m, merr
		}
	case nil:
		dispatched, err = buildNull(ctx)
	default:
		dispatched, err = addNodeMatcher(ctx, eqMatcher{condition: c, conv: conv})
	}
	if err != nil {
		return nil, err
	}
	extCtx := ctx.withoutLimits()
	hasCustom := extCtx != nil && len(extCtx.customOps) > 0 && containsCustomOp(dispatched)
	lit := &literalMatcher{
		condition:  condition,
		dispatched: dispatched,
		arrayCtx:   extCtx,
	}
	if !hasCustom {
		attachChild(dispatched, lit)
		return lit, nil
	}
	m := &extLiteralMatcher{literalMatcher: lit, hasCustomOp: true}
	attachChild(dispatched, m)
	return m, nil
}

// buildArrayRecord applies a literal condition to an array value, inheriting
// compile-time extensions (without limits) so converters, getters, and custom
// operators work inside array fields.
func buildArrayRecord(condition any, ctx *compileCtx) (matcher, error) {
	// Index-key fields sit inside the enclosing field path, so a missing
	// element propagates to their sub-fields. Copy: ctx may be shared by
	// concurrent lazy builds.
	local := compileCtx{}
	if ctx != nil {
		local = *ctx
	}
	local.fieldDepth = 1
	ctx = &local
	conv := ctx.convOrNil()
	var children []matcher
	if _, ok := condition.([]any); ok {
		children = append(children, eqMatcher{condition: condition, conv: conv})
	}
	var (
		child matcher
		err   error
	)
	switch c := condition.(type) {
	case map[string]any:
		child, err = buildHashCondition(ctx, splitArrayCondition(ctx, c))
	case *regexp.Regexp:
		if c == nil {
			child, err = buildElemMatch(ctx, map[string]any{"$eq": nil})
		} else {
			child, err = buildElemMatch(ctx, map[string]any{"$regex": c})
		}
	default:
		child, err = buildElemMatch(ctx, map[string]any{"$eq": c})
	}
	if err != nil {
		return nil, err
	}
	children = append(children, child)
	if len(children) == 1 {
		return children[0], nil
	}
	sortByPriority(children)
	return newAnyOf(children), nil
}

// elementOperators apply per element when used directly on an array field.
var elementOperators = map[string]bool{"$gt": true, "$gte": true, "$lt": true, "$lte": true, "$regex": true}

// splitArrayCondition keeps index keys and array-level operators on the array
// itself and groups everything else (including "$options") into an implicit
// $elemMatch.
func splitArrayCondition(ctx *compileCtx, condition map[string]any) map[string]any {
	parsed := map[string]any{}
	elem := map[string]any{}
	explicitElemMatch := false
	for _, key := range sortedKeys(condition) {
		value := condition[key]
		_, isIndex := parseIndexKey(key)
		var (
			customOp  Operator
			isCustom  bool
			isBuiltin bool
		)
		if ctx != nil {
			customOp, isCustom = ctx.customOps[key]
		}
		_, isBuiltin = operators[key]
		switch {
		case isIndex:
			parsed[key] = value
		case key == "$elemMatch":
			if m, ok := value.(map[string]any); ok {
				explicitElemMatch = true
				maps.Copy(elem, m)
			} else {
				parsed[key] = value
			}
		case isCustom:
			if customOp.MatchElements {
				elem[key] = value
			} else {
				parsed[key] = value
			}
		case isBuiltin:
			if isElementOperator(key, value) {
				elem[key] = value
			} else {
				parsed[key] = value
			}
		default:
			elem[key] = value
		}
	}
	// An explicit $elemMatch still needs an element, even when its condition is empty.
	if len(elem) > 0 || explicitElemMatch {
		parsed["$elemMatch"] = elem
	}
	return parsed
}

func isElementOperator(key string, value any) bool {
	if key == "$eq" {
		_, isArray := value.([]any)
		return !isArray
	}
	return elementOperators[key]
}
