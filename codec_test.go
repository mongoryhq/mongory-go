package mongory_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/mongoryhq/mongory-go"
)

func TestMatcherJSONAndTextCodec(t *testing.T) {
	type RoutingRule struct {
		ID     string           `json:"id"`
		Filter *mongory.Matcher `json:"filter"`
	}

	raw := `{"id":"r1","filter":{"age":{"$gte":18},"big":9007199254740993}}`
	var rule RoutingRule
	if err := json.Unmarshal([]byte(raw), &rule); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	if rule.Filter == nil || !rule.Filter.Match(M{"age": 20, "big": int64(9007199254740993)}) {
		t.Fatal("unmarshaled Matcher should match exact int64 and age >= 18")
	}
	if rule.Filter.Match(M{"age": 20, "big": int64(9007199254740992)}) {
		t.Fatal("unmarshaled Matcher must preserve int64 precision")
	}

	encoded, err := json.Marshal(rule)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var roundTripped RoutingRule
	if err := json.Unmarshal(encoded, &roundTripped); err != nil {
		t.Fatalf("round-trip json.Unmarshal failed: %v", err)
	}
	if !roundTripped.Filter.Match(M{"age": 20, "big": int64(9007199254740993)}) {
		t.Fatal("round-tripped Matcher should preserve exact match semantics")
	}

	// Value-field struct, JSON null, and zero Matcher
	type ValueRule struct {
		Filter mongory.Matcher `json:"filter"`
	}
	var vr ValueRule
	if err := json.Unmarshal([]byte(`{"filter":null}`), &vr); err != nil {
		t.Fatalf("Unmarshal null failed: %v", err)
	}
	if vr.Filter.Match(M{"age": 20}) {
		t.Fatal("zero Matcher from null should not match")
	}
	b, err := json.Marshal(vr)
	if err != nil || string(b) != `{"filter":null}` {
		t.Fatalf("Marshal zero Matcher = (%s, %v), want {\"filter\":null}", b, err)
	}

	// Marshal a Matcher compiled from Go maps and from nil (match-all)
	mGo := mongory.MustCompile(M{"status": "active"})
	if b, err := json.Marshal(mGo); err != nil || string(b) != `{"status":"active"}` {
		t.Fatalf("Marshal Go Matcher = (%s, %v)", b, err)
	}
	mAll := mongory.MustCompile(nil)
	if b, err := json.Marshal(mAll); err != nil || string(b) != `{}` {
		t.Fatalf("Marshal match-all Matcher = (%s, %v)", b, err)
	}

	// UnmarshalText
	var tm mongory.Matcher
	if err := tm.UnmarshalText([]byte(`{"role":"admin"}`)); err != nil {
		t.Fatalf("UnmarshalText failed: %v", err)
	}
	if !tm.Match(M{"role": "admin"}) || tm.Match(M{"role": "user"}) {
		t.Fatal("UnmarshalText matcher mismatch")
	}

	// Invalid condition / invalid JSON fail at decode time
	var bad RoutingRule
	if err := json.Unmarshal([]byte(`{"id":"bad","filter":{"$nope":1}}`), &bad); !errors.Is(err, mongory.ErrInvalidCondition) {
		t.Fatalf("expected ErrInvalidCondition, got %v", err)
	}
}

func TestMatcherSQLScannerAndValuer(t *testing.T) {
	var m mongory.Matcher
	if v, err := m.Value(); err != nil || v != nil {
		t.Fatalf("zero Matcher.Value() = (%v, %v), want (nil, nil)", v, err)
	}

	if err := m.Scan(`{"active":true,"age":{"$gte":21}}`); err != nil {
		t.Fatalf("Scan(string) failed: %v", err)
	}
	if !m.Match(M{"active": true, "age": 25}) || m.Match(M{"active": true, "age": 18}) {
		t.Fatal("scanned Matcher mismatch")
	}
	val, err := m.Value()
	if err != nil || val != `{"active":true,"age":{"$gte":21}}` {
		t.Fatalf("Value() = (%v, %v)", val, err)
	}

	if err := m.Scan([]byte(`{"role":"ops"}`)); err != nil {
		t.Fatalf("Scan([]byte) failed: %v", err)
	}
	if !m.Match(M{"role": "ops"}) {
		t.Fatal("Scan([]byte) matcher mismatch")
	}

	if err := m.Scan(nil); err != nil {
		t.Fatalf("Scan(nil) failed: %v", err)
	}
	if m.Match(M{"role": "ops"}) {
		t.Fatal("Scan(nil) should reset Matcher")
	}

	if err := m.Scan(12345); !errors.Is(err, mongory.ErrInvalidCondition) {
		t.Fatalf("Scan(int) err = %v, want ErrInvalidCondition", err)
	}

	// Value() error propagation when source contains unmarshalable value
	badValMatcher := mongory.MustCompile(M{"fn": func() {}})
	if _, err := badValMatcher.Value(); err == nil {
		t.Fatal("expected Value() error for unmarshalable Go source")
	}
}
