# mongory-go API Guide

This guide covers the full public API of `mongory-go`: compiling conditions from Go values or raw JSON, struct tags and zero-allocation matching, slice helpers, compile-scoped options, structured `ExplainNode` / `TraceNode` trees, combinators, and sentinel errors.

## Compiling & Matching

| Function | Purpose |
|---|---|
| `Compile(cond any, opts ...Option) (*Matcher, error)` | Compiles a Go map, `bson.M`/`bson.D`, struct, or `nil` (match-all) into a concurrency-safe `*Matcher` |
| `MustCompile(cond any, opts ...Option) *Matcher` | Same as `Compile`, panicking on `ErrInvalidCondition` or `ErrInvalidOption` (use for static rules only) |
| `CompileJSON(raw []byte, opts ...Option) (*Matcher, error)` | Decodes a UTF-8 JSON object with `json.Decoder.UseNumber()` (preserving exact `int64` precision and rejecting trailing tokens) and compiles it |
| `MustCompileJSON(raw []byte, opts ...Option) *Matcher` | Panicking variant of `CompileJSON` for static JSON fixtures/rules |
| `Match(cond any, record any, opts ...Option) (bool, error)` | One-shot compile and evaluate for a single record |

```go
raw := []byte(`{"id": 9007199254740993, "status": {"$in": ["active", "trial"]}}`)
m, err := mongory.CompileJSON(raw)
if err != nil {
	return err
}

ok := m.Match(&record) // pass *Struct to avoid interface boxing allocations
```

### Direct JSON, Text & SQL Integration (`json.Unmarshaler`, `sql.Scanner`)

`*mongory.Matcher` implements `json.Unmarshaler`, `json.Marshaler`, `encoding.TextUnmarshaler`, `sql.Scanner`, and `driver.Valuer`, so rules embedded in JSON configs, HTTP payloads, or SQL `JSONB` columns compile automatically at decode time:

```go
type RoutingRule struct {
	ID     string           `json:"id"`
	Filter *mongory.Matcher `json:"filter"`
}

var rule RoutingRule
if err := json.Unmarshal(body, &rule); err != nil {
	return err // invalid filter fails with ErrInvalidCondition at decode time
}
if rule.Filter.Match(&event) {
	// ...
}
```

### Slice Helpers

All slice helpers are generic over `S ~[]T` and avoid boxing allocations when `T` is a struct type:

```go
matched := mongory.Filter(users, m)                        // []User
top10 := mongory.FilterLimit(users, m, 10)                 // stops after 10 matches
buf = mongory.FilterInto(buf[:0], users, m)                // reuses dst buffer (0 allocs/op)
for u := range mongory.FilterIter(slices.Values(users), m) { ... } // lazy iter.Seq[User] from slice
for row := range mongory.FilterIter(stream, m) { ... }     // lazy iter.Seq[T] -> iter.Seq[T]
hasMatch := slices.ContainsFunc(users, mongory.PredicateFor[User](m))
first, found := mongory.Find(users, m)                     // (User, bool)
hasAny := mongory.Any(users, m)                            // bool
total := mongory.Count(users, m)                           // int (0 allocs/op)
```

## Struct Tags & Record Types

`Matcher.Match` accepts `mongory.M` (`map[string]any`), `bson.M` / `bson.D`, Go structs or struct pointers, slices, and scalars:

- **Tag precedence**: `mongory` > `bson` > `json` > bare tag name, falling back to the exact Go field name (case-sensitive).
- **Flattening**: `,inline` tags flatten embedded structs or maps into the parent document.
- **`"-"` tags**: Struct tags with `"-"` fall through to the next tag source or exact field name. Allowlisting queryable fields for untrusted queries is the caller's responsibility.
- **BSON-compatible types**: Fixed-size byte arrays (`[N]byte`, such as `primitive.ObjectID`) and values implementing `Time() time.Time` (such as `primitive.DateTime`) compare natively without importing a BSON driver.

## Compile-Scoped Options

Options are passed per `Compile` / `CompileJSON` / `Match` call — there is no global mutable state. Bundle shared presets with `WithOptions`:

```go
var DomainOptions = mongory.WithOptions(
	mongory.WithMaxDepth(32),   // default: mongory.DefaultMaxDepth (64); <= 0 disables
	mongory.WithMaxNodes(1024), // default: mongory.DefaultMaxNodes (4096); <= 0 disables
	mongory.WithConverter(func(id MyID) any { return id.String() }),
	mongory.WithField("minor_units", func(o *Order) any { return o.Price.Cents }),
	mongory.WithFieldResolver(func(r *DynamicRow, field string) (any, bool) {
		v, ok := r.Attrs[field]
		return v, ok
	}),
	mongory.WithOperator("$divisibleBy", mongory.Operator{
		MatchElements: true,
		Priority:      2,
		Compile: func(arg any) (mongory.Predicate, error) {
			d, ok := arg.(int)
			if !ok || d == 0 {
				return nil, errors.New("$divisibleBy requires a non-zero int")
			}
			return func(v any, exists bool) bool {
				n, ok := v.(int)
				return exists && ok && n%d == 0
			}, nil
		},
	}),
)
```

### Option Semantics

- **`WithConverter[T]`**: Symmetric across conditions and records for built-in operators. Nil pointers become `null` before `fn` runs. Custom operators still receive raw unconverted values.
- **`WithField[T]`**: Static getter bound to a single field segment on concrete `T`, `*T`, or interface `T`.
- **`WithFieldResolver[T]`**: Dynamic per-segment lookup returning `(val, ok)`. Returning `ok = false` falls back to earlier resolvers and then struct tag / map lookup.
- **`WithStructSchema[T]`**: Validates every field path at `Compile` time against the exported fields (including `mongory`/`bson`/`json` tags, `,inline` structs/maps, and registered `WithField`/`WithFieldResolver` hooks) of struct `T` (or `*T`). Catches typos and blocks unknown-field probing with `ErrInvalidCondition`.
- **`WithOperator(name, op)`**: Name must start with `$` and cannot override built-in operators or `$options`. Set `MatchElements: true` so implicit array matching tests each element individually.

## Combinators (`mongory-go/q`) & Operator Constants (`mongory-go/op`)

`q.And`, `q.Or`, `q.Nor`, and `q.Not` compose `mongory.M` documents without mutating inputs:

- `q.And` skips `nil` and empty `M{}` entries, flattens nested `$and`, merges non-conflicting operator maps, and preserves key conflicts inside `$and`.
- `q.Or` skips `nil` branches, absorbs explicit empty `M{}` to match-all `M{}`, and returns fail-closed `M{"$or": A{}}` when no non-nil branches remain.
- `q.Nor` skips `nil` branches, flattens nested `$or`, absorbs explicit empty `M{}` to `M{"$nor": A{M{}}}` (match-nothing), and returns `M{"$nor": A{}}` (match-all) when empty.
- `q.Not` clones and wraps a condition in `M{"$not": ...}` (`nil` / `M{}` → `M{"$not": M{}}`).

```go
import (
	"github.com/mongoryhq/mongory-go"
	"github.com/mongoryhq/mongory-go/op"
	"github.com/mongoryhq/mongory-go/q"
)

cond := q.And(
	mongory.M{"active": true},
	q.Or(
		mongory.M{"role": mongory.M{op.In: mongory.A{"admin", "editor"}}},
		mongory.M{"age": mongory.M{op.Gte: 21}},
	),
	q.Nor(mongory.M{"status": "banned"}, mongory.M{"status": "bot"}),
	q.Not(mongory.M{"archived": true}),
)
m := mongory.MustCompile(cond)
```

### Compact Query Builders (`mongory-go/q`)

For hand-written Go queries without nested `mongory.M{...}` literals, import the optional `github.com/mongoryhq/mongory-go/q` subpackage (every constructor returns a plain `mongory.M`):

```go
import (
	"github.com/mongoryhq/mongory-go"
	"github.com/mongoryhq/mongory-go/q"
)

cond := q.And(
	q.Eq("active", true),
	q.Gte("age", 18),
	q.Lt("age", 65),
	q.Or(q.In("tags", "go", "rust"), q.Regex("name", "^A", "i")),
	q.Not(q.Eq("archived", true)),
)
m := mongory.MustCompile(cond)
```

## Explain & Trace Trees

`ExplainNode`, `TraceNode`, and `TraceStatus` live in `github.com/mongoryhq/mongory-go/trace` and are type-aliased in the root `mongory` package (`mongory.ExplainNode`, `mongory.TraceNode`, `mongory.TracePass`, `mongory.TraceFail`, `mongory.TraceSkip`), so callers normally do not need to import `trace` directly.

```go
planText := m.Explain()
planNode := m.ExplainTree() // *mongory.ExplainNode

ok, traceText := m.Trace(&user)
ok, traceNode := m.TraceTree(&user) // *mongory.TraceNode

payload, _ := json.MarshalIndent(traceNode, "", "  ")
```

JSON serialization follows the cross-language [`mongory-spec` schema](https://github.com/mongoryhq/mongory-spec/blob/main/docs/explain-trace-schema.md) in `camelCase`:

- **`kind`**: `"and"`, `"or"`, `"nor"`, `"not"`, `"field"`, `"elemMatch"`, `"every"`, `"arrayRecord"`, `"operator"`, `"custom"`, `"literal"`
- **`status`** (`TraceNode` only): `"pass"`, `"fail"`, `"skip"`
- **Fields**: `kind`, `label`, `priority`, `order?`, `operator?`, `field?`, `detail?`, `children?`, plus trace-only `status`, `index?`, `skippedCount?`, `valueText?`, `value?`, `exists?`.

## Error Handling

Use `errors.Is` to separate caller-supplied query errors from developer setup bugs:

| Sentinel Error | Cause |
|---|---|
| `ErrInvalidCondition` | Invalid JSON, unknown `$` operator, bad argument type, invalid `$regex`/`$options`, cycle |
| `ErrLimitExceeded` | Wrapped alongside `ErrInvalidCondition` when `WithMaxDepth` or `WithMaxNodes` is exceeded |
| `ErrInvalidOption` | Invalid option configuration (nil callback, bad operator name, built-in override); does **not** wrap `ErrInvalidCondition` |
