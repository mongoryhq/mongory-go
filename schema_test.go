package mongory_test

import (
	"errors"
	"testing"

	"github.com/mongoryhq/mongory-go"
)

func TestWithStructSchema(t *testing.T) {
	type Item struct {
		SKU   string `json:"sku"`
		Price int    `bson:"price"`
	}
	type Embedded struct {
		Tenant string `json:"tenant"`
	}
	type Profile struct {
		City string         `json:"city"`
		Meta map[string]any `json:"meta"`
	}
	type Order struct {
		Embedded `bson:",inline"`
		ID       string   `mongory:"id"`
		Age      int      `json:"age"`
		Tags     []string `json:"tags"`
		Items    []Item   `json:"items"`
		Profile  *Profile `json:"profile"`
		Extra    any      `json:"extra"`
	}
	type WithInlineMap struct {
		ID    string         `json:"id"`
		Attrs map[string]any `bson:",inline"`
	}

	// Valid queries across tags, inline struct, nested pointer struct, slice indexes,
	// implicit slice-of-struct fields, $elemMatch/$every, $and/$or/$nor/$not, map & any subtrees
	validConds := []M{
		{"id": "o1", "age": M{"$gte": 18}, "tenant": "acme"},
		{"profile.city": "Taipei", "profile.meta.any_nested_key": true},
		{"tags.0": "vip", "tags.-1": "new"},
		{"items.price": M{"$gte": 100}, "items.0.sku": "A1"},
		{"items": M{"$elemMatch": M{"sku": "A1", "price": M{"$gt": 10}}}},
		{"items": M{"$every": M{"price": M{"$gt": 0}}}},
		{"$or": A{M{"age": 20}, M{"$not": M{"profile.city": "Mars"}}}},
		{"$nor": A{M{"tenant": "banned"}}},
		{"extra.anything.deep": 42},
	}
	for _, cond := range validConds {
		if _, err := mongory.Compile(cond, mongory.WithStructSchema[Order]()); err != nil {
			t.Fatalf("Compile(%v) with WithStructSchema[Order] unexpected err: %v", cond, err)
		}
		if _, err := mongory.Compile(cond, mongory.WithStructSchema[*Order]()); err != nil {
			t.Fatalf("Compile(%v) with WithStructSchema[*Order] unexpected err: %v", cond, err)
		}
	}

	// Virtual fields registered via WithField and WithFieldResolver are allowed
	if _, err := mongory.Compile(
		M{"total_cents": M{"$gte": 500}},
		mongory.WithStructSchema[Order](),
		mongory.WithField("total_cents", func(o *Order) any { return o.Age * 100 }),
	); err != nil {
		t.Fatalf("WithStructSchema + WithField unexpected err: %v", err)
	}
	if _, err := mongory.Compile(
		M{"dynamic_attr": "ok"},
		mongory.WithStructSchema[Order](),
		mongory.WithFieldResolver(func(o *Order, field string) (any, bool) { return "ok", field == "dynamic_attr" }),
	); err != nil {
		t.Fatalf("WithStructSchema + WithFieldResolver unexpected err: %v", err)
	}

	// Inline map allows arbitrary keys
	if _, err := mongory.Compile(M{"anything": 1}, mongory.WithStructSchema[WithInlineMap]()); err != nil {
		t.Fatalf("WithStructSchema[WithInlineMap] unexpected err: %v", err)
	}

	// Unknown / misspelled fields fail fast with ErrInvalidCondition
	invalidConds := []M{
		{"agge": 18},
		{"profile.country": "TW"},
		{"tags.foo": "bar"},
		{"items.cost": 10},
		{"items": M{"$elemMatch": M{"cost": 10}}},
		{"items": M{"$every": M{"cost": 10}}},
		{"$or": A{M{"age": 18}, M{"typo": true}}},
		{"$not": M{"missing_field": 1}},
		{"age.sub": 1},
	}
	for _, cond := range invalidConds {
		_, err := mongory.Compile(cond, mongory.WithStructSchema[Order]())
		if !errors.Is(err, mongory.ErrInvalidCondition) {
			t.Fatalf("Compile(%v) err = %v, want ErrInvalidCondition", cond, err)
		}
	}

	// Non-struct type parameter fails with ErrInvalidOption (not ErrInvalidCondition)
	_, err := mongory.Compile(M{"a": 1}, mongory.WithStructSchema[map[string]any]())
	if !errors.Is(err, mongory.ErrInvalidOption) || errors.Is(err, mongory.ErrInvalidCondition) {
		t.Fatalf("WithStructSchema[map] err = %v, want ErrInvalidOption only", err)
	}
	_, err = mongory.Compile(M{"a": 1}, mongory.WithStructSchema[int]())
	if !errors.Is(err, mongory.ErrInvalidOption) {
		t.Fatalf("WithStructSchema[int] err = %v, want ErrInvalidOption", err)
	}
}
