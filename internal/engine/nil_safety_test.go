package engine

import "testing"

func TestNilAndZeroTreeFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		tree *Tree
	}{
		{name: "nil", tree: nil},
		{name: "zero", tree: &Tree{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tree.Match(map[string]any{"a": 1}) {
				t.Fatalf("Match = true, want false")
			}
			if got := tc.tree.Explain(); got != "" {
				t.Fatalf("Explain = %q, want empty", got)
			}
			if matched, trace := tc.tree.Trace(map[string]any{"a": 1}); matched || trace != "" {
				t.Fatalf("Trace = (%v, %q), want (false, \"\")", matched, trace)
			}
		})
	}
}
