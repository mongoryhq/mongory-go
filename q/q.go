// Package q provides compact, typo-proof query constructors that return plain
// [mongory.M] documents without adding builder clutter to the root mongory
// package.
//
// Because every helper returns a standard [mongory.M], constructors compose
// freely with [And], [Or], [Nor], [Not], and raw map literals:
//
//	cond := q.And(
//		q.Eq("active", true),
//		q.Gte("age", 18),
//		q.Lt("age", 65),
//		q.Or(q.In("tags", "go", "rust"), q.Regex("name", "^A", "i")),
//	)
//	m := mongory.MustCompile(cond)
package q

import (
	"strings"

	"github.com/mongoryhq/mongory-go"
)

// And combines multiple query maps into a normalized conjunction.
func And(conds ...mongory.M) mongory.M { return mongory.And(conds...) }

// Or combines multiple query maps into a normalized disjunction.
func Or(conds ...mongory.M) mongory.M { return mongory.Or(conds...) }

// Nor combines multiple query maps into a normalized $nor (none-of) document.
func Nor(conds ...mongory.M) mongory.M { return mongory.Nor(conds...) }

// Not negates cond with $not without mutating the caller's map.
func Not(cond mongory.M) mongory.M { return mongory.Not(cond) }

// Eq matches field == val (or array containing val).
func Eq(field string, val any) mongory.M { return mongory.M{field: mongory.M{"$eq": val}} }

// Ne matches field != val.
func Ne(field string, val any) mongory.M { return mongory.M{field: mongory.M{"$ne": val}} }

// Gt matches field > val.
func Gt(field string, val any) mongory.M { return mongory.M{field: mongory.M{"$gt": val}} }

// Gte matches field >= val.
func Gte(field string, val any) mongory.M { return mongory.M{field: mongory.M{"$gte": val}} }

// Lt matches field < val.
func Lt(field string, val any) mongory.M { return mongory.M{field: mongory.M{"$lt": val}} }

// Lte matches field <= val.
func Lte(field string, val any) mongory.M { return mongory.M{field: mongory.M{"$lte": val}} }

// In matches when field equals (or intersects) any element of vals.
func In(field string, vals ...any) mongory.M {
	items := make(mongory.A, len(vals))
	copy(items, vals)
	return mongory.M{field: mongory.M{"$in": items}}
}

// Nin matches when field is not in (and does not intersect) vals.
func Nin(field string, vals ...any) mongory.M {
	items := make(mongory.A, len(vals))
	copy(items, vals)
	return mongory.M{field: mongory.M{"$nin": items}}
}

// Exists matches based on key presence ($exists).
func Exists(field string, exists bool) mongory.M {
	return mongory.M{field: mongory.M{"$exists": exists}}
}

// Present matches based on Mongory's $present (non-nil, non-false, non-empty).
func Present(field string, present bool) mongory.M {
	return mongory.M{field: mongory.M{"$present": present}}
}

// ElemMatch matches an array field where at least one element satisfies cond.
func ElemMatch(field string, cond mongory.M) mongory.M {
	return mongory.M{field: mongory.M{"$elemMatch": cond}}
}

// Every matches a non-empty array field where every element satisfies cond.
func Every(field string, cond mongory.M) mongory.M {
	return mongory.M{field: mongory.M{"$every": cond}}
}

// Size matches an array field whose length satisfies cond (an int or operator map).
func Size(field string, cond any) mongory.M {
	return mongory.M{field: mongory.M{"$size": cond}}
}

// Regex matches a string field (or array element) against pattern, with optional
// $options flags (e.g. "i", "m", "s").
func Regex(field, pattern string, options ...string) mongory.M {
	opMap := mongory.M{"$regex": pattern}
	if opts := strings.Join(options, ""); opts != "" {
		opMap["$options"] = opts
	}
	return mongory.M{field: opMap}
}

// Op builds a single operator clause {field: {operator: val}} (useful for custom
// "$" operators registered with [mongory.WithOperator]).
func Op(field, operator string, val any) mongory.M {
	return mongory.M{field: mongory.M{operator: val}}
}
