// Layer: compile — operator registry, compileCtx budget tracking & buildHashCondition
package engine

import (
	"fmt"
	"strings"
)

type builderFunc func(ctx *compileCtx, condition any) (matcher, error)

var operators = map[string]builderFunc{}

// register is only called from init functions.
func register(operator string, fn builderFunc) {
	if _, dup := operators[operator]; dup {
		panic("mongory: duplicate operator " + operator)
	}
	operators[operator] = fn
}

func invalidCondition(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidCondition}, args...)...)
}

func limitExceeded(format string, args ...any) error {
	return fmt.Errorf("%w: %w: "+format, append([]any{ErrInvalidCondition, ErrLimitExceeded}, args...)...)
}

type compileCtx struct {
	maxDepth   int
	maxNodes   int
	depth      int
	nodes      int
	fieldDepth int
	conv       *converterRegistry
	getters    *getterRegistry
	customOps  map[string]Operator
}

func newCompileCtx(cfg CompileConfig) *compileCtx {
	return &compileCtx{
		maxDepth:  cfg.MaxDepth,
		maxNodes:  cfg.MaxNodes,
		conv:      cfg.converters,
		getters:   cfg.getters,
		customOps: cfg.operators,
	}
}

func (c *compileCtx) withoutLimits() *compileCtx {
	if c == nil || (c.conv == nil && c.getters == nil && len(c.customOps) == 0) {
		return nil
	}
	return &compileCtx{
		conv:      c.conv,
		getters:   c.getters,
		customOps: c.customOps,
	}
}

func (c *compileCtx) convOrNil() *converterRegistry {
	if c == nil {
		return nil
	}
	return c.conv
}

func (c *compileCtx) customOp(key string) (Operator, bool) {
	if c == nil || len(c.customOps) == 0 {
		return Operator{}, false
	}
	op, ok := c.customOps[key]
	return op, ok
}

func (c *compileCtx) addNode() error {
	if c == nil || c.maxNodes <= 0 {
		return nil
	}
	if c.nodes >= c.maxNodes {
		return limitExceeded("matcher node count exceeds max nodes %d", c.maxNodes)
	}
	c.nodes++
	return nil
}

func addNodeMatcher(ctx *compileCtx, m matcher) (matcher, error) {
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	return m, nil
}

func (c *compileCtx) enter() (int, error) {
	if c == nil {
		return 0, nil
	}
	prev := c.depth
	c.depth++
	if err := checkDepthLimit(c.depth, c.maxDepth); err != nil {
		return prev, err
	}
	return prev, nil
}

func (c *compileCtx) leave(prev int) {
	if c != nil {
		c.depth = prev
	}
}

func (c *compileCtx) inField() bool {
	return c != nil && c.fieldDepth > 0
}

func (c *compileCtx) enterField() {
	if c != nil {
		c.fieldDepth++
	}
}

func (c *compileCtx) leaveField() {
	if c != nil && c.fieldDepth > 0 {
		c.fieldDepth--
	}
}

func (c *compileCtx) resetField() int {
	if c == nil {
		return 0
	}
	saved := c.fieldDepth
	c.fieldDepth = 0
	return saved
}

func (c *compileCtx) restoreField(saved int) {
	if c != nil {
		c.fieldDepth = saved
	}
}

// buildHashCondition ANDs one matcher per key: per-compile custom operators,
// registered built-in operators, unknown "$" key rejection, or field lookups.
// "$options" is consumed by its sibling "$regex". Nested non-empty allOf nodes
// are flattened so priority sorting operates across the combined conjunction.
func buildHashCondition(ctx *compileCtx, condition map[string]any) (matcher, error) {
	children := make([]matcher, 0, len(condition))
	rawCount := 0
	for _, key := range sortedKeys(condition) {
		customOp, isCustom := ctx.customOp(key)
		build, isOperator := operators[key]
		if !isCustom && key == "$options" {
			if _, ok := condition["$regex"]; ok {
				continue
			}
			return nil, invalidCondition("$options needs a sibling $regex")
		}
		if !isCustom && !isOperator && strings.HasPrefix(key, "$") {
			return nil, invalidCondition("unknown operator %s", key)
		}
		prev, err := ctx.enter()
		if err != nil {
			return nil, err
		}
		var child matcher
		switch {
		case isCustom:
			child, err = buildCustomOp(ctx, key, customOp, condition[key])
		case key == "$regex":
			child, err = buildRegex(ctx, condition[key], condition["$options"])
		case isOperator:
			child, err = build(ctx, condition[key])
		default:
			child, err = buildField(ctx, key, condition[key])
		}
		ctx.leave(prev)
		if err != nil {
			return nil, err
		}
		rawCount++
		if sub, ok := child.(*logicGroup); ok && sub.isAnd() {
			children = append(children, sub.slice()...)
			continue
		}
		children = append(children, child)
	}
	if rawCount == 1 {
		if len(children) == 1 {
			return children[0], nil
		}
		sortByPriority(children)
		return newAllOf(children), nil
	}
	if err := ctx.addNode(); err != nil {
		return nil, err
	}
	sortByPriority(children)
	return newAllOf(children), nil
}
