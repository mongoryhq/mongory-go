package mongory_test

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/mongoryhq/mongory-go"
)

func TestEdgeConvertersInSetAndReflect(t *testing.T) {
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)

	bigIn := make([]any, 0, 24)
	for i := range 16 {
		bigIn = append(bigIn, fmt.Sprintf("v_%d", i))
	}
	bigIn = append(bigIn, true, 42, 3.5, now, [4]byte{'a', 'b', 'c', 'd'}, nil, map[string]any{"x": 1, "y": 2})

	convOpt := mongory.WithConverter(func(c customTag) any { return "v_" + string(c) })
	ifaceOpt := mongory.WithConverter(func(s tagger) any { return s.TagText() })

	tagVal := customTag("3")
	strVal := stringerVal{text: "str-val"}

	m, err := mongory.Compile(mongory.M{
		"Tag":     mongory.M{"$in": bigIn},
		"Str":     &strVal,
		"Flag":    mongory.M{"$in": bigIn},
		"I64":     mongory.M{"$in": bigIn},
		"F64":     mongory.M{"$in": bigIn},
		"TimeVal": mongory.M{"$in": bigIn},
		"Bytes":   mongory.M{"$in": bigIn},
		"NilPtr":  mongory.M{"$in": bigIn},
		"IntMap":  mongory.M{"$in": bigIn},
		"Arr":     mongory.M{"$eq": []any{1, 2}},
		"Name":    mongory.M{"$nin": []any{"Bob", "Carol"}},
		"Other":   &tagVal,
	}, convOpt, ifaceOpt)
	if err != nil {
		t.Fatalf("compile converter matcher: %v", err)
	}

	rec := richStruct{
		Tag:     customTag("3"),
		Str:     stringerVal{text: "str-val"},
		Flag:    true,
		I64:     42,
		F64:     3.5,
		TimeVal: now,
		Bytes:   [4]byte{'a', 'b', 'c', 'd'},
		IntMap:  map[string]int{"x": 1, "y": 2},
		Arr:     [2]int{1, 2},
		Name:    "Alice",
		Slice:   []string{"go", "c"},
	}
	if m.Match(rec) {
		t.Fatalf("expected false when Other is missing")
	}

	m2, err := mongory.Compile(mongory.M{
		"Tag":     mongory.M{"$in": bigIn},
		"Str":     "str-val",
		"Flag":    mongory.M{"$in": bigIn},
		"I64":     mongory.M{"$in": bigIn},
		"F64":     mongory.M{"$in": bigIn},
		"TimeVal": mongory.M{"$in": bigIn},
		"Bytes":   mongory.M{"$in": bigIn},
		"NilPtr":  mongory.M{"$in": bigIn},
		"IntMap":  mongory.M{"$in": bigIn},
		"Arr":     mongory.M{"$eq": []any{1, 2}},
		"Slice":   mongory.M{"$eq": []any{"go", "c"}},
	}, convOpt, ifaceOpt)
	if err != nil {
		t.Fatalf("compile m2: %v", err)
	}
	if ok, tr := m2.Trace(rec); !ok {
		t.Fatalf("expected m2 to match richStruct:\n%s", tr)
	}

	recMiss := richStruct{
		Tag:    customTag("999"),
		I64:    999,
		F64:    99.5,
		IntMap: map[string]int{"x": 999},
	}
	if m2.Match(recMiss) {
		t.Fatalf("expected m2 mismatch on recMiss")
	}

	mNoConv, err := mongory.Compile(mongory.M{
		"Name":    mongory.M{"$in": bigIn},
		"I64":     mongory.M{"$in": bigIn},
		"F64":     mongory.M{"$in": bigIn},
		"Flag":    mongory.M{"$in": bigIn},
		"TimeVal": mongory.M{"$in": bigIn},
		"Bytes":   mongory.M{"$in": bigIn},
	})
	if err != nil {
		t.Fatalf("compile mNoConv: %v", err)
	}
	rec.Name = "v_5"
	if !mNoConv.Match(rec) {
		t.Fatalf("expected mNoConv to match")
	}

	mIfaceVal, err := mongory.Compile(mongory.M{"name": stringerVal{text: "ok"}}, ifaceOpt)
	if err != nil {
		t.Fatalf("compile mIfaceVal: %v", err)
	}
	if !mIfaceVal.Match(mongory.M{"name": "ok"}) {
		t.Fatalf("expected mIfaceVal match")
	}
}

func TestEdgeConverterMapStructAndExtHooks(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 0, 0, 0, time.UTC)

	convOpt := mongory.WithConverter(func(c customTag) any { return "v_" + string(c) })
	ptrConvOpt := mongory.WithConverter(func(c *customTag) any {
		if c == nil {
			return nil
		}
		return "p_" + string(*c)
	})
	bigIn := make([]any, 0, 22)
	for i := range 18 {
		bigIn = append(bigIn, fmt.Sprintf("v_%d", i))
	}
	bigIn = append(bigIn, 42, 3.5, true, now, map[string]any{"x": 1})

	tag3 := customTag("3")
	mConvMap, err := mongory.Compile(mongory.M{
		"small": mongory.M{"$in": mongory.A{"v_3", "v_4"}},
		"big":   mongory.M{"$in": bigIn},
		"eq":    mongory.M{"$eq": "v_3"},
		"ne":    mongory.M{"$ne": "v_9"},
		"ptr":   mongory.M{"$eq": "p_3"},
		"sub":   mongory.M{"$eq": map[string]any{"k": "v_3"}},
		"arr":   mongory.M{"$eq": mongory.A{"v_3"}},
	}, convOpt, ptrConvOpt)
	if err != nil {
		t.Fatalf("compile mConvMap: %v", err)
	}
	if !mConvMap.Match(map[string]any{
		"small": customTag("3"),
		"big":   customTag("3"),
		"eq":    customTag("3"),
		"ne":    customTag("3"),
		"ptr":   &tag3,
		"sub":   map[string]any{"k": customTag("3")},
		"arr":   []any{customTag("3")},
	}) {
		t.Fatalf("expected mConvMap match")
	}
	if mConvMap.Match(map[string]any{
		"small": customTag("99"),
		"big":   customTag("99"),
		"eq":    customTag("99"),
		"ne":    customTag("9"),
		"ptr":   (*customTag)(nil),
		"sub":   map[string]any{"k": customTag("99")},
		"arr":   []any{customTag("99")},
	}) {
		t.Fatalf("expected mConvMap miss")
	}

	rec := richStruct{
		I8:      8,
		I32:     6,
		I64:     42,
		U64:     64,
		U64Big:  uint64(math.MaxInt64) + 4096,
		F32:     1.5,
		F64:     3.5,
		Flag:    true,
		Name:    "Alice",
		Num:     json.Number("77"),
		TimeVal: now,
		Bytes:   [4]byte{'a', 'b', 'c', 'd'},
		Arr:     [2]int{1, 8},
		Slice:   []string{"go", "c"},
		IntMap:  map[string]int{"x": 1},
		KeyMap:  map[int]string{1: "a"},
		Tag:     customTag("3"),
	}

	mConvStruct, err := mongory.Compile(mongory.M{
		"TimeVal": mongory.M{"$eq": now},
		"Flag":    mongory.M{"$eq": true},
		"Name":    mongory.M{"$eq": "Alice"},
		"Num":     mongory.M{"$eq": 77},
		"I8":      mongory.M{"$eq": 8},
		"U64":     mongory.M{"$eq": 64},
		"U64Big":  mongory.M{"$eq": float64(uint64(math.MaxInt64) + 4096)},
		"F32":     mongory.M{"$eq": 1.5},
		"Bytes":   mongory.M{"$eq": [4]byte{'a', 'b', 'c', 'd'}},
		"IntMap":  mongory.M{"$eq": map[string]any{"x": 1}},
		"KeyMap":  mongory.M{"$eq": map[int]string{1: "a"}},
		"Tag":     mongory.M{"$in": mongory.A{"v_3", "v_4"}},
		"NilPtr":  mongory.M{"$eq": nil},
	}, convOpt)
	if err != nil {
		t.Fatalf("compile mConvStruct: %v", err)
	}
	if !mConvStruct.Match(rec) {
		t.Fatalf("expected mConvStruct match")
	}

	lenConv := mongory.WithConverter(func(c customTag) any { return len(c) })
	mConvCmp, err := mongory.Compile(mongory.M{"Tag": mongory.M{"$gt": 2}}, lenConv)
	if err != nil {
		t.Fatalf("compile mConvCmp: %v", err)
	}
	if !mConvCmp.Match(mongory.M{"Tag": customTag("abcd")}) {
		t.Fatalf("expected mConvCmp map match")
	}
	if mConvCmp.Match(mongory.M{"Tag": nil}) || mConvCmp.Match(richStruct{Tag: customTag("a")}) {
		t.Fatalf("expected mConvCmp miss")
	}

	// Custom operator + value-receiver WithField / WithFieldResolver
	evenOp := mongory.WithOperator("$even", mongory.Operator{
		MatchElements: true,
		Compile: func(arg any) (mongory.Predicate, error) {
			want, _ := arg.(bool)
			return func(val any, exists bool) bool {
				n, ok := val.(int)
				return exists && ok && (n%2 == 0) == want
			}, nil
		},
	})
	fieldOpt := mongory.WithField("vfield", func(r richStruct) any { return int(r.I64) })
	resolverOpt := mongory.WithFieldResolver(func(r richStruct, field string) (any, bool) {
		if field == "dyn" {
			return int(r.I32), true
		}
		return nil, false
	})

	mExt, err := mongory.Compile(mongory.M{
		"vfield": mongory.M{"$even": true},
		"dyn":    mongory.M{"$even": true},
		"Arr.-1": mongory.M{"$even": true},
		"Arr":    mongory.M{"$even": true},
	}, evenOp, fieldOpt, resolverOpt)
	if err != nil {
		t.Fatalf("compile ext matcher: %v", err)
	}
	if ok, _ := mExt.Trace(rec); !ok || !mExt.Match(rec) || !mExt.Match(&rec) {
		t.Fatalf("expected ext matcher to pass on value, ptr, and Trace")
	}

	mExtMiss, err := mongory.Compile(mongory.M{
		"Bytes.0": mongory.M{"$even": true},
		"Arr.99":  mongory.M{"$even": true},
	}, evenOp)
	if err != nil {
		t.Fatalf("compile ext miss: %v", err)
	}
	if mExtMiss.Match(rec) {
		t.Fatalf("expected ext miss")
	}

	mMapExt, err := mongory.Compile(mongory.M{"nums": mongory.M{"$even": true}}, evenOp)
	if err != nil {
		t.Fatalf("compile mMapExt: %v", err)
	}
	if !mMapExt.Match(mongory.M{"nums": []any{1, 4}}) {
		t.Fatalf("expected mMapExt match on []any")
	}
	if mMapExt.Match(mongory.M{"other": 1}) {
		t.Fatalf("expected mMapExt miss on missing key")
	}

	// Pointer-receiver WithField / WithFieldResolver (verified positively, separate from non-string regex)
	ptrField := mongory.WithField("pf", func(r *richStruct) any { return r.Name })
	ptrResolver := mongory.WithFieldResolver(func(r *richStruct, name string) (any, bool) {
		if name == "pr" {
			return r.I64, true
		}
		return nil, false
	})
	mPtrHooks, err := mongory.Compile(mongory.M{"pf": "Alice", "pr": 42}, ptrField, ptrResolver)
	if err != nil {
		t.Fatalf("compile mPtrHooks: %v", err)
	}
	if !mPtrHooks.Match(&rec) {
		t.Fatalf("expected pointer-receiver hooks to match &rec")
	}
	if mPtrHooks.Match(&richStruct{Name: "Bob", I64: 1}) {
		t.Fatalf("expected pointer-receiver hooks to reject non-matching struct")
	}

	mNonStrRx, err := mongory.Compile(mongory.M{"I64": mongory.M{"$regex": "^4"}})
	if err != nil {
		t.Fatalf("compile mNonStrRx: %v", err)
	}
	if mNonStrRx.Match(&rec) || mNonStrRx.Match(rec) {
		t.Fatalf("expected non-string I64 regex to fail")
	}

	// Regression: interface converter (e.g. fmt.Stringer) must apply symmetrically to
	// normalizeFast types like time.Time on both condition and record sides (including large $in).
	stringerConv := mongory.WithConverter(func(s fmt.Stringer) any { return s.String() })
	bigTimeIn := make([]any, 0, 20)
	for i := range 18 {
		bigTimeIn = append(bigTimeIn, fmt.Sprintf("other_%d", i))
	}
	bigTimeIn = append(bigTimeIn, now)

	mSym, err := mongory.Compile(mongory.M{
		"TimeVal": mongory.M{"$eq": now, "$in": bigTimeIn},
	}, stringerConv)
	if err != nil {
		t.Fatalf("compile symmetric interface converter matcher: %v", err)
	}
	if !mSym.Match(rec) || !mSym.Match(mongory.M{"TimeVal": now}) {
		t.Fatalf("expected symmetric fmt.Stringer converter to match time.Time on struct and map")
	}
	otherTime := now.Add(time.Hour)
	if mSym.Match(richStruct{TimeVal: otherTime}) || mSym.Match(mongory.M{"TimeVal": otherTime}) {
		t.Fatalf("expected symmetric fmt.Stringer converter to reject different time.Time")
	}
}
