package engine

import (
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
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

// literalMatcher matches a field value against a condition that is a plain
// value or a nested condition object. Array values take the MongoDB implicit
// array path instead.
type literalMatcher struct {
	priorityNode
	condition  any
	dispatched matcher

	arrayOnce   sync.Once
	arrayReady  atomic.Bool
	arrayRecord matcher
}

func containsCustomOp(m matcher) bool {
	switch x := m.(type) {
	case customOpMatcher:
		return true
	case *extLiteralMatcher:
		return x.hasCustomOp
	case *allOf:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *anyOf:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *noneOf:
		for _, c := range *x.children.Load() {
			if containsCustomOp(c) {
				return true
			}
		}
	case *notMatcher:
		return containsCustomOp(x.inner)
	case *elemMatchMatcher:
		return x.raw
	case *everyMatcher:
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
	if extCtx == nil {
		m := &literalMatcher{condition: condition, dispatched: dispatched}
		attachChild(dispatched, m)
		return m, nil
	}
	hasCustom := len(extCtx.customOps) > 0 && containsCustomOp(dispatched)
	m := &extLiteralMatcher{
		condition:   condition,
		dispatched:  dispatched,
		arrayCtx:    extCtx,
		hasCustomOp: hasCustom,
	}
	attachChild(dispatched, m)
	return m, nil
}

func publishArrayRecord(pn *priorityNode, ar matcher, dst *matcher, ready *atomic.Bool) {
	if ar == nil {
		return
	}
	attachChild(ar, pn)
	*dst = ar
	ready.Store(true)
	pn.onPriorityChanged()
}

func (m *literalMatcher) ensureArrayRecord() {
	m.arrayOnce.Do(func() {
		if ar, err := buildArrayRecord(m.condition, nil); err == nil && ar != nil {
			publishArrayRecord(&m.priorityNode, ar, &m.arrayRecord, &m.arrayReady)
		}
	})
}

func (m *literalMatcher) activeMatcher() matcher {
	if m.arrayReady.Load() {
		return m.arrayRecord
	}
	return m.dispatched
}

func evalMatcherOnRaw(m matcher, v any) bool {
	switch x := m.(type) {
	case *extLiteralMatcher:
		if _, ok := v.([]any); ok {
			x.ensureArrayRecord()
			return x.arrayRecord != nil && evalMatcherOnRaw(x.arrayRecord, v)
		}
		if _, ok := v.(missingKey); !ok && v != nil {
			rv := reflect.ValueOf(v)
			if unwrapped, ok := unwrapReflect(rv); ok && isReflectList(unwrapped) {
				x.ensureArrayRecord()
				return x.arrayRecord != nil && x.arrayRecord.matchReflect(rv)
			}
		}
		return evalMatcherOnRaw(x.dispatched, v)
	case customOpMatcher:
		return x.match(v)
	case *allOf:
		for _, c := range *x.children.Load() {
			if !evalMatcherOnRaw(c, v) {
				return false
			}
		}
		return true
	case *anyOf:
		for _, c := range *x.children.Load() {
			if evalMatcherOnRaw(c, v) {
				return true
			}
		}
		return false
	case *noneOf:
		for _, c := range *x.children.Load() {
			if evalMatcherOnRaw(c, v) {
				return false
			}
		}
		return true
	case *notMatcher:
		if x.documentOnly && !x.isDocument(v) {
			return false
		}
		return !evalMatcherOnRaw(x.inner, v)
	case *elemMatchMatcher:
		return evalListElementsRaw(v, x.inner, true)
	case *everyMatcher:
		return evalListElementsRaw(v, x.inner, false)
	default:
		return matchRaw(m, v)
	}
}

func evalListElementsRaw(v any, inner matcher, stopOn bool) bool {
	if arr, ok := v.([]any); ok {
		if len(arr) == 0 {
			return false
		}
		for _, e := range arr {
			if evalMatcherOnRaw(inner, e) == stopOn {
				return stopOn
			}
		}
		return !stopOn
	}
	if v == nil {
		return false
	}
	if _, isMissing := v.(missingKey); isMissing {
		return false
	}
	return matchListElementsReflect(reflect.ValueOf(v), inner, true, stopOn)
}

func (m *literalMatcher) match(record any) bool {
	if _, ok := record.([]any); ok {
		// Built lazily: building it eagerly at every level doubles the tree
		// per nesting depth.
		m.ensureArrayRecord()
		return m.arrayRecord != nil && m.arrayRecord.match(record)
	}
	return m.dispatched.match(record)
}

func (m *literalMatcher) matchReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		return m.dispatched.match(nil)
	}
	switch rv.Kind() {
	case reflect.String:
		if rv.Type() == jsonNumberType {
			return m.match(parseJSONNumberString(rv.String()))
		}
	case reflect.Slice:
		if !isKeyValueStruct(rv.Type().Elem()) {
			m.ensureArrayRecord()
			return m.arrayRecord != nil && m.arrayRecord.matchReflect(rv)
		}
	case reflect.Array:
		if rv.Type().Elem().Kind() != reflect.Uint8 {
			m.ensureArrayRecord()
			return m.arrayRecord != nil && m.arrayRecord.matchReflect(rv)
		}
	}
	return m.dispatched.matchReflect(rv)
}

func (m *literalMatcher) priority() int  { return m.activeMatcher().priority() }
func (m *literalMatcher) meta() nodeMeta { return m.activeMatcher().meta() }
func (m *literalMatcher) explainChildren() []matcher {
	return explainChildrenOf(m.activeMatcher())
}
func isArrayRecordValue(v any) bool {
	if _, ok := v.([]any); ok {
		return true
	}
	if v == nil {
		return false
	}
	if _, ok := v.(missingKey); ok {
		return false
	}
	rv, ok := unwrapReflect(reflect.ValueOf(v))
	return ok && isReflectList(rv)
}

func (m *literalMatcher) traceNode(record any) (bool, TraceNode) {
	if isArrayRecordValue(record) {
		m.ensureArrayRecord()
		if m.arrayRecord == nil {
			return false, newTraceNode(arrayRecordFailMeta(m.priority()), false, record)
		}
		return m.arrayRecord.traceNode(record)
	}
	return m.dispatched.traceNode(record)
}

// buildNull compiles a null condition, converting record values first when
// converters are registered (e.g. a sql.NullString-like type mapping to nil).
func buildNull(ctx *compileCtx) (matcher, error) {
	return addNodeMatcher(ctx, nullMatcher{conv: ctx.convOrNil()})
}

// nullMatcher implements a null condition (literal null, $eq: null): missing,
// explicit nil, or an array containing a nil element.
type nullMatcher struct {
	conv *converterRegistry
}

func (m nullMatcher) match(record any) bool {
	if record == nil || record == missing {
		return true
	}
	if m.conv != nil {
		if converted, ok := m.conv.applyNormalized(record); ok {
			return (nullMatcher{}).match(converted)
		}
	}
	if arr, ok := record.([]any); ok {
		for _, e := range arr {
			if e == nil {
				return true
			}
			if m.conv != nil {
				if ce, ok := m.conv.applyNormalized(e); ok {
					if ce == nil {
						return true
					}
					continue
				}
			}
			if nv, ok := normalizeFast(e); ok {
				if nv == nil {
					return true
				}
				continue
			}
			if _, ok := unwrapReflect(reflect.ValueOf(e)); !ok {
				return true
			}
		}
	}
	return false
}

func (m nullMatcher) matchReflect(rv reflect.Value) bool {
	u, ok := unwrapReflect(rv)
	if !ok {
		return true
	}
	if m.conv != nil {
		if converted, ok := m.conv.applyReflectNormalized(rv); ok {
			return (nullMatcher{}).match(converted)
		}
	}
	if isReflectList(u) {
		for i := range u.Len() {
			elem := u.Index(i)
			if _, eok := unwrapReflect(elem); !eok {
				return true
			}
			if m.conv != nil {
				if ce, ok := m.conv.applyReflectNormalized(elem); ok && ce == nil {
					return true
				}
			}
		}
	}
	return false
}
func (nullMatcher) priority() int { return 2 }
func (m nullMatcher) meta() nodeMeta {
	return nodeMeta{kind: "null", label: "Eq(nil) | NotExists", priority: m.priority()}
}
func (m nullMatcher) traceNode(record any) (bool, TraceNode) { return traceLeafNode(m, record) }

// fieldMatcher digs one key out of a map (or one index out of an array) and
// hands the value to its literal matcher.
type fieldMatcher struct {
	priorityNode
	field    string
	fieldVal reflect.Value
	index    int
	isIndex  bool
	isNested bool
	literal  matcher
	slot     atomic.Pointer[fieldSlot]
}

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
	extLit, _ := literal.(*extLiteralMatcher)
	raw := extLit != nil && extLit.hasCustomOp
	if getters != nil || raw {
		return &extFieldMatcher{
			fieldMatcher: fm,
			getters:      getters,
			raw:          raw,
		}, nil
	}
	return fm, nil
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

func (m *fieldMatcher) resolveStructSlot(t reflect.Type) (*fieldSlot, *structInfo) {
	if slot := m.slot.Load(); slot != nil && slot.typ == t {
		return slot, nil
	}
	slot, info := m.buildSlot(t, nil)
	if m.slot.Load() == nil {
		m.slot.CompareAndSwap(nil, slot)
	}
	return slot, info
}

// isFieldContainer reports whether a field lookup on record yields a value or
// missing, rather than failing because record cannot hold fields.
func isFieldContainer(record any) bool {
	switch record.(type) {
	case map[string]any, []any:
		return true
	case nil, missingKey, bool, string, int, int64, float64, time.Time, *regexp.Regexp:
		return false
	}
	return isFieldContainerReflect(reflect.ValueOf(record))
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

func (m *fieldMatcher) extract(record any) (any, bool) {
	switch r := record.(type) {
	case map[string]any:
		v, ok := r[m.field]
		if !ok {
			v = missing
		}
		return v, true
	case []any:
		if m.isIndex {
			i := m.index
			if i < 0 {
				i += len(r)
			}
			if i >= 0 && i < len(r) {
				return r[i], true
			}
		}
		return missing, true
	default:
		return nil, false
	}
}

// shouldPropagateMissing reports whether a nested field whose parent is
// missing or not a container evaluates its condition against missing.
func (m *fieldMatcher) shouldPropagateMissing() bool {
	return m.isNested
}

func (m *fieldMatcher) match(record any) bool {
	value, ok := m.extract(record)
	if !ok {
		if m.shouldPropagateMissing() {
			return m.literal.match(missing)
		}
		return false
	}
	return matchRaw(m.literal, value)
}

func (m *fieldMatcher) matchReflect(rv reflect.Value) bool {
	rv, ok := unwrapReflect(rv)
	if !ok {
		if m.shouldPropagateMissing() {
			return m.literal.match(missing)
		}
		return false
	}
	switch rv.Kind() {
	case reflect.Struct:
		return m.matchStructField(rv)
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			if m.shouldPropagateMissing() {
				return m.literal.match(missing)
			}
			return false
		}
		elem := rv.MapIndex(m.fieldVal)
		if !elem.IsValid() {
			return m.literal.match(missing)
		}
		return matchReflectValue(m.literal, elem)
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			if m.shouldPropagateMissing() {
				return m.literal.match(missing)
			}
			return false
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
	if m.shouldPropagateMissing() {
		return m.literal.match(missing)
	}
	return false
}

func elemInterface(v reflect.Value) (any, bool) {
	if !v.IsValid() || !v.CanInterface() {
		return nil, false
	}
	return v.Interface(), true
}

func (m *fieldMatcher) matchStructField(rv reflect.Value) bool {
	slot, info := m.resolveStructSlot(rv.Type())
	if slot.isScalar {
		if m.shouldPropagateMissing() {
			return m.literal.match(missing)
		}
		return false
	}
	if slot.isRegex {
		return m.match(normalizeReflect(rv))
	}
	if slot.found {
		if slot.field.singleIndex >= 0 {
			return matchReflectValue(m.literal, rv.Field(slot.field.singleIndex))
		}
		if fv, exists := fieldValue(rv, slot.field); exists {
			return matchReflectValue(m.literal, fv)
		}
	}
	if slot.hasInlineMaps {
		if info == nil {
			info = getStructInfo(rv.Type())
		}
		for _, im := range info.inlineMaps {
			if mv, exists := fieldValue(rv, im); exists && !mv.IsNil() {
				if elem := mv.MapIndex(m.fieldVal); elem.IsValid() {
					return matchReflectValue(m.literal, elem)
				}
			}
		}
	}
	return m.literal.match(missing)
}

func (m *fieldMatcher) matchSliceIndex(rv reflect.Value) bool {
	if m.isIndex {
		i := m.index
		if i < 0 {
			i += rv.Len()
		}
		if i >= 0 && i < rv.Len() {
			return matchReflectValue(m.literal, rv.Index(i))
		}
	}
	return m.literal.match(missing)
}

func (m *fieldMatcher) priority() int { return 1 + m.literal.priority() }
func (m *fieldMatcher) meta() nodeMeta {
	return nodeMeta{kind: "field", label: fmt.Sprintf("Field(%q)", m.field), field: m.field, priority: m.priority()}
}
func (m *fieldMatcher) explainChildren() []matcher { return []matcher{m.literal} }

func (m *fieldMatcher) extractTraceValueWithGetters(record any, getters *getterRegistry) (any, bool) {
	if v, ok := m.extract(record); ok {
		return v, true
	}
	if record == nil {
		return nil, false
	}
	if _, isMissing := record.(missingKey); isMissing {
		return nil, false
	}
	rv, unwrapped := unwrapReflect(reflect.ValueOf(record))
	if !unwrapped {
		return nil, false
	}
	var cachedSlot *fieldSlot
	var cachedInfo *structInfo
	if getters != nil {
		slot, info := m.buildSlot(rv.Type(), getters)
		cachedSlot = slot
		cachedInfo = info
		if slot.getter != nil {
			return slot.getter.invoke(rv, slot.getter.needPtr), true
		}
		for _, r := range slot.resolvers {
			if val, handled := r.invoke(rv, r.needPtr, m.field); handled {
				return val, true
			}
		}
	}
	switch rv.Kind() {
	case reflect.Struct:
		slot, info := cachedSlot, cachedInfo
		if slot == nil {
			slot, info = m.resolveStructSlot(rv.Type())
		}
		if slot.isScalar {
			return nil, false
		}
		if slot.isRegex {
			return m.extract(normalizeReflect(rv))
		}
		if slot.found {
			if slot.field.singleIndex >= 0 {
				v, ok := elemInterface(rv.Field(slot.field.singleIndex))
				return v, ok
			}
			if fv, exists := fieldValue(rv, slot.field); exists {
				v, ok := elemInterface(fv)
				return v, ok
			}
		}
		if slot.hasInlineMaps {
			if info == nil {
				info = getStructInfo(rv.Type())
			}
			for _, im := range info.inlineMaps {
				if mv, exists := fieldValue(rv, im); exists && !mv.IsNil() {
					if elem := mv.MapIndex(m.fieldVal); elem.IsValid() {
						v, ok := elemInterface(elem)
						return v, ok
					}
				}
			}
		}
		return missing, true
	case reflect.Map:
		if rv.Type().Key().Kind() != reflect.String {
			return nil, false
		}
		elem := rv.MapIndex(m.fieldVal)
		if !elem.IsValid() {
			return missing, true
		}
		v, ok := elemInterface(elem)
		return v, ok
	case reflect.Array:
		if rv.Type().Elem().Kind() == reflect.Uint8 {
			return nil, false
		}
		return m.extractTraceSliceIndex(rv), true
	case reflect.Slice:
		if isKeyValueStruct(rv.Type().Elem()) {
			for i := range rv.Len() {
				entry := rv.Index(i)
				if entry.Field(0).String() == m.field {
					v, ok := elemInterface(entry.Field(1))
					return v, ok
				}
			}
			return missing, true
		}
		return m.extractTraceSliceIndex(rv), true
	}
	return nil, false
}

func (m *fieldMatcher) extractTraceSliceIndex(rv reflect.Value) any {
	if m.isIndex {
		i := m.index
		if i < 0 {
			i += rv.Len()
		}
		if i >= 0 && i < rv.Len() {
			if v, ok := elemInterface(rv.Index(i)); ok {
				return v
			}
		}
	}
	return missing
}

func (m *fieldMatcher) traceNode(record any) (bool, TraceNode) {
	return m.traceField(record, nil)
}

// traceField traces the literal against the extracted field value; when the
// value cannot be extracted and missing does not propagate, the field fails.
func (m *fieldMatcher) traceField(record any, getters *getterRegistry) (bool, TraceNode) {
	value, ok := m.extractTraceValueWithGetters(record, getters)
	if !ok {
		if !m.shouldPropagateMissing() {
			return false, newTraceNode(m.meta(), false, record)
		}
		value = missing
	}
	return traceWrappedNode(value, m.meta(), m.literal, false)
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
