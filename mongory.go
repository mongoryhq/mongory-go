// Package mongory compiles MongoDB-style query filters and evaluates them
// against in-memory Go maps, BSON documents, slices, and structs.
//
// Compile a filter once with [Compile] (or [MustCompile]) and reuse the
// resulting [Matcher] safely across goroutines:
//
//	m := mongory.MustCompile(mongory.M{"age": mongory.M{"$gte": 18}})
//	matched := mongory.Filter(users, m)
//
// For one-off checks, use [Match]. For debugging why a record matched or
// failed, inspect the compiled tree with [Matcher.Explain] or trace an
// evaluation step by step with [Matcher.Trace].
package mongory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"

	"github.com/mongoryhq/mongory-go/internal/engine"
	"github.com/mongoryhq/mongory-go/trace"
)

// M and A are type aliases (not defined types), so they interoperate with
// map[string]any, []any, bson.M, and bson.A at zero cost.
type (
	M = map[string]any
	A = []any
)

const (
	// DefaultMaxDepth caps condition nesting depth during compilation.
	DefaultMaxDepth = engine.DefaultMaxDepth
	// DefaultMaxNodes caps the number of compiled matcher nodes.
	DefaultMaxNodes = engine.DefaultMaxNodes
)

// ErrInvalidCondition is wrapped by every error returned from Compile or Match
// for a malformed condition (unknown operator, invalid argument type, bad
// $regex / $options, or exceeded limits); check with errors.Is.
var ErrInvalidCondition = engine.ErrInvalidCondition

// ErrLimitExceeded is wrapped alongside ErrInvalidCondition when a condition
// exceeds the configured MaxDepth or MaxNodes limit.
var ErrLimitExceeded = engine.ErrLimitExceeded

// ErrInvalidOption is returned by Compile (and panicked on by MustCompile) when
// an Option has an invalid configuration such as a nil callback, malformed
// operator name, built-in operator override, or unsupported target type.
// It does not wrap ErrInvalidCondition.
var ErrInvalidOption = engine.ErrInvalidOption

// Option configures Compile, MustCompile, and Match behavior.
type Option = engine.Option

// Predicate evaluates a custom operator against raw record data.
// When exists is false, the field is missing from its parent container and
// value is nil; when exists is true, value retains its raw (including typed nil)
// representation.
type Predicate func(value any, exists bool) bool

// Operator defines a per-Compile custom query operator whose name starts with "$".
type Operator struct {
	// Compile validates and optionally pre-processes the raw condition argument
	// once at Compile time, returning a concurrency-safe match Predicate.
	Compile func(arg any) (Predicate, error)
	// MatchElements instructs implicit array matching to apply this operator
	// element-by-element (like $gt) rather than passing the whole slice (like $size).
	MatchElements bool
	// Priority hints sibling evaluation ordering inside $and/$or (<= 0 defaults to 3).
	Priority int
}

// TraceStatus is the evaluation outcome of one node in a [TraceNode] tree.
type TraceStatus = trace.Status

const (
	TracePass TraceStatus = trace.Pass
	TraceFail TraceStatus = trace.Fail
	TraceSkip TraceStatus = trace.Skip
)

// ExplainNode is one node in the structured tree returned by [Matcher.ExplainTree].
type ExplainNode = trace.ExplainNode

// TraceNode is one node in the structured evaluation trace returned by [Matcher.TraceTree].
type TraceNode = trace.TraceNode

// WithOptions bundles multiple options into one reusable preset Option applied
// left to right (later entries override earlier duplicates). Nil entries are
// ignored.
func WithOptions(opts ...Option) Option { return engine.WithOptions(opts...) }

// WithMaxDepth overrides DefaultMaxDepth (64) during compilation.
// A non-positive value disables the depth limit.
func WithMaxDepth(depth int) Option { return engine.WithMaxDepth(depth) }

// WithMaxNodes overrides DefaultMaxNodes (4096) during compilation.
// A non-positive value disables the node limit.
func WithMaxNodes(nodes int) Option { return engine.WithMaxNodes(nodes) }

// WithConverter registers a symmetric converter for values of type T across
// built-in operators and comparisons (on both conditions and records). Nil
// pointers become null before fn runs. Custom operators registered with
// [WithOperator] still receive raw unconverted values.
func WithConverter[T any](fn func(T) any) Option { return engine.WithTypeConverter[T](fn) }

// WithField binds a static getter function for a single field segment on values
// matching T (concrete type, pointer *T, or interface T).
func WithField[T any](name string, get func(T) any) Option { return engine.WithField[T](name, get) }

// WithFieldResolver registers a dynamic per-segment resolver for values matching
// T (concrete type, pointer *T, or interface T). Returning ok=false falls back
// to earlier resolvers and then struct tag / map lookup.
func WithFieldResolver[T any](fn func(rec T, field string) (val any, ok bool)) Option {
	return engine.WithFieldResolver[T](fn)
}

// WithStructSchema validates every field path referenced by a condition at
// Compile time against the exported fields (honoring mongory, bson, and json
// tags, ",inline" structs/maps, and registered WithField / WithFieldResolver
// hooks) of struct type T (or *T). Referencing an unknown or misspelled field
// fails Compile with [ErrInvalidCondition]; passing a non-struct T fails with
// [ErrInvalidOption].
func WithStructSchema[T any]() Option {
	return engine.WithStructSchema[T]()
}

// WithOperator registers a per-Compile custom operator (for example "$moneyGte").
// Built-in operators and "$regex"/"$options" cannot be overridden.
func WithOperator(name string, op Operator) Option {
	var engCompile func(any) (engine.Predicate, error)
	if op.Compile != nil {
		compileFn := op.Compile
		engCompile = func(arg any) (engine.Predicate, error) {
			pred, err := compileFn(arg)
			if err != nil {
				return nil, err
			}
			if pred == nil {
				return nil, nil
			}
			return engine.Predicate(pred), nil
		}
	}
	return engine.WithOperator(name, engine.Operator{
		Compile:       engCompile,
		MatchElements: op.MatchElements,
		Priority:      op.Priority,
	})
}

// And combines multiple query maps into a normalized conjunction without mutating
// callers' maps. Nil and empty M{} entries are omitted as identity elements;
// nested $and lists are flattened, compatible pure-$ operator subdocuments are
// merged safely, and key conflicts are preserved inside $and.
func And(conds ...M) M { return engine.And(conds...) }

// Or combines multiple query maps into a normalized disjunction without mutating
// callers' maps. Nil (including typed-nil M(nil)) entries are skipped as omitted
// optional branches, while explicit non-nil M{} absorbs the disjunction to M{}
// per MongoDB match-all semantics. If no non-nil clauses remain, Or returns
// M{"$or": A{}} (fail-closed).
func Or(conds ...M) M { return engine.Or(conds...) }

// Nor combines multiple query maps into a normalized $nor (none-of) document
// without mutating callers' maps. Nil entries are skipped as omitted branches,
// nested $or lists are flattened and deduplicated, and an explicit non-nil M{}
// absorbs the result to M{"$nor": A{M{}}} (matches nothing). When no non-nil
// branches remain, Nor returns M{"$nor": A{}} (matches everything).
func Nor(conds ...M) M { return engine.Nor(conds...) }

// Not negates cond with $not without mutating the caller's map. Passing nil or
// an empty M{} negates match-all to M{"$not": M{}} (matches nothing).
func Not(cond M) M { return engine.Not(cond) }

// Compile parses and validates condition once into an immutable, concurrent-safe
// *Matcher. Like the mongo-go-driver filter parameter, condition accepts any
// document shape: mongory.M, map[string]any, bson.M, bson.D, a struct, or nil
// (which matches everything).
func Compile(condition any, opts ...Option) (*Matcher, error) {
	tree, err := engine.Compile(condition, opts...)
	if err != nil {
		return nil, err
	}
	return &Matcher{tree: tree, source: condition}, nil
}

// MustCompile is like Compile but panics on an invalid condition or option
// (ErrInvalidCondition / ErrInvalidOption). It is meant for package-level or
// constant conditions fixed in source code, where a bad filter is a programmer
// bug that should fail at startup:
//
//	var activeUsers = mongory.MustCompile(mongory.M{"status": "active"})
//
// Never pass untrusted or runtime input to MustCompile; use Compile instead.
func MustCompile(condition any, opts ...Option) *Matcher {
	m, err := Compile(condition, opts...)
	if err != nil {
		panic(err)
	}
	return m
}

// CompileJSON decodes a single JSON condition document using [json.Decoder.UseNumber]
// (preserving exact 64-bit integer precision beyond 2^53) and compiles it into a
// reusable, concurrent-safe *Matcher. Malformed JSON or trailing tokens fail with
// an error wrapping [ErrInvalidCondition].
func CompileJSON(raw []byte, opts ...Option) (*Matcher, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var cond any
	if err := dec.Decode(&cond); err != nil {
		return nil, fmt.Errorf("%w: invalid JSON: %v", ErrInvalidCondition, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, fmt.Errorf("%w: invalid JSON: unexpected trailing data", ErrInvalidCondition)
	}
	m, err := Compile(cond, opts...)
	if err != nil {
		return nil, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, raw); err == nil {
		m.rawJSON = compact.Bytes()
	}
	return m, nil
}

// MustCompileJSON is like [CompileJSON] but panics on an invalid JSON condition
// or option. Never pass untrusted input to MustCompileJSON.
func MustCompileJSON(raw []byte, opts ...Option) *Matcher {
	m, err := CompileJSON(raw, opts...)
	if err != nil {
		panic(err)
	}
	return m
}

// Match compiles condition and reports whether record satisfies it.
// For repeated checks against many records, compile once with Compile and reuse
// (*Matcher).Match or Filter.
func Match(condition any, record any, opts ...Option) (bool, error) {
	m, err := Compile(condition, opts...)
	if err != nil {
		return false, err
	}
	return m.Match(record), nil
}
