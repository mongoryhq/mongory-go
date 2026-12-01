package engine

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
)

// matcher is one node of the compiled tree. match receives a canonical value
// (or missing); matchReflect evaluates an unnormalized reflect.Value directly
// without allocating intermediate maps or []any slices.
type matcher interface {
	match(record any) bool
	matchReflect(rv reflect.Value) bool
	// priority orders sibling matchers so cheaper ones run first.
	priority() int
	// meta describes the node for explain and trace output.
	meta() nodeMeta
	traceNode(record any) (bool, TraceNode)
}

func matchRaw(m matcher, v any) bool {
	if norm, ok := normalizeFast(v); ok {
		return m.match(norm)
	}
	return m.matchReflect(reflect.ValueOf(v))
}

func matchReflectValue(m matcher, rv reflect.Value) bool {
	if rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return m.match(nil)
		}
		return matchRaw(m, rv.Interface())
	}
	return m.matchReflect(rv)
}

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

type priorityListener interface {
	onPriorityChanged()
}

type childMatcher interface {
	setParent(parent priorityListener)
}

type priorityNode struct {
	parent priorityListener
}

func (n *priorityNode) setParent(parent priorityListener) {
	n.parent = parent
}

func (n *priorityNode) onPriorityChanged() {
	if n.parent != nil {
		n.parent.onPriorityChanged()
	}
}

func attachChild(child matcher, parent priorityListener) {
	if cm, ok := child.(childMatcher); ok {
		cm.setParent(parent)
	}
}

type compositeGroup struct {
	priorityNode
	resortMu sync.Mutex
	children atomic.Pointer[[]matcher]
}

func (g *compositeGroup) init(children []matcher, owner priorityListener) {
	g.children.Store(&children)
	for _, c := range children {
		attachChild(c, owner)
	}
}

func (g *compositeGroup) slice() []matcher {
	return *g.children.Load()
}

func (g *compositeGroup) explainChildren() []matcher { return g.slice() }

// groupMeta labels an empty group "<label> (empty)".
func (g *compositeGroup) groupMeta(kind, operator, label string, priority int) nodeMeta {
	if len(g.slice()) == 0 {
		label += " (empty)"
	}
	return nodeMeta{kind: kind, label: label, operator: operator, priority: priority}
}

func (g *compositeGroup) onPriorityChanged() {
	g.resortMu.Lock()
	cur := *g.children.Load()
	next := make([]matcher, len(cur))
	copy(next, cur)
	sortByPriority(next)
	g.children.Store(&next)
	parent := g.parent
	g.resortMu.Unlock()
	if parent != nil {
		parent.onPriorityChanged()
	}
}

// logicGroup implements $and (stopOn=false, invert=false), $or (stopOn=true,
// invert=false), and $nor (stopOn=true, invert=true).
type logicGroup struct {
	compositeGroup
	stopOn bool
	invert bool
}

func newLogicGroup(children []matcher, stopOn, invert bool) *logicGroup {
	m := &logicGroup{stopOn: stopOn, invert: invert}
	m.init(children, m)
	return m
}

func newAllOf(children []matcher) *logicGroup  { return newLogicGroup(children, false, false) }
func newAnyOf(children []matcher) *logicGroup  { return newLogicGroup(children, true, false) }
func newNoneOf(children []matcher) *logicGroup { return newLogicGroup(children, true, true) }

func (m *logicGroup) isAnd() bool { return !m.stopOn && !m.invert }

func (m *logicGroup) match(record any) bool {
	for _, c := range *m.children.Load() {
		if c.match(record) == m.stopOn {
			return m.stopOn != m.invert
		}
	}
	return !m.stopOn != m.invert
}

func (m *logicGroup) matchReflect(rv reflect.Value) bool {
	for _, c := range *m.children.Load() {
		if c.matchReflect(rv) == m.stopOn {
			return m.stopOn != m.invert
		}
	}
	return !m.stopOn != m.invert
}

func (m *logicGroup) priority() int {
	base := 1
	if m.invert {
		base = 2
	}
	return base + sumPriority(*m.children.Load())
}

func (m *logicGroup) meta() nodeMeta {
	switch {
	case m.invert:
		return m.groupMeta("nor", "$nor", "Nor", m.priority())
	case m.stopOn:
		return m.groupMeta("or", "$or", "Or", m.priority())
	default:
		return m.groupMeta("and", "$and", "And", m.priority())
	}
}

func (m *logicGroup) traceNode(record any) (bool, TraceNode) {
	return traceGroupNode(record, m.meta(), m.slice(), m.stopOn, m.invert)
}

func sumPriority(ms []matcher) int {
	total := 0
	for _, c := range ms {
		total += c.priority()
	}
	return total
}

func sortByPriority(ms []matcher) {
	slices.SortStableFunc(ms, func(a, b matcher) int { return a.priority() - b.priority() })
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
