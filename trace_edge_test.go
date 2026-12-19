package mongory_test

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mongoryhq/mongory-go"
	"github.com/mongoryhq/mongory-go/q"
)

func TestEdgeExplainTraceSnapshotsAndHelpers(t *testing.T) {
	now := time.Date(2026, 11, 29, 3, 0, 0, 0, time.UTC)

	type cyclicNode struct {
		Self *cyclicNode
	}
	cyc := &cyclicNode{}
	cyc.Self = cyc

	cycMap := map[string]any{}
	cycMap["self"] = cycMap

	longStr := strings.Repeat("a", 200)

	m, err := mongory.Compile(
		mongory.M{
			"f32":         float32(1.5),
			"f32nan":      mongory.M{"$exists": true},
			"f64inf":      mongory.M{"$exists": true},
			"arr":         mongory.M{"$exists": true},
			"bytes":       mongory.M{"$exists": true},
			"slice":       mongory.M{"$exists": true},
			"nilSlice":    mongory.M{"$exists": true},
			"tmap":        mongory.M{"$exists": true},
			"nilMap":      mongory.M{"$exists": true},
			"cyc":         mongory.M{"$exists": true},
			"cycMap":      mongory.M{"$exists": true},
			"long":        mongory.M{"$exists": true},
			"time":        now,
			"nilStringer": mongory.M{"$exists": true},
		},
	)
	if err != nil {
		t.Fatalf("compile trace matcher: %v", err)
	}

	rec := map[string]any{
		"f32":         float32(1.5),
		"f32nan":      float32(math.NaN()),
		"f64inf":      math.Inf(1),
		"arr":         [2]int{1, 2},
		"bytes":       [4]byte{1, 2, 3, 4},
		"slice":       []string{"x", "y"},
		"nilSlice":    ([]string)(nil),
		"tmap":        map[string]int{"a": 1},
		"nilMap":      (map[string]int)(nil),
		"cyc":         cyc,
		"cycMap":      cycMap,
		"long":        longStr,
		"time":        now,
		"nilStringer": (*nilSafeStringer)(nil),
	}

	matched, tree := m.TraceTree(rec)
	if !matched || tree.Status != mongory.TracePass {
		t.Fatalf("expected trace tree to pass")
	}
	if ok, out := m.Trace(rec); !ok || out == "" {
		t.Fatalf("expected passing non-empty trace output")
	}
	if exp := m.Explain(); exp == "" {
		t.Fatalf("expected non-empty explain output")
	}

	items := []map[string]any{{"a": 1}, {"a": 2}, {"a": 2}}
	mf, err := mongory.Compile(mongory.M{"a": 2})
	if err != nil {
		t.Fatalf("compile mf: %v", err)
	}
	if got := mongory.FilterLimit(items, mf, 0); len(got) != 0 {
		t.Fatalf("expected 0 items for limit 0, got %d", len(got))
	}
	if got := mongory.FilterLimit(items, mf, 1); len(got) != 1 {
		t.Fatalf("expected 1 item for limit 1, got %d", len(got))
	}
	if _, ok := mongory.Find([]map[string]any{{"a": 9}}, mf); ok {
		t.Fatalf("expected Find miss")
	}
}

func TestEdgeCombinatorsAndTypedTrace(t *testing.T) {
	// Combinators with typed map slice & conflicts — verified via Compile + Match
	type customDoc map[string]any
	combined := q.And(
		mongory.M{"$and": []customDoc{{"a": 1}, {"b": 2}}},
		mongory.M{"a": mongory.M{"$gt": 0}},
		nil,
		mongory.M{},
	)
	mAnd, err := mongory.Compile(combined)
	if err != nil {
		t.Fatalf("compile combined And: %v", err)
	}
	if !mAnd.Match(mongory.M{"a": 1, "b": 2}) {
		t.Fatalf("expected combined And to match {a:1, b:2}")
	}
	if mAnd.Match(mongory.M{"a": 1, "b": 9}) || mAnd.Match(mongory.M{"a": -1, "b": 2}) {
		t.Fatalf("expected combined And to reject non-matching docs")
	}

	orDoc := q.Or(
		mongory.M{"$or": []customDoc{{"a": 1}, {"a": 1}}},
		mongory.M{"b": 2},
		nil,
	)
	mOr, err := mongory.Compile(orDoc)
	if err != nil {
		t.Fatalf("compile Or: %v", err)
	}
	if !mOr.Match(mongory.M{"a": 1}) || !mOr.Match(mongory.M{"b": 2}) {
		t.Fatalf("expected Or to match either branch")
	}
	if mOr.Match(mongory.M{"a": 9, "b": 9}) {
		t.Fatalf("expected Or to reject when neither branch matches")
	}

	// Top-level TraceTree on typed map[string]int & []string
	mTopMap, err := mongory.Compile(mongory.M{"a": 1, "missing": mongory.M{"$exists": false}})
	if err != nil {
		t.Fatalf("compile mTopMap: %v", err)
	}
	if ok, tr := mTopMap.TraceTree(map[string]int{"a": 1, "b": 2}); !ok || tr.Status != mongory.TracePass {
		t.Fatalf("expected mTopMap TraceTree pass")
	}

	mTopSlice, err := mongory.Compile(mongory.M{"$size": 2})
	if err != nil {
		t.Fatalf("compile mTopSlice: %v", err)
	}
	if ok, tr := mTopSlice.TraceTree([]string{"x", "y"}); !ok || tr.Status != mongory.TracePass {
		t.Fatalf("expected mTopSlice TraceTree pass")
	}

	// Defined scalar types (bool/uint/float/string) in Trace
	type myBool bool
	type myUint uint
	type myFloat float64
	type myStr string

	mDef, err := mongory.Compile(mongory.M{
		"b":    true,
		"u":    5,
		"f":    1.5,
		"fnan": mongory.M{"$exists": true},
		"s":    "hi",
		"tmap": mongory.M{"$exists": true},
	})
	if err != nil {
		t.Fatalf("compile defined scalars: %v", err)
	}
	if ok, _ := mDef.Trace(map[string]any{
		"b":    myBool(true),
		"u":    myUint(5),
		"f":    myFloat(1.5),
		"fnan": myFloat(math.NaN()),
		"s":    myStr("hi"),
		"tmap": map[string]int{"k": 1},
	}); !ok {
		t.Fatalf("expected defined scalars trace match")
	}

	// Non-cyclic pointer, typed slice, and typed map must snapshot real values (not "[cyclic]"),
	// while truly cyclic containers must report "[cyclic]" and stay JSON-marshalable.
	n := 42
	if ok, tr := mongory.MustCompile(mongory.M{"p": 42, "s": mongory.M{"$size": 2}, "m": mongory.M{"$exists": true}}).TraceTree(
		mongory.M{"p": &n, "s": []int{1, 2}, "m": map[string]int{"a": 1}},
	); !ok {
		t.Fatalf("expected non-cyclic snapshot match")
	} else {
		valMap, ok := tr.Value.(map[string]any)
		if !ok {
			t.Fatalf("expected snapshot map, got %T (%#v)", tr.Value, tr.Value)
		}
		if valMap["p"] != 42 {
			t.Fatalf("expected pointer snapshot 42, got %#v", valMap["p"])
		}
		if !reflect.DeepEqual(valMap["s"], []any{1, 2}) {
			t.Fatalf("expected slice snapshot [1 2], got %#v", valMap["s"])
		}
		if !reflect.DeepEqual(valMap["m"], map[string]any{"a": 1}) {
			t.Fatalf("expected map snapshot {a:1}, got %#v", valMap["m"])
		}
	}

	type cycPtr *cycPtr
	var cp cycPtr
	cp = &cp
	cycSlice := make([]any, 1)
	cycSlice[0] = cycSlice
	cycAnyMap := map[string]any{}
	cycAnyMap["self"] = cycAnyMap
	_, trCyc := mongory.MustCompile(mongory.M{"$exists": true}).TraceTree(
		mongory.M{"p": cp, "s": cycSlice, "m": cycAnyMap},
	)
	if data, err := json.Marshal(trCyc); err != nil {
		t.Fatalf("json.Marshal failed on cyclic TraceTree: %v", err)
	} else if !strings.Contains(string(data), "[cyclic]") {
		t.Fatalf("expected cyclic TraceTree snapshot to include [cyclic], got %s", data)
	}
}
