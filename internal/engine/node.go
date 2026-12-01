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

// allOf matches when every child matches; empty matches anything.
type allOf struct {
	compositeGroup
}

func newAllOf(children []matcher) *allOf {
	m := &allOf{}
	m.init(children, m)
	return m
}

func (m *allOf) match(record any) bool {
	for _, c := range *m.children.Load() {
		if !c.match(record) {
			return false
		}
	}
	return true
}

func (m *allOf) matchReflect(rv reflect.Value) bool {
	for _, c := range *m.children.Load() {
		if !c.matchReflect(rv) {
			return false
		}
	}
	return true
}

func (m *allOf) priority() int  { return 1 + sumPriority(*m.children.Load()) }
func (m *allOf) meta() nodeMeta { return m.groupMeta("and", "$and", "And", m.priority()) }
func (m *allOf) traceNode(record any) (bool, TraceNode) {
	return traceGroupNode(record, m.meta(), m.slice(), false, false)
}

// anyOf matches when some child matches.
type anyOf struct {
	compositeGroup
}

func newAnyOf(children []matcher) *anyOf {
	m := &anyOf{}
	m.init(children, m)
	return m
}

func (m *anyOf) match(record any) bool {
	for _, c := range *m.children.Load() {
		if c.match(record) {
			return true
		}
	}
	return false
}

func (m *anyOf) matchReflect(rv reflect.Value) bool {
	for _, c := range *m.children.Load() {
		if c.matchReflect(rv) {
			return true
		}
	}
	return false
}

func (m *anyOf) priority() int  { return 1 + sumPriority(*m.children.Load()) }
func (m *anyOf) meta() nodeMeta { return m.groupMeta("or", "$or", "Or", m.priority()) }
func (m *anyOf) traceNode(record any) (bool, TraceNode) {
	return traceGroupNode(record, m.meta(), m.slice(), true, false)
}

// noneOf matches when no child matches; empty matches anything.
type noneOf struct {
	compositeGroup
}

func newNoneOf(children []matcher) *noneOf {
	m := &noneOf{}
	m.init(children, m)
	return m
}

func (m *noneOf) match(record any) bool {
	for _, c := range *m.children.Load() {
		if c.match(record) {
			return false
		}
	}
	return true
}

func (m *noneOf) matchReflect(rv reflect.Value) bool {
	for _, c := range *m.children.Load() {
		if c.matchReflect(rv) {
			return false
		}
	}
	return true
}

func (m *noneOf) priority() int  { return 2 + sumPriority(*m.children.Load()) }
func (m *noneOf) meta() nodeMeta { return m.groupMeta("nor", "$nor", "Nor", m.priority()) }
func (m *noneOf) traceNode(record any) (bool, TraceNode) {
	return traceGroupNode(record, m.meta(), m.slice(), true, true)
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
		var (
			child matcher
			err   error
		)
		customOp, isCustom := ctx.customOp(key)
		build, isOperator := operators[key]
		switch {
		case isCustom:
			var prev int
			if prev, err = ctx.enter(); err == nil {
				child, err = buildCustomOp(ctx, key, customOp, condition[key])
				ctx.leave(prev)
			}
		case key == "$options":
			if _, ok := condition["$regex"]; ok {
				continue
			}
			err = invalidCondition("$options needs a sibling $regex")
		case key == "$regex":
			var prev int
			if prev, err = ctx.enter(); err == nil {
				child, err = buildRegex(ctx, condition[key], condition["$options"])
				ctx.leave(prev)
			}
		case isOperator:
			var prev int
			if prev, err = ctx.enter(); err == nil {
				child, err = build(ctx, condition[key])
				ctx.leave(prev)
			}
		case strings.HasPrefix(key, "$"):
			err = invalidCondition("unknown operator %s", key)
		default:
			var prev int
			if prev, err = ctx.enter(); err == nil {
				child, err = buildField(ctx, key, condition[key])
				ctx.leave(prev)
			}
		}
		if err != nil {
			return nil, err
		}
		rawCount++
		if sub, ok := child.(*allOf); ok {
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
