package mongory_test

import (
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/mongoryhq/mongory-go"
)

type negInner struct {
	B any
}

type negRecord struct {
	A    any
	Ptrs []*int
	Nums [2]int
	When time.Time
}

type timeValuerBox struct {
	tm time.Time
}

func (b timeValuerBox) Time() time.Time {
	return b.tm
}

// Null conditions follow mongory-spec 0.5.0: null means explicit nil or missing,
// null negations apply to the whole field path, and missing parents propagate.
func TestNullAndNegationSemantics(t *testing.T) {
	five := 5
	tests := []struct {
		name string
		cond mongory.M
		rec  any
		want bool
	}{
		{"$eq null on missing", mongory.M{"a": mongory.M{"$eq": nil}}, mongory.M{}, true},
		{"$eq null on array containing nil", mongory.M{"a": mongory.M{"$eq": nil}}, mongory.M{"a": A{1, nil}}, true},
		{"$eq null on array without nil", mongory.M{"a": mongory.M{"$eq": nil}}, mongory.M{"a": A{1}}, false},
		{"$ne null on missing", mongory.M{"a": mongory.M{"$ne": nil}}, mongory.M{}, false},
		{"$nin null on missing", mongory.M{"a": mongory.M{"$nin": A{nil}}}, mongory.M{}, false},
		{"$ne null through array with element missing the key", mongory.M{"a.b": mongory.M{"$ne": nil}}, mongory.M{"a": A{mongory.M{"b": 5}, mongory.M{}}}, false},
		{"$nin with null through array", mongory.M{"a.b": mongory.M{"$nin": A{1, nil}}}, mongory.M{"a": A{mongory.M{"b": 2}, mongory.M{"b": 3}}}, true},
		{"$ne non-null stays per element", mongory.M{"a.b": mongory.M{"$ne": 5}}, mongory.M{"a": A{mongory.M{"b": 5}, mongory.M{}}}, true},
		{"$ne under scalar parent", mongory.M{"a.b": mongory.M{"$ne": 5}}, mongory.M{"a": 1}, true},
		{"$ne null with positive sibling", mongory.M{"a": mongory.M{"$ne": nil, "$gt": 1}}, mongory.M{"a": 5}, true},
		{"$not with positive sibling", mongory.M{"a": mongory.M{"$not": mongory.M{"$gt": 9}, "$gt": 1}}, mongory.M{"a": 5}, true},
		{"nested $not of $ne null", mongory.M{"a": mongory.M{"$not": mongory.M{"$ne": nil}}}, mongory.M{}, true},
		{"negation on nil root", mongory.M{"a": mongory.M{"$ne": nil}}, nil, false},
		{"negation on scalar root", mongory.M{"a": mongory.M{"$ne": nil}}, 7, false},

		// Reflect (struct / typed container) records.
		{"struct $ne null", mongory.M{"A": mongory.M{"$ne": nil}}, negRecord{A: 4}, true},
		{"struct $ne null on nil field", mongory.M{"A": mongory.M{"$ne": nil}}, &negRecord{}, false},
		{"struct nested $ne null through struct", mongory.M{"A.B": mongory.M{"$ne": nil}}, negRecord{A: negInner{B: nil}}, false},
		{"struct $eq null on typed slice with nil", mongory.M{"Ptrs": mongory.M{"$eq": nil}}, negRecord{Ptrs: []*int{&five, nil}}, true},
		{"struct $eq null on typed slice without nil", mongory.M{"Ptrs": mongory.M{"$eq": nil}}, negRecord{Ptrs: []*int{&five}}, false},
		{"typed map root $ne null", mongory.M{"a": mongory.M{"$ne": nil}}, map[string]int{"a": 4}, true},
		{"non-string-key map root never matches", mongory.M{"a": mongory.M{"$ne": nil}}, map[int]int{1: 1}, false},
		{"typed slice root is a container", mongory.M{"0": mongory.M{"$ne": nil}}, []int{4}, true},
		{"int array root is a container", mongory.M{"0": mongory.M{"$ne": nil}}, [2]int{4, 5}, true},
		{"byte array root never matches", mongory.M{"0": mongory.M{"$ne": nil}}, [2]byte{1, 2}, false},
		{"time root never matches", mongory.M{"a": mongory.M{"$ne": nil}}, time.Unix(0, 0), false},
		{"regexp root never matches", mongory.M{"a": mongory.M{"$ne": nil}}, regexp.MustCompile("x"), false},
		{"struct without the field", mongory.M{"a": mongory.M{"$ne": nil}}, struct{ int }{1}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := mongory.MustCompile(tt.cond)
			if got := m.Match(tt.rec); got != tt.want {
				t.Fatalf("Match(%#v) = %v, want %v", tt.rec, got, tt.want)
			}
			if got, _ := m.Trace(tt.rec); got != tt.want {
				t.Fatalf("Trace(%#v) = %v, want %v", tt.rec, got, tt.want)
			}
		})
	}
}

func TestNegationStructTypeCache(t *testing.T) {
	m := mongory.MustCompile(mongory.M{"A": mongory.M{"$ne": nil}})
	type other struct{ A int }
	for range 2 {
		if !m.Match(negRecord{A: 1}) || !m.Match(other{A: 1}) || m.Match(time.Unix(0, 0)) {
			t.Fatal("unexpected result while switching record types")
		}
	}
}

func TestNegationCompileLimits(t *testing.T) {
	cond := mongory.M{"a": mongory.M{"$gt": 0, "$ne": nil, "$nin": A{7, nil}}}
	if _, err := mongory.Compile(cond); err != nil {
		t.Fatalf("Compile: %v", err)
	}
	limited := 0
	for nodes := 1; nodes <= 12; nodes++ {
		if _, err := mongory.Compile(cond, mongory.WithMaxNodes(nodes)); err != nil {
			if !errors.Is(err, mongory.ErrLimitExceeded) {
				t.Fatalf("WithMaxNodes(%d): unexpected error %v", nodes, err)
			}
			limited++
		}
	}
	if limited == 0 {
		t.Fatal("expected small node limits to reject the condition")
	}
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$nin": 5, "$ne": nil}}); !errors.Is(err, mongory.ErrInvalidCondition) {
		t.Fatalf("expected $nin with a non-array to fail with ErrInvalidCondition, got %v", err)
	}
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$gt": 0, "$ne": mongory.M{"$foo": 1}}}); err != nil {
		t.Fatalf("$ne with an object value is a literal: %v", err)
	}
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$gt": 0, "$foo": 1, "$ne": nil}}); !errors.Is(err, mongory.ErrInvalidCondition) {
		t.Fatalf("expected unknown operator in the positive part to fail with ErrInvalidCondition, got %v", err)
	}
}

type nullableBox struct {
	set bool
	val any
}

type scalarTag int

func TestNullAndNegationEdgeRegressions(t *testing.T) {
	// Bug #2: splitNegations must preserve sibling literal nil sub-fields.
	mSib := mongory.MustCompile(mongory.M{"a.b": mongory.M{"$ne": nil}, "a.c": nil})
	for _, tc := range []struct {
		rec  mongory.M
		want bool
	}{
		{mongory.M{"a": mongory.M{"b": 1, "c": nil}}, true},
		{mongory.M{"a": mongory.M{"b": 1}}, true},
		{mongory.M{"a": mongory.M{"b": 1, "c": 999}}, false},
		{mongory.M{"a": mongory.M{"b": nil, "c": nil}}, false},
	} {
		if got := mSib.Match(tc.rec); got != tc.want {
			t.Fatalf("sibling nil Match(%#v) = %v, want %v", tc.rec, got, tc.want)
		}
	}

	// Bug #3: $eq: null / unlifted $ne: null must scan arrays even outside Literal.
	for _, tc := range []struct {
		cond mongory.M
		rec  any
		want bool
	}{
		{mongory.M{"$eq": nil}, A{1, nil}, true},
		{mongory.M{"$eq": nil}, A{1, 2}, false},
		{mongory.M{"a": mongory.M{"$or": A{mongory.M{"$eq": nil}, mongory.M{"$eq": 99}}}}, mongory.M{"a": A{1, nil}}, true},
		{mongory.M{"a": mongory.M{"$or": A{mongory.M{"$eq": nil}, mongory.M{"$eq": 99}}}}, mongory.M{"a": A{1, 2}}, false},
		{mongory.M{"a": mongory.M{"$and": A{mongory.M{"$ne": nil}}}}, mongory.M{"a": A{1, nil}}, false},
		{mongory.M{"a": mongory.M{"$and": A{mongory.M{"$ne": nil}}}}, mongory.M{"a": A{1, 2}}, true},
		{mongory.M{"a": mongory.M{"$not": mongory.M{"$ne": nil}}}, mongory.M{"a": A{1, nil}}, true},
		{mongory.M{"a": mongory.M{"$not": mongory.M{"$ne": nil}}}, mongory.M{"a": A{1, 2}}, false},
		{mongory.M{"a": mongory.M{"$elemMatch": mongory.M{"$eq": nil}}}, mongory.M{"a": A{A{1, nil}}}, true},
	} {
		m := mongory.MustCompile(tc.cond)
		if got := m.Match(tc.rec); got != tc.want {
			t.Fatalf("array null Match(%v, %#v) = %v, want %v", tc.cond, tc.rec, got, tc.want)
		}
	}

	// Bug #3 + #4: converter parity for nullConvMatcher and inConvMatcher (<16 & >=16).
	convOpt := mongory.WithConverter(func(b nullableBox) any {
		if !b.set {
			return nil
		}
		return b.val
	})
	mConvNull := mongory.MustCompile(mongory.M{"a": mongory.M{"$or": A{mongory.M{"$eq": nil}}}}, convOpt)
	if !mConvNull.Match(mongory.M{"a": A{1, nullableBox{set: false}}}) {
		t.Fatal("expected converter nil in array to match $eq: null under $or")
	}
	if mConvNull.Match(mongory.M{"a": A{1, nullableBox{set: true, val: 2}}}) {
		t.Fatal("expected non-nil converter element in array not to match $eq: null under $or")
	}
	type convSliceHolder struct{ Items []nullableBox }
	mConvSlice := mongory.MustCompile(mongory.M{"Items": mongory.M{"$or": A{mongory.M{"$eq": nil}}}}, convOpt)
	if !mConvSlice.Match(convSliceHolder{Items: []nullableBox{{set: true, val: 1}, {set: false}}}) {
		t.Fatal("expected reflect converter nil element to match $eq: null under $or")
	}
	if mConvSlice.Match(convSliceHolder{Items: []nullableBox{{set: true, val: 1}}}) {
		t.Fatal("expected reflect converter non-nil slice not to match $eq: null under $or")
	}

	largeWithNil := make(A, 20)
	for i := range 19 {
		largeWithNil[i] = i + 10
	}
	largeWithNil[19] = nil
	for _, list := range []A{A{nil, 1}, largeWithNil} {
		mIn := mongory.MustCompile(mongory.M{"a": mongory.M{"$in": list}}, convOpt)
		if !mIn.Match(mongory.M{}) {
			t.Fatalf("expected $in(%d items w/ nil) with converter to match missing", len(list))
		}
		mNin := mongory.MustCompile(mongory.M{"a": mongory.M{"$nin": list}}, convOpt)
		if mNin.Match(mongory.M{}) {
			t.Fatalf("expected $nin(%d items w/ nil) with converter to reject missing", len(list))
		}
	}

	// Bug #6: notMatcher honors WithField / WithFieldResolver on scalar / time types.
	tNow := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	mGetter := mongory.MustCompile(
		mongory.M{"year": mongory.M{"$ne": nil}},
		mongory.WithField("year", func(t time.Time) any { return t.Year() }),
	)
	if !mGetter.Match(tNow) {
		t.Fatal("expected WithField getter on time.Time to satisfy $ne: nil")
	}
	if matched, tree := mGetter.TraceTree(tNow); !matched || tree == nil {
		t.Fatalf("expected TraceTree for WithField getter on time.Time to match with non-nil tree, got (%v, %v)", matched, tree)
	}
	if mGetter.Match("not-a-time") {
		t.Fatal("expected unhandled scalar not to satisfy $ne: nil")
	}

	mResolver := mongory.MustCompile(
		mongory.M{"tag": mongory.M{"$ne": nil}},
		mongory.WithFieldResolver(func(s scalarTag, field string) (any, bool) {
			if field == "tag" {
				return int(s), s > 0
			}
			return nil, false
		}),
	)
	if !mResolver.Match(scalarTag(5)) || mResolver.Match(scalarTag(-1)) {
		t.Fatal("unexpected WithFieldResolver result on named scalar with $ne: nil")
	}
	if matched, tree := mResolver.TraceTree(scalarTag(5)); !matched || tree == nil {
		t.Fatalf("expected TraceTree for WithFieldResolver on named scalar to match with non-nil tree, got (%v, %v)", matched, tree)
	}

	// Bug #7: evalMatcherOnRaw with custom op must respect documentOnly on *notMatcher,
	// and extFieldMatcher [N]byte raw branch must propagate missing.
	customPositive := mongory.WithOperator("$pos", mongory.Operator{
		Compile: func(any) (mongory.Predicate, error) {
			return func(val any, exists bool) bool {
				n, ok := val.(int)
				return exists && ok && n > 0
			}, nil
		},
	})
	mCustom := mongory.MustCompile(
		mongory.M{"items": mongory.M{"$elemMatch": mongory.M{"$or": A{
			mongory.M{"a": mongory.M{"$ne": nil}},
			mongory.M{"b": mongory.M{"$pos": true}},
		}}}},
		customPositive,
	)
	if mCustom.Match(mongory.M{"items": A{1, nil}}) {
		t.Fatal("expected scalar/nil elements in $elemMatch not to satisfy lifted $ne: nil when custom op active")
	}
	if !mCustom.Match(mongory.M{"items": A{mongory.M{"a": 1}}}) {
		t.Fatal("expected object element in $elemMatch to satisfy lifted $ne: nil when custom op active")
	}

	type byteHolder struct{ Raw [4]byte }
	mBytesRaw := mongory.MustCompile(mongory.M{"Raw.x": mongory.M{"$pos": true}}, customPositive)
	if mBytesRaw.Match(byteHolder{Raw: [4]byte{1, 2, 3, 4}}) {
		t.Fatal("expected nested [4]byte under custom op to propagate missing and fail $pos")
	}
	mBytesMissing := mongory.MustCompile(mongory.M{"Raw": mongory.M{"x": mongory.M{"$exists": false}}, "other": mongory.M{"$pos": true}}, customPositive)
	if !mBytesMissing.Match(mongory.M{"Raw": [4]byte{1, 2, 3, 4}, "other": 1}) {
		t.Fatal("expected nested $exists: false over [4]byte with raw custom op sibling to match")
	}
}

func TestNullAndNegationCoveragePaths(t *testing.T) {
	convOpt := mongory.WithConverter(func(b nullableBox) any {
		if !b.set {
			return nil
		}
		return b.val
	})
	mConvDirect := mongory.MustCompile(mongory.M{"a": mongory.M{"$eq": nil}}, convOpt)
	if !mConvDirect.Match(mongory.M{}) {
		t.Fatal("expected converter $eq: nil to match missing field")
	}
	if !mConvDirect.Match(mongory.M{"a": nullableBox{set: false}}) {
		t.Fatal("expected converter $eq: nil to match boxed nil")
	}
	if mConvDirect.Match(mongory.M{"a": nullableBox{set: true, val: 5}}) {
		t.Fatal("expected converter $eq: nil not to match boxed value")
	}
	if got := mConvDirect.Explain(); got == "" {
		t.Fatal("expected non-empty Explain output")
	}
	if matched, _ := mConvDirect.Trace(mongory.M{"a": nullableBox{set: false}}); !matched {
		t.Fatal("expected Trace to match boxed nil")
	}
	if matched, tree := mConvDirect.TraceTree(mongory.M{"a": nullableBox{set: false}}); !matched || tree == nil {
		t.Fatalf("expected TraceTree to match boxed nil with non-nil tree, got (%v, %v)", matched, tree)
	}

	one := 1
	type ptrSliceHolder struct{ Items []*int }
	for _, m := range []*mongory.Matcher{
		mongory.MustCompile(mongory.M{"a": mongory.M{"$or": A{mongory.M{"$eq": nil}, mongory.M{"$gt": 10}}}}),
		mongory.MustCompile(mongory.M{"a": mongory.M{"$or": A{mongory.M{"$eq": nil}, mongory.M{"$gt": 10}}}}, convOpt),
	} {
		if !m.Match(mongory.M{"a": A{1, nil}}) {
			t.Fatal("expected $eq: nil in $or to match nil element")
		}
		if !m.Match(mongory.M{"a": A{1, (*int)(nil)}}) {
			t.Fatal("expected $eq: nil in $or to match typed nil pointer element")
		}
		if !m.Match(mongory.M{"a": A{1, (*negInner)(nil)}}) {
			t.Fatal("expected $eq: nil in $or to match typed struct nil pointer element")
		}
	}
	for _, m := range []*mongory.Matcher{
		mongory.MustCompile(mongory.M{"Items": mongory.M{"$or": A{mongory.M{"$eq": nil}, mongory.M{"$gt": 10}}}}),
		mongory.MustCompile(mongory.M{"Items": mongory.M{"$or": A{mongory.M{"$eq": nil}, mongory.M{"$gt": 10}}}}, convOpt),
	} {
		if !m.Match(ptrSliceHolder{Items: []*int{&one, nil}}) {
			t.Fatal("expected reflect []*int slice with nil to match $eq: nil")
		}
		if m.Match(ptrSliceHolder{Items: []*int{&one}}) {
			t.Fatal("expected reflect []*int slice without nil not to match $eq: nil")
		}
	}

	// Struct slice Filter exercises notMatcher.isDocumentReflect on nil ptr & time.Time hooks.
	mStructNe := mongory.MustCompile(mongory.M{"B": mongory.M{"$ne": nil}})
	if mStructNe.Match((*negInner)(nil)) {
		t.Fatal("expected typed nil struct pointer not to match $ne: nil")
	}
	filteredPtrs := mongory.Filter([]*negInner{nil, {B: 1}}, mStructNe)
	if len(filteredPtrs) != 1 || filteredPtrs[0].B != 1 {
		t.Fatalf("unexpected Filter result on []*negInner: %+v", filteredPtrs)
	}

	t0 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	t1 := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	mTimeGetter := mongory.MustCompile(
		mongory.M{"year": mongory.M{"$ne": nil}},
		mongory.WithField("year", func(tm time.Time) any {
			if tm.Year() < 2026 {
				return nil
			}
			return tm.Year()
		}),
	)
	gotGetter := mongory.Filter([]time.Time{t0, t1}, mTimeGetter)
	if len(gotGetter) != 1 || !gotGetter[0].Equal(t0) {
		t.Fatalf("unexpected Filter result with WithField[time.Time]: %+v", gotGetter)
	}
	if !mTimeGetter.Match(t0) || mTimeGetter.Match(t1) || !mTimeGetter.Match(&t0) || mTimeGetter.Match(&t1) {
		t.Fatalf("unexpected Match result with WithField[time.Time]")
	}

	mTimeResolver := mongory.MustCompile(
		mongory.M{"year": mongory.M{"$ne": nil}},
		mongory.WithFieldResolver(func(tm time.Time, field string) (any, bool) {
			if field == "year" && tm.Year() >= 2026 {
				return tm.Year(), true
			}
			return nil, false
		}),
	)
	gotResolver := mongory.Filter([]time.Time{t0, t1}, mTimeResolver)
	if len(gotResolver) != 1 || !gotResolver[0].Equal(t0) {
		t.Fatalf("unexpected Filter result with WithFieldResolver[time.Time]: %+v", gotResolver)
	}
	if !mTimeResolver.Match(t0) || mTimeResolver.Match(t1) || !mTimeResolver.Match(&t0) || mTimeResolver.Match(&t1) {
		t.Fatalf("unexpected Match result with WithFieldResolver[time.Time]")
	}

	mBoxGetter := mongory.MustCompile(
		mongory.M{"year": mongory.M{"$ne": nil}},
		mongory.WithField("year", func(b timeValuerBox) any {
			if b.tm.Year() < 2026 {
				return nil
			}
			return b.tm.Year()
		}),
	)
	gotBoxGetter := mongory.Filter([]timeValuerBox{{tm: t0}, {tm: t1}}, mBoxGetter)
	if len(gotBoxGetter) != 1 || !gotBoxGetter[0].tm.Equal(t0) {
		t.Fatalf("unexpected Filter result with WithField[timeValuerBox]: %+v", gotBoxGetter)
	}

	mBoxResolver := mongory.MustCompile(
		mongory.M{"year": mongory.M{"$ne": nil}},
		mongory.WithFieldResolver(func(b timeValuerBox, field string) (any, bool) {
			if field == "year" && b.tm.Year() >= 2026 {
				return b.tm.Year(), true
			}
			return nil, false
		}),
	)
	gotBoxResolver := mongory.Filter([]timeValuerBox{{tm: t0}, {tm: t1}}, mBoxResolver)
	if len(gotBoxResolver) != 1 || !gotBoxResolver[0].tm.Equal(t0) {
		t.Fatalf("unexpected Filter result with WithFieldResolver[timeValuerBox]: %+v", gotBoxResolver)
	}

	// Custom op inside $elemMatch hits evalMatcherOnRaw *notMatcher branch.
	customEq := mongory.WithOperator("$isPos", mongory.Operator{
		Compile: func(any) (mongory.Predicate, error) {
			return func(val any, exists bool) bool {
				n, ok := val.(int)
				return exists && ok && n > 0
			}, nil
		},
	})
	mRawNot := mongory.MustCompile(
		mongory.M{"items": mongory.M{"$elemMatch": mongory.M{"a": mongory.M{"$ne": nil, "$isPos": true}}}},
		customEq,
	)
	if mRawNot.Match(mongory.M{"items": A{1, mongory.M{"a": -1}}}) {
		t.Fatal("expected scalar / non-matching elements to fail")
	}
	if !mRawNot.Match(mongory.M{"items": A{mongory.M{"a": 2}}}) {
		t.Fatal("expected matching object element to pass")
	}

	// Node limit errors during unlifted $ne: nil compilation.
	sawErr := false
	for maxNodes := 1; maxNodes <= 5; maxNodes++ {
		_, err := mongory.Compile(mongory.M{"a": mongory.M{"$not": mongory.M{"$ne": nil}}}, mongory.WithMaxNodes(maxNodes))
		if err != nil {
			if !errors.Is(err, mongory.ErrLimitExceeded) {
				t.Fatalf("expected ErrLimitExceeded at maxNodes=%d, got %v", maxNodes, err)
			}
			sawErr = true
		}
	}
	if !sawErr {
		t.Fatal("expected Compile with tight MaxNodes to hit ErrLimitExceeded")
	}
}
