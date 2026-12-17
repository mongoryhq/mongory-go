package mongory

import (
	"iter"
	"reflect"

	"github.com/mongoryhq/mongory-go/internal/engine"
)

// Matcher is a compiled query condition. It is safe for concurrent use by
// multiple goroutines, including concurrent Match, Explain, and Trace calls.
type Matcher struct {
	tree    *engine.Tree
	rawJSON []byte
	source  any
}

// Match reports whether record satisfies the compiled condition. record may be
// a map, bson.M, bson.D, slice, struct (or pointer to one), or scalar. Struct
// fields resolve via mongory, bson, or json tag, falling back to the exact Go
// field name (including when tagged "-"); only ",inline" fields are flattened.
func (m *Matcher) Match(record any) bool {
	if m == nil || m.tree == nil {
		return false
	}
	return m.tree.Match(record)
}

// ExplainTree returns a structured AST representation of the compiled matcher.
// Returns nil when m is nil.
func (m *Matcher) ExplainTree() *ExplainNode {
	if m == nil || m.tree == nil {
		return nil
	}
	return m.tree.ExplainTree()
}

// Explain returns a human-readable tree diagram of the compiled matcher.
func (m *Matcher) Explain() string {
	if m == nil || m.tree == nil {
		return ""
	}
	return m.tree.Explain()
}

// String implements fmt.Stringer using Explain.
func (m *Matcher) String() string {
	return m.Explain()
}

// TraceTree evaluates record against the compiled condition and returns both
// the match outcome and a JSON-serializable per-node evaluation tree.
// TraceTree is safe to call concurrently with Match (first encounter with an
// array/slice field lazily specializes implicit array matching in a race-free way).
func (m *Matcher) TraceTree(record any) (bool, *TraceNode) {
	if m == nil || m.tree == nil {
		return false, nil
	}
	return m.tree.TraceTree(record)
}

// Trace evaluates record against the compiled condition and returns both the
// match outcome and a human-readable per-node evaluation trace.
// Trace is safe to call concurrently with Match.
func (m *Matcher) Trace(record any) (bool, string) {
	if m == nil || m.tree == nil {
		return false, ""
	}
	return m.tree.Trace(record)
}

func isStructElem[E any]() bool {
	return reflect.TypeFor[E]().Kind() == reflect.Struct
}

// Filter returns a new slice containing every record in records that matches m,
// preserving order. The input slice is not modified. Returns nil when nothing
// matches.
func Filter[S ~[]E, E any](records S, m *Matcher) S {
	return FilterLimit(records, m, -1)
}

// FilterLimit returns up to limit records in records that match m, preserving
// order and stopping early once limit matches are found. A negative limit does
// not bound results (identical to [Filter]); limit == 0 returns nil. Returns
// nil when nothing matches.
func FilterLimit[S ~[]E, E any](records S, m *Matcher, limit int) S {
	if limit == 0 || m == nil || m.tree == nil {
		return nil
	}
	var out S
	if isStructElem[E]() {
		for i := range records {
			if m.Match(&records[i]) {
				out = append(out, records[i])
				if len(out) == limit {
					return out
				}
			}
		}
		return out
	}
	for _, r := range records {
		if m.Match(r) {
			out = append(out, r)
			if len(out) == limit {
				return out
			}
		}
	}
	return out
}

// FilterInto appends every record in records that matches m onto dst, preserving
// order, and returns the extended slice. Pass dst[:0] to reuse a caller-owned
// backing array with zero heap allocations. The input slice is not modified.
func FilterInto[S ~[]E, E any](dst S, records S, m *Matcher) S {
	if m == nil || m.tree == nil {
		return dst
	}
	if isStructElem[E]() {
		for i := range records {
			if m.Match(&records[i]) {
				dst = append(dst, records[i])
			}
		}
		return dst
	}
	for _, r := range records {
		if m.Match(r) {
			dst = append(dst, r)
		}
	}
	return dst
}

// FilterSeq returns a lazy Go 1.23+ iterator yielding every record in records
// that matches m in order. Iteration stops immediately when the caller breaks
// out of the range loop, avoiding intermediate slice allocations.
func FilterSeq[S ~[]E, E any](records S, m *Matcher) iter.Seq[E] {
	return func(yield func(E) bool) {
		if m == nil || m.tree == nil {
			return
		}
		if isStructElem[E]() {
			for i := range records {
				if m.Match(&records[i]) && !yield(records[i]) {
					return
				}
			}
			return
		}
		for _, r := range records {
			if m.Match(r) && !yield(r) {
				return
			}
		}
	}
}

// FilterIter wraps any Go 1.23+ [iter.Seq] stream (such as a DB cursor, JSONL
// scanner, or slices.Values) and lazily yields only items that match m.
// Iteration stops immediately when the caller breaks out of the range loop.
func FilterIter[E any](seq iter.Seq[E], m *Matcher) iter.Seq[E] {
	return func(yield func(E) bool) {
		if seq == nil || m == nil || m.tree == nil {
			return
		}
		if isStructElem[E]() {
			for r := range seq {
				if m.Match(&r) && !yield(r) {
					return
				}
			}
			return
		}
		for r := range seq {
			if m.Match(r) && !yield(r) {
				return
			}
		}
	}
}

// PredicateFor adapts m into a typed func(E) bool compatible with Go standard
// library helpers such as [slices.ContainsFunc], [slices.IndexFunc], and
// [slices.DeleteFunc]. When E is a struct type, Match receives &r to avoid
// extra value copies.
func PredicateFor[E any](m *Matcher) func(E) bool {
	if m == nil || m.tree == nil {
		return func(E) bool { return false }
	}
	if isStructElem[E]() {
		return func(r E) bool {
			return m.Match(&r)
		}
	}
	return func(r E) bool {
		return m.Match(r)
	}
}

// Find returns the first record in records that matches m and reports whether
// one was found.
func Find[S ~[]E, E any](records S, m *Matcher) (E, bool) {
	if m == nil || m.tree == nil {
		var zero E
		return zero, false
	}
	if isStructElem[E]() {
		for i := range records {
			if m.Match(&records[i]) {
				return records[i], true
			}
		}
		var zero E
		return zero, false
	}
	for _, r := range records {
		if m.Match(r) {
			return r, true
		}
	}
	var zero E
	return zero, false
}

// Any reports whether at least one record in records matches m.
func Any[S ~[]E, E any](records S, m *Matcher) bool {
	_, ok := Find(records, m)
	return ok
}

// Count returns the number of records in records that match m.
func Count[S ~[]E, E any](records S, m *Matcher) int {
	if m == nil || m.tree == nil {
		return 0
	}
	n := 0
	if isStructElem[E]() {
		for i := range records {
			if m.Match(&records[i]) {
				n++
			}
		}
		return n
	}
	for _, r := range records {
		if m.Match(r) {
			n++
		}
	}
	return n
}
