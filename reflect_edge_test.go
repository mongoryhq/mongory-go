package mongory_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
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

	for _, cond := range []mongory.M{
		{"IntMap": mongory.M{"$eq": map[string]any{"x": 1, "z": 9}}},
		{"Arr": mongory.M{"$eq": []any{1}}},
		{"FNaN": mongory.M{"$eq": math.NaN()}},
		{"NilPtr": mongory.M{"$regex": "^a"}},
	} {
		m, err := mongory.Compile(cond)
		if err != nil {
			t.Fatalf("compile %v: %v", cond, err)
		}
		if m.Match(rec) {
			t.Fatalf("expected mismatch for %v", cond)
		}
	}
}

func TestEdgeNorPresentAndSmallInReflect(t *testing.T) {
	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)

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

	mSmallIn, err := mongory.Compile(mongory.M{
		"I64":   mongory.M{"$in": mongory.A{10, 42}},
		"Name":  mongory.M{"$nin": mongory.A{"Bob", "Carol"}},
		"Slice": mongory.M{"$in": mongory.A{"go", "rust"}},
	})
	if err != nil {
		t.Fatalf("compile small in: %v", err)
	}
	if !mSmallIn.Match(richStruct{I64: 42, Name: "Alice", Slice: []string{"go", "c"}}) {
		t.Fatalf("expected mSmallIn match")
	}
	if mSmallIn.Match(richStruct{I64: 99, Name: "Bob", Slice: []string{"py"}}) {
		t.Fatalf("expected mSmallIn miss")
	}
}

func TestEdgeCompareReflectInFastGuardsAndErrors(t *testing.T) {
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)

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

	for _, bad := range []mongory.M{
		{"a": mongory.M{"$size": mongory.M{"$bogus": 1}}},
		{"a": mongory.M{"$not": mongory.M{"$bogus": 1}}},
		{"$and": "not-a-slice"},
		{"$or": 123},
		{"$nor": "not-a-slice"},
		{"$and": mongory.A{mongory.M{"$bogus": 1}}},
	} {
		if _, err := mongory.Compile(bad); !errors.Is(err, mongory.ErrInvalidCondition) {
			t.Fatalf("expected ErrInvalidCondition for %v, got %v", bad, err)
		}
	}
}

func TestNestedExistsFalseReflectAndTrace(t *testing.T) {
	type leaf struct{ C int }
	type mid struct{ B *leaf }
	type outer struct {
		A      *mid
		T      time.Time
		Bytes  [4]byte
		IntMap map[int]string
		Scalar int
	}

	m, err := mongory.Compile(mongory.M{"A.B.C": mongory.M{"$exists": false}})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	if !m.Match(outer{}) {
		t.Fatalf("expected nil pointer parent to match nested $exists:false")
	}
	if !m.Match(outer{A: &mid{}}) {
		t.Fatalf("expected nil leaf parent to match nested $exists:false")
	}
	if m.Match(outer{A: &mid{B: &leaf{C: 0}}}) {
		t.Fatalf("expected present leaf to mismatch nested $exists:false")
	}
	if m.Match(nil) {
		t.Fatalf("expected nil root to mismatch nested $exists:false")
	}

	for _, cond := range []mongory.M{
		{"T.x.y": mongory.M{"$exists": false}},
		{"Bytes.x.y": mongory.M{"$exists": false}},
		{"IntMap.x.y": mongory.M{"$exists": false}},
		{"Scalar.x.y": mongory.M{"$exists": false}},
	} {
		mc, err := mongory.Compile(cond)
		if err != nil {
			t.Fatalf("compile %v: %v", cond, err)
		}
		rec := outer{T: time.Now(), Bytes: [4]byte{1, 2, 3, 4}, IntMap: map[int]string{1: "a"}, Scalar: 7}
		if !mc.Match(rec) {
			t.Fatalf("expected %v to match non-container intermediate parent", cond)
		}
		if matched, _ := mc.TraceTree(rec); !matched {
			t.Fatalf("expected TraceTree(%v) to match", cond)
		}
	}

	mExt, err := mongory.Compile(
		mongory.M{"A.B.C": mongory.M{"$exists": false}},
		mongory.WithField("A", func(o outer) any { return o.A }),
	)
	if err != nil {
		t.Fatalf("compile ext: %v", err)
	}
	if matched, _ := mExt.TraceTree(outer{}); !mExt.Match(outer{}) || !matched {
		t.Fatalf("expected extFieldMatcher nested $exists:false to match on nil parent")
	}
	if !mExt.Match(mongory.M{"A": nil}) {
		t.Fatalf("expected extFieldMatcher nested $exists:false to match on map nil parent")
	}

	mExtScalar, err := mongory.Compile(
		mongory.M{"T.x.y": mongory.M{"$exists": false}},
		mongory.WithField("A", func(o outer) any { return o.A }),
	)
	if err != nil {
		t.Fatalf("compile ext scalar: %v", err)
	}
	if !mExtScalar.Match(outer{T: time.Now()}) {
		t.Fatalf("expected extFieldMatcher nested $exists:false to match on scalar struct parent")
	}

	mAll, err := mongory.Compile(mongory.M{
		"A.B.C": mongory.M{"$exists": false},
		"A.B.D": mongory.M{"$exists": false},
	})
	if err != nil {
		t.Fatalf("compile all: %v", err)
	}
	if !mAll.Match(outer{}) || mAll.Match(outer{A: &mid{B: &leaf{C: 1}}}) {
		t.Fatalf("unexpected match result for nested sibling $exists:false")
	}

	mAny, err := mongory.Compile(mongory.M{
		"A": mongory.M{
			"$or": mongory.A{
				mongory.M{"B.C": mongory.M{"$exists": false}},
				mongory.M{"B.D": 1},
			},
		},
	})
	if err != nil {
		t.Fatalf("compile any: %v", err)
	}
	if !mAny.Match(outer{}) {
		t.Fatalf("expected nested $or with $exists:false to match on nil parent")
	}
}
