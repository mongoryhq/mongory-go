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
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$nin": 5, "$ne": nil}}); err == nil {
		t.Fatal("expected $nin with a non-array to fail")
	}
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$gt": 0, "$ne": mongory.M{"$foo": 1}}}); err != nil {
		t.Fatalf("$ne with an object value is a literal: %v", err)
	}
	if _, err := mongory.Compile(mongory.M{"a": mongory.M{"$gt": 0, "$foo": 1, "$ne": nil}}); err == nil {
		t.Fatal("expected unknown operator in the positive part to fail")
	}
}
