package q_test

import (
	"testing"

	"github.com/mongoryhq/mongory-go"
	"github.com/mongoryhq/mongory-go/q"
)

func TestQConstructors(t *testing.T) {
	cond := q.And(
		q.Eq("active", true),
		q.Ne("status", "deleted"),
		q.Gt("score", 0),
		q.Gte("age", 18),
		q.Lt("age", 65),
		q.Lte("retries", 3),
		q.Exists("email", true),
		q.Present("name", true),
		q.In("tier", "pro", "vip"),
		q.Nin("region", "blocked"),
		q.Size("tags", mongory.M{"$gte": 1}),
		q.ElemMatch("items", q.Gte("qty", 2)),
		q.Every("ratings", mongory.M{"$gte": 4}),
		q.Or(
			q.Regex("name", "^ann", "i"),
			q.Regex("code", "^VIP"),
		),
		q.Nor(q.Eq("role", "bot")),
		q.Not(q.Eq("suspended", true)),
	)

	// Gte and Lt on "age" merge cleanly into a single operator map
	ageOps, ok := cond["age"].(mongory.M)
	if !ok || ageOps["$gte"] != 18 || ageOps["$lt"] != 65 {
		t.Fatalf("expected merged age range, got %#v", cond["age"])
	}

	m := mongory.MustCompile(cond)

	passRec := mongory.M{
		"active":    true,
		"status":    "ok",
		"score":     10,
		"age":       30,
		"retries":   2,
		"email":     "ann@example.com",
		"name":      "Ann",
		"tier":      "vip",
		"region":    "us",
		"tags":      mongory.A{"go"},
		"items":     mongory.A{mongory.M{"qty": 3}},
		"ratings":   mongory.A{4, 5},
		"role":      "member",
		"suspended": false,
	}
	if !m.Match(passRec) {
		_, tr := m.Trace(passRec)
		t.Fatalf("expected match, trace:\n%s", tr)
	}

	failRec := mongory.M{
		"active": true,
		"age":    15,
	}
	if m.Match(failRec) {
		t.Fatal("expected underage record to fail")
	}

	// Custom operator via q.Op
	customM := mongory.MustCompile(
		q.Op("n", "$even", true),
		mongory.WithOperator("$even", mongory.Operator{
			Compile: func(arg any) (mongory.Predicate, error) {
				want, _ := arg.(bool)
				return func(v any, exists bool) bool {
					n, ok := v.(int)
					return exists && ok && (n%2 == 0) == want
				}, nil
			},
		}),
	)
	if !customM.Match(mongory.M{"n": 4}) || customM.Match(mongory.M{"n": 3}) {
		t.Fatal("q.Op custom operator mismatch")
	}
}
