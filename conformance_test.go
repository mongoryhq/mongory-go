package mongory_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/mongoryhq/mongory-go"
)

// Cross-language conformance tests driven by mongory-spec fixtures.
// Point MONGORY_SPEC_DIR at a mongory-spec checkout to enable:
//
//	MONGORY_SPEC_DIR=../mongory-spec go test -run TestConformance ./...

var conformanceDirs = []string{
	"array", "compare", "composite", "errors", "existence", "field", "inclusion", "regex",
}

type specSuite struct {
	Description string         `json:"description"`
	Condition   map[string]any `json:"condition"`
	Error       bool           `json:"error"`
	Records     []struct {
		Data     any  `json:"data"`
		Expected bool `json:"expected"`
	} `json:"records"`
}

func resolveSpecDir() string {
	if env := os.Getenv("MONGORY_SPEC_DIR"); env != "" {
		return env
	}
	for _, candidate := range []string{"mongory-spec", filepath.Join("..", "mongory-spec")} {
		if info, err := os.Stat(filepath.Join(candidate, "fixtures")); err == nil && info.IsDir() {
			return candidate
		}
	}
	return ""
}

func TestConformance(t *testing.T) {
	specDir := resolveSpecDir()
	if specDir == "" {
		t.Skip("mongory-spec fixtures not found and MONGORY_SPEC_DIR not set")
	}
	for _, dir := range conformanceDirs {
		files, err := filepath.Glob(filepath.Join(specDir, "fixtures", dir, "*.json"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Fatalf("no fixtures under %s/fixtures/%s", specDir, dir)
		}
		for _, file := range files {
			runSpecFile(t, file)
		}
	}
}

func runSpecFile(t *testing.T, file string) {
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber() // keep 30 and 30.0 distinct
	var suites []specSuite
	if err := dec.Decode(&suites); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	for _, s := range suites {
		t.Run(filepath.Base(file)+"/"+s.Description, func(t *testing.T) {
			m, err := mongory.Compile(s.Condition)
			if s.Error {
				if !errors.Is(err, mongory.ErrInvalidCondition) {
					t.Fatalf("expected ErrInvalidCondition for condition %v, got %v", s.Condition, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			if len(s.Records) == 0 {
				t.Fatalf("suite %q has no records", s.Description)
			}
			if m.ExplainTree() == nil {
				t.Fatalf("ExplainTree() returned nil for suite %q", s.Description)
			}
			for _, r := range s.Records {
				if got := m.Match(r.Data); got != r.Expected {
					t.Errorf("Match(%v) = %v, want %v", r.Data, got, r.Expected)
				}
				traced, tree := m.TraceTree(r.Data)
				if traced != r.Expected || tree == nil {
					t.Errorf("TraceTree(%v) = (%v, %v), want (%v, non-nil)", r.Data, traced, tree, r.Expected)
				}
			}
		})
	}
}
