// Layer: public options — CompileConfig, limits, and custom operator registration
package engine

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// ErrInvalidOption is returned by Compile (and panicked on by MustCompile) when
// an Option has an invalid argument such as a nil callback, invalid operator
// name, built-in operator override, or unsupported type parameter. It does not
// wrap ErrInvalidCondition so callers can distinguish configuration mistakes from
// untrusted query input errors.
var ErrInvalidOption = errors.New("mongory: invalid option")

func invalidOption(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidOption}, args...)...)
}

// Option configures Compile behavior.
type Option interface {
	apply(*CompileConfig)
}

type optionFunc func(*CompileConfig)

func (f optionFunc) apply(c *CompileConfig) { f(c) }

// CompileConfig controls compile-time limits and per-Compile extensions.
type CompileConfig struct {
	MaxDepth int
	MaxNodes int

	optErrs    []error
	converters *converterRegistry
	getters    *getterRegistry
	operators  map[string]Operator
	schemaType reflect.Type
}

func (c *CompileConfig) addOptionError(err error) {
	c.optErrs = append(c.optErrs, err)
}

func (c *CompileConfig) validateError() error {
	if len(c.optErrs) == 0 {
		return nil
	}
	return errors.Join(c.optErrs...)
}

// WithOptions bundles multiple options into one reusable Option, applying them
// from left to right (later options override earlier duplicates). Nil entries
// are ignored.
func WithOptions(opts ...Option) Option {
	cloned := slices.Clone(opts)
	return optionFunc(func(c *CompileConfig) {
		for _, opt := range cloned {
			if opt != nil {
				opt.apply(c)
			}
		}
	})
}

// WithMaxDepth overrides DefaultMaxDepth (64). A non-positive value disables
// the depth limit.
func WithMaxDepth(depth int) Option {
	return optionFunc(func(c *CompileConfig) { c.MaxDepth = depth })
}

// WithMaxNodes overrides DefaultMaxNodes (4096). A non-positive value disables
// the node limit.
func WithMaxNodes(nodes int) Option {
	return optionFunc(func(c *CompileConfig) { c.MaxNodes = nodes })
}

// Predicate evaluates a single custom operator against raw record data.
// When exists is false, the field is missing from its parent container and
// value is nil. When the field is present with a nil or typed-nil value,
// exists is true and value preserves the original typed value.
type Predicate func(value any, exists bool) bool

// Operator defines a compile-scoped custom query operator (name starting with "$").
type Operator struct {
	// Compile validates and optionally pre-processes the raw condition argument
	// once at Compile time, returning a concurrency-safe match Predicate.
	Compile func(arg any) (Predicate, error)
	// MatchElements instructs implicit array matching to apply this operator
	// element-by-element (like $gt) rather than passing the whole slice (like $size).
	MatchElements bool
	// Priority hints sibling evaluation ordering inside allOf (0 defaults to 3).
	Priority int
}

// WithOperator registers a custom operator scoped strictly to this Compile call.
// Overriding built-in operators (or "$regex" / "$options") or passing a nil
// Compile function fails Compile with ErrInvalidOption.
func WithOperator(name string, op Operator) Option {
	return optionFunc(func(c *CompileConfig) {
		if !strings.HasPrefix(name, "$") || len(name) <= 1 {
			c.addOptionError(invalidOption("operator name %q must start with \"$\"", name))
			return
		}
		if isBuiltinOperator(name) {
			c.addOptionError(invalidOption("cannot override built-in operator %q", name))
			return
		}
		if op.Compile == nil {
			c.addOptionError(invalidOption("operator %q has nil Compile function", name))
			return
		}
		if c.operators == nil {
			c.operators = make(map[string]Operator)
		}
		c.operators[name] = op
	})
}

func isBuiltinOperator(name string) bool {
	if _, ok := operators[name]; ok {
		return true
	}
	return name == "$regex" || name == "$options"
}
