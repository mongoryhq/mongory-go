package mongory_test

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/mongoryhq/mongory-go"
)

type customTag string

type tagger interface {
	TagText() string
}

type stringerVal struct {
	text string
}

func (s stringerVal) String() string  { return s.text }
func (s stringerVal) TagText() string { return s.text }

type nilSafeStringer struct {
	text string
}

func (s *nilSafeStringer) String() string { return s.text }

type emptySub struct{}

type inlineMapStruct struct {
	Extra map[string]any `mongory:",inline"`
}

type richStruct struct {
	I8       int8
	I16      int16
	I32      int32
	I64      int64
	U8       uint8
	U16      uint16
	U32      uint32
	U64      uint64
	U64Big   uint64
	F32      float32
	F64      float64
	FNaN     float64
	Flag     bool
	Name     string
	NamePtr  *string
	NilPtr   *int
	IntPtr   *int
	I64Ptr   *int64
	F64Ptr   *float64
	BoolPtr  *bool
	TimeVal  time.Time
	TimePtr  *time.Time
	Num      json.Number
	Arr      [2]int
	Bytes    [4]byte
	Slice    []string
	NilSlice []string
	IntMap   map[string]int
	NilMap   map[string]int
	KeyMap   map[int]string
	Empty    emptySub
	Inline   inlineMapStruct
	Tag      customTag
	Str      stringerVal
	NilStr   *nilSafeStringer
}

func TestEdgeNormalizeCompareAndReflectPaths(t *testing.T) {
	now := time.Date(2026, 11, 29, 1, 0, 0, 0, time.UTC)
	iVal := 42
	i64Val := int64(64)
	f64Val := 3.5
	sVal := "hello"
	bVal := true

	// Map path exercising normalizeFast / normalizeFastExtra with all scalar & pointer types
	mapRec := map[string]any{
		"i8":      int8(8),
		"i16":     int16(16),
		"i32":     int32(32),
		"u8":      uint8(8),
		"u16":     uint16(16),
		"u32":     uint32(32),
		"f32":     float32(1.5),
		"iptr":    &iVal,
		"nilI":    (*int)(nil),
		"i64ptr":  &i64Val,
		"nilI64":  (*int64)(nil),
		"f64ptr":  &f64Val,
		"nilF64":  (*float64)(nil),
		"sptr":    &sVal,
		"nilS":    (*string)(nil),
		"bptr":    &bVal,
		"nilB":    (*bool)(nil),
		"tptr":    &now,
		"nilT":    (*time.Time)(nil),
		"nilRe":   (*regexp.Regexp)(nil),
		"jnum":    json.Number("99"),
		"jfloat":  json.Number("2.25"),
		"bigUint": uint64(math.MaxInt64) + 4096,
	}

	mMap, err := mongory.Compile(mongory.M{
		"i8":      8,
		"i16":     16,
		"i32":     32,
		"u8":      8,
		"u16":     16,
		"u32":     32,
		"f32":     1.5,
		"iptr":    42,
		"nilI":    nil,
		"i64ptr":  64,
		"nilI64":  nil,
		"f64ptr":  3.5,
		"nilF64":  nil,
		"sptr":    "hello",
		"nilS":    nil,
		"bptr":    true,
		"nilB":    nil,
		"tptr":    now,
		"nilT":    nil,
		"nilRe":   nil,
		"jnum":    99,
		"jfloat":  2.25,
		"bigUint": mongory.M{"$gt": float64(math.MaxInt64)},
	})
	if err != nil {
		t.Fatalf("compile map matcher: %v", err)
	}
	if !mMap.Match(mapRec) {
		t.Fatalf("expected mapRec to match")
	}

	// Struct path exercising valuesEqualReflect, sliceEqualsReflect, compareReflect, structIsPresent
	rec := richStruct{
		I8:      8,
		I16:     16,
		I32:     32,
		I64:     64,
		U8:      8,
		U16:     16,
		U32:     32,
		U64:     64,
		U64Big:  uint64(math.MaxInt64) + 4096,
		F32:     1.5,
		F64:     2.5,
		FNaN:    math.NaN(),
		Flag:    true,
		Name:    "Alice",
		NamePtr: &sVal,
		IntPtr:  &iVal,
		I64Ptr:  &i64Val,
		F64Ptr:  &f64Val,
		BoolPtr: &bVal,
		TimeVal: now,
		TimePtr: &now,
		Num:     json.Number("77"),
		Arr:     [2]int{1, 2},
		Bytes:   [4]byte{'a', 'b', 'c', 'd'},
		Slice:   []string{"go", "c"},
		IntMap:  map[string]int{"x": 1, "y": 2},
		KeyMap:  map[int]string{1: "a"},
		Inline:  inlineMapStruct{Extra: map[string]any{"k": 1}},
		Tag:     customTag("vip"),
		Str:     stringerVal{text: "str-val"},
	}

	mStruct, err := mongory.Compile(mongory.M{
		"I8":       8,
		"U64":      64,
		"U64Big":   mongory.M{"$gt": float64(math.MaxInt64)},
		"F32":      1.5,
		"F64":      mongory.M{"$gte": 2.5},
		"Flag":     true,
		"Name":     mongory.M{"$regex": "^Ali"},
		"NamePtr":  mongory.M{"$regex": "^hel"},
		"NilPtr":   mongory.M{"$present": false},
		"TimeVal":  now,
		"TimePtr":  now,
		"Num":      77,
		"Arr":      []any{1, 2},
		"Bytes":    [4]byte{'a', 'b', 'c', 'd'},
		"Slice":    []any{"go", "c"},
		"IntMap":   mongory.M{"$eq": map[string]any{"x": 1, "y": 2}},
		"NilSlice": mongory.M{"$present": false},
		"NilMap":   mongory.M{"$present": false},
		"Empty":    mongory.M{"$present": false},
		"Inline":   mongory.M{"$present": true},
	})
	if err != nil {
		t.Fatalf("compile struct matcher: %v", err)
	}
	if !mStruct.Match(rec) {
		t.Fatalf("expected richStruct to match")
	}

	// Mismatch branches on struct reflect paths (length mismatch, missing map key, NaN, nil regex ptr)
	mMismatch, err := mongory.Compile(mongory.M{
		"IntMap": mongory.M{"$eq": map[string]any{"x": 1, "z": 9}},
	})
	if err != nil {
		t.Fatalf("compile mismatch: %v", err)
	}
	if mMismatch.Match(rec) {
		t.Fatalf("expected IntMap mismatch")
	}

	mArrLen, err := mongory.Compile(mongory.M{"Arr": mongory.M{"$eq": []any{1}}})
	if err != nil {
		t.Fatalf("compile arr len: %v", err)
	}
	if mArrLen.Match(rec) {
		t.Fatalf("expected Arr len mismatch")
	}

	mNaN, err := mongory.Compile(mongory.M{"FNaN": mongory.M{"$eq": math.NaN()}})
	if err != nil {
		t.Fatalf("compile nan: %v", err)
	}
	if mNaN.Match(rec) {
		t.Fatalf("NaN must not equal NaN")
	}

	mNilRx, err := mongory.Compile(mongory.M{"NilPtr": mongory.M{"$regex": "^a"}})
	if err != nil {
		t.Fatalf("compile nil regex: %v", err)
	}
	if mNilRx.Match(rec) {
		t.Fatalf("nil ptr must not match regex")
	}
}

func TestEdgeConvertersInSetAndReflect(t *testing.T) {
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)

	// Large mixed $in set (> hash threshold) with concrete + interface type converters
	bigIn := make([]any, 0, 24)
	for i := range 16 {
		bigIn = append(bigIn, fmt.Sprintf("v_%d", i))
	}
	bigIn = append(bigIn, true, 42, 3.5, now, [4]byte{'a', 'b', 'c', 'd'}, nil, map[string]any{"x": 1, "y": 2})

	convOpt := mongory.WithConverter(func(c customTag) any { return "v_" + string(c) })
	ifaceOpt := mongory.WithConverter(func(s tagger) any { return s.TagText() })

	// Condition uses customTag & stringerVal pointers to exercise convertReflect converter branches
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
	}
	// Other field does not exist on richStruct, so match is false; verify via sub-matcher without Other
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
	rec.Slice = []string{"go", "c"}
	if ok, tr := m2.Trace(rec); !ok {
		t.Fatalf("expected m2 to match richStruct:\n%s", tr)
	}

	// Non-matching hash $in on reflect values (exercises miss paths)
	recMiss := richStruct{
		Tag:    customTag("999"),
		I64:    999,
		F64:    99.5,
		IntMap: map[string]int{"x": 999},
	}
	if m2.Match(recMiss) {
		t.Fatalf("expected m2 mismatch on recMiss")
	}

	// Struct without converters against large hash $in (exercises op_inclusion containsReflect)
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
}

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
			"f32":      float32(1.5),
			"f32nan":   mongory.M{"$exists": true},
			"f64inf":   mongory.M{"$exists": true},
			"arr":      mongory.M{"$exists": true},
			"bytes":    mongory.M{"$exists": true},
			"slice":    mongory.M{"$exists": true},
			"nilSlice": mongory.M{"$exists": true},
			"tmap":     mongory.M{"$exists": true},
			"nilMap":   mongory.M{"$exists": true},
			"cyc":      mongory.M{"$exists": true},
			"cycMap":   mongory.M{"$exists": true},
			"long":     mongory.M{"$exists": true},
			"time":     now,
			"panicStr": mongory.M{"$exists": true},
		},
	)
	if err != nil {
		t.Fatalf("compile trace matcher: %v", err)
	}

	rec := map[string]any{
		"f32":      float32(1.5),
		"f32nan":   float32(math.NaN()),
		"f64inf":   math.Inf(1),
		"arr":      [2]int{1, 2},
		"bytes":    [4]byte{1, 2, 3, 4},
		"slice":    []string{"x", "y"},
		"nilSlice": ([]string)(nil),
		"tmap":     map[string]int{"a": 1},
		"nilMap":   (map[string]int)(nil),
		"cyc":      cyc,
		"cycMap":   cycMap,
		"long":     longStr,
		"time":     now,
		"panicStr": (*nilSafeStringer)(nil),
	}

	matched, _ := m.TraceTree(rec)
	if !matched {
		t.Fatalf("expected trace tree to match")
	}
	if _, out := m.Trace(rec); out == "" {
		t.Fatalf("expected non-empty trace output")
	}
	if exp := m.Explain(); exp == "" {
		t.Fatalf("expected non-empty explain output")
	}

	// FilterLimit (0, >0) and Find (hit & miss)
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

func TestEdgeNorPresentExtCombinatorsAndTraceReflect(t *testing.T) {
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)

	// 1. $nor on struct (matchReflect pass & fail) + empty $nor Explain
	mNor, err := mongory.Compile(mongory.M{
		"$nor": mongory.A{
			mongory.M{"I64": 1},
			mongory.M{"Name": "Bob"},
		},
	})
	if err != nil {
		t.Fatalf("compile $nor: %v", err)
	}
	if !mNor.Match(richStruct{I64: 2, Name: "Alice"}) {
		t.Fatalf("expected $nor match on struct")
	}
	if mNor.Match(richStruct{I64: 1, Name: "Alice"}) {
		t.Fatalf("expected $nor fail on struct")
	}
	mEmptyNor, err := mongory.Compile(mongory.M{"$nor": mongory.A{}})
	if err != nil {
		t.Fatalf("compile empty $nor: %v", err)
	}
	if mEmptyNor.Explain() == "" {
		t.Fatalf("expected non-empty explain for empty $nor")
	}

	// 2. $present on struct fields (time, bool, string, json.Number, [4]byte, [2]int, int64)
	mPres, err := mongory.Compile(mongory.M{
		"TimeVal": mongory.M{"$present": true},
		"Flag":    mongory.M{"$present": true},
		"Name":    mongory.M{"$present": true},
		"Num":     mongory.M{"$present": true},
		"Bytes":   mongory.M{"$present": true},
		"Arr":     mongory.M{"$present": true},
		"I64":     mongory.M{"$present": true},
	})
	if err != nil {
		t.Fatalf("compile $present: %v", err)
	}
	if !mPres.Match(richStruct{TimeVal: now, Flag: true, Name: "a", Num: json.Number("1"), I64: 1}) {
		t.Fatalf("expected $present match on struct")
	}
	if mPres.Match(richStruct{TimeVal: now, Flag: false, Name: ""}) {
		t.Fatalf("expected $present fail when Flag=false and Name=''")
	}

	// 3. ext_nodes: WithOperator + WithField + WithFieldResolver on struct, negative slice index, missing, Trace
	evenOp := mongory.WithOperator("$even", mongory.Operator{
		MatchElements: true,
		Compile: func(arg any) (mongory.Predicate, error) {
			want, _ := arg.(bool)
			return func(val any, exists bool) bool {
				if !exists {
					return false
				}
				n, ok := val.(int)
				return ok && (n%2 == 0) == want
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
	extRec := richStruct{I64: 4, I32: 6, Arr: [2]int{1, 8}, Slice: []string{"a"}}
	if ok, _ := mExt.Trace(extRec); !ok {
		t.Fatalf("expected extRec match")
	}
	if !mExt.Match(extRec) {
		t.Fatalf("expected extRec Match() to pass")
	}
	if !mExt.Match(&extRec) {
		t.Fatalf("expected &extRec Match() to pass")
	}
	// Trigger Bytes.0 (uint8 array) and Arr.99 (out of bounds) under raw extFieldMatcher
	mExtMiss, err := mongory.Compile(mongory.M{
		"Bytes.0": mongory.M{"$even": true},
		"Arr.99":  mongory.M{"$even": true},
	}, evenOp)
	if err != nil {
		t.Fatalf("compile ext miss: %v", err)
	}
	if mExtMiss.Match(extRec) {
		t.Fatalf("expected ext miss")
	}

	// 4. Combinators with typed map slice & conflicts
	type customDoc map[string]any
	combined := mongory.And(
		mongory.M{"$and": []customDoc{{"a": 1}, {"b": 2}}},
		mongory.M{"a": mongory.M{"$gt": 0}},
		nil,
		mongory.M{},
	)
	if combined == nil {
		t.Fatalf("expected combined doc")
	}
	orDoc := mongory.Or(
		mongory.M{"$or": []customDoc{{"a": 1}, {"a": 1}}},
		mongory.M{"b": 2},
		nil,
	)
	if orDoc == nil {
		t.Fatalf("expected orDoc")
	}

	// 5. Trace on typed map[string]int (hit & miss), defined scalar types (bool/uint/float/string), and struct
	type myBool bool
	type myUint uint
	type myFloat float64
	type myStr string

	mTypedMap, err := mongory.Compile(mongory.M{"x": 1, "missing": mongory.M{"$exists": false}})
	if err != nil {
		t.Fatalf("compile typed map: %v", err)
	}
	if ok, _ := mTypedMap.Trace(map[string]int{"x": 1}); !ok {
		t.Fatalf("expected typed map trace match")
	}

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
}

func TestEdgeSmallInReflectConvAndPointerHooks(t *testing.T) {
	now := time.Date(2026, 11, 29, 5, 0, 0, 0, time.UTC)

	// 1. Small $in / $nin on struct (exercises linear inMatcher.containsReflect)
	mSmallIn, err := mongory.Compile(mongory.M{
		"I64":   mongory.M{"$in": mongory.A{10, 42}},
		"Name":  mongory.M{"$nin": mongory.A{"Bob", "Carol"}},
		"Slice": mongory.M{"$in": mongory.A{"go", "rust"}},
	})
	if err != nil {
		t.Fatalf("compile small in: %v", err)
	}
	rec := richStruct{
		I8:      8,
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
		Arr:     [2]int{1, 2},
		Slice:   []string{"go", "c"},
		IntMap:  map[string]int{"x": 1},
		KeyMap:  map[int]string{1: "a"},
		Tag:     customTag("3"),
	}
	if !mSmallIn.Match(rec) {
		t.Fatalf("expected mSmallIn match")
	}
	if mSmallIn.Match(richStruct{I64: 99, Name: "Bob", Slice: []string{"py"}}) {
		t.Fatalf("expected mSmallIn miss")
	}

	// 2. Small $in + large hash $in with converters on BOTH maps and structs (op_conv.go)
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

	mConvMap, err := mongory.Compile(mongory.M{
		"small": mongory.M{"$in": mongory.A{"v_3", "v_4"}},
		"big":   mongory.M{"$in": bigIn},
		"eq":    mongory.M{"$eq": "v_3"},
		"ne":    mongory.M{"$ne": "v_9"},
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
		"sub":   map[string]any{"k": customTag("99")},
		"arr":   []any{customTag("99")},
	}) {
		t.Fatalf("expected mConvMap miss")
	}

	// Struct equality under converter (exercises valuesEqualReflectConv across all kinds)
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

	// 3. Pointer-receiver WithField / WithFieldResolver + non-string regex on struct
	ptrField := mongory.WithField("pf", func(r *richStruct) any { return r.Name })
	ptrResolver := mongory.WithFieldResolver(func(r *richStruct, name string) (any, bool) {
		if name == "pr" {
			return r.I64, true
		}
		return nil, false
	})
	mPtrHooks, err := mongory.Compile(mongory.M{
		"pf":  "Alice",
		"pr":  42,
		"I64": mongory.M{"$regex": "^4"},
	}, ptrField, ptrResolver)
	if err != nil {
		t.Fatalf("compile mPtrHooks: %v", err)
	}
	if mPtrHooks.Match(&rec) {
		t.Fatalf("expected non-string I64 regex to fail")
	}
	if mPtrHooks.Match(rec) {
		t.Fatalf("expected non-string I64 regex on value struct to fail")
	}
}

func TestEdgeCompareReflectInFastGuardsAndErrors(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

	// 1. compareReflect & compareFloatToAny across time, string, float, uint, json.Number, nil, NaN
	rec := richStruct{
		Name:    "beta",
		I64:     10,
		U64:     20,
		U64Big:  uint64(math.MaxInt64) + 4096,
		F32:     2.5,
		F64:     3.5,
		FNaN:    math.NaN(),
		Num:     json.Number("15"),
		TimeVal: t2,
	}
	mCmp, err := mongory.Compile(mongory.M{
		"Name":    mongory.M{"$gt": "alpha", "$lt": "gamma"},
		"U64":     mongory.M{"$gte": 20, "$lte": 20.0},
		"U64Big":  mongory.M{"$gt": float64(math.MaxInt64)},
		"F32":     mongory.M{"$gt": 2, "$lt": 3.0},
		"F64":     mongory.M{"$gte": 3, "$lte": 4.0},
		"Num":     mongory.M{"$gt": 10, "$lt": 20},
		"TimeVal": mongory.M{"$gt": t1},
	})
	if err != nil {
		t.Fatalf("compile mCmp: %v", err)
	}
	if !mCmp.Match(rec) {
		t.Fatalf("expected mCmp match")
	}
	// Incomparable / NaN / nil ptr compareReflect miss paths
	for _, cond := range []mongory.M{
		{"FNaN": mongory.M{"$gt": 0}},
		{"F64": mongory.M{"$gt": "not-a-number"}},
		{"NilPtr": mongory.M{"$gt": 0}},
		{"TimeVal": mongory.M{"$lt": t1}},
		{"$or": mongory.A{mongory.M{"I64": 99}, mongory.M{"Name": "zzz"}}},
	} {
		m, err := mongory.Compile(cond)
		if err != nil {
			t.Fatalf("compile %v: %v", cond, err)
		}
		if m.Match(rec) {
			t.Fatalf("expected mismatch for %v", cond)
		}
	}

	// 2. Large $in fast-return guards (strings-only set queried with int/time; ints-only set queried with string/time)
	strSet := make([]any, 20)
	intSet := make([]any, 20)
	for i := range 20 {
		strSet[i] = fmt.Sprintf("s_%d", i)
		intSet[i] = i
	}
	mStrOnly, err := mongory.Compile(mongory.M{"x": mongory.M{"$in": strSet}})
	if err != nil {
		t.Fatalf("compile mStrOnly: %v", err)
	}
	if mStrOnly.Match(mongory.M{"x": 5}) || mStrOnly.Match(mongory.M{"x": t1}) {
		t.Fatalf("expected str-only $in miss")
	}
	mIntOnly, err := mongory.Compile(mongory.M{"x": mongory.M{"$in": intSet}})
	if err != nil {
		t.Fatalf("compile mIntOnly: %v", err)
	}
	if mIntOnly.Match(mongory.M{"x": "s_1"}) || mIntOnly.Match(mongory.M{"x": t1}) {
		t.Fatalf("expected int-only $in miss")
	}

	// 3. Invalid $size / $not sub-conditions & compare with converter (map + struct + nil)
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$size": mongory.M{"$bogus": 1}}}); err == nil {
		t.Fatalf("expected error for invalid $size sub-condition")
	}
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$not": mongory.M{"$bogus": 1}}}); err == nil {
		t.Fatalf("expected error for invalid $not sub-condition")
	}

	convOpt := mongory.WithConverter(func(c customTag) any { return len(c) })
	mConvCmp, err := mongory.Compile(mongory.M{"Tag": mongory.M{"$gt": 2}}, convOpt)
	if err != nil {
		t.Fatalf("compile mConvCmp: %v", err)
	}
	if !mConvCmp.Match(mongory.M{"Tag": customTag("abcd")}) {
		t.Fatalf("expected mConvCmp map match")
	}
	if mConvCmp.Match(mongory.M{"Tag": nil}) || mConvCmp.Match(richStruct{Tag: customTag("a")}) {
		t.Fatalf("expected mConvCmp miss")
	}

	// 4. Custom op on map with []any slice (exercises extLiteralMatcher.match & evalListElementsRaw)
	evenOp := mongory.WithOperator("$even", mongory.Operator{
		MatchElements: true,
		Compile: func(arg any) (mongory.Predicate, error) {
			return func(val any, exists bool) bool {
				n, ok := val.(int)
				return exists && ok && n%2 == 0
			}, nil
		},
	})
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

	// 5. Top-level TraceTree on typed map[string]int & []string (snapshotTraceValueDepth reflect.Map/Slice)
	mTopMap, _ := mongory.Compile(mongory.M{"a": 1})
	mTopMap.TraceTree(map[string]int{"a": 1, "b": 2})
	mTopSlice, _ := mongory.Compile(mongory.M{"$size": 2})
	mTopSlice.TraceTree([]string{"x", "y"})

	// 6. Non-pointer interface converter in condition (normalize.go convertReflect lookupIface)
	ifaceOpt := mongory.WithConverter(func(s tagger) any { return s.TagText() })
	mIfaceVal, err := mongory.Compile(mongory.M{"name": stringerVal{text: "ok"}}, ifaceOpt)
	if err != nil {
		t.Fatalf("compile mIfaceVal: %v", err)
	}
	if !mIfaceVal.Match(mongory.M{"name": "ok"}) {
		t.Fatalf("expected mIfaceVal match")
	}

	// 7. Ordered key-value slice (bson.D-style) equality on struct field (compare.go:124)
	type kvEntry struct {
		Key   string
		Value any
	}
	type docHolder struct {
		Doc []kvEntry
	}
	mKV, err := mongory.Compile(mongory.M{"Doc": mongory.M{"$eq": mongory.M{"k": 1}}})
	if err != nil {
		t.Fatalf("compile mKV: %v", err)
	}
	if !mKV.Match(docHolder{Doc: []kvEntry{{Key: "k", Value: 1}}}) {
		t.Fatalf("expected mKV match")
	}

	// 8. Invalid $and / $or / $nor operand errors
	for _, bad := range []mongory.M{
		{"$and": "not-a-slice"},
		{"$or": 123},
		{"$nor": "not-a-slice"},
		{"$and": mongory.A{mongory.M{"$bogus": 1}}},
	} {
		if _, err := mongory.Compile(bad); err == nil {
			t.Fatalf("expected error for %v", bad)
		}
	}
}
