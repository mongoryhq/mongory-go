// Package trace defines the structured AST and evaluation trace node types
// returned by [mongory.Matcher.ExplainTree] and [mongory.Matcher.TraceTree].
//
// Callers normally access these types through the root mongory package aliases
// (mongory.ExplainNode, mongory.TraceNode, mongory.TraceStatus) without needing
// to import this package directly.
package trace

// Status is the evaluation outcome of one node in a [TraceNode] tree.
type Status string

const (
	Pass Status = "pass"
	Fail Status = "fail"
	Skip Status = "skip"
)

// ExplainNode is one node in the structured AST returned by ExplainTree.
type ExplainNode struct {
	Kind     string        `json:"kind"`
	Label    string        `json:"label"`
	Priority int           `json:"priority"`
	Operator string        `json:"operator,omitempty"`
	Field    string        `json:"field,omitempty"`
	Children []ExplainNode `json:"children,omitempty"`
}

// TraceNode is one node in the structured evaluation trace returned by TraceTree.
type TraceNode struct {
	Kind         string      `json:"kind"`
	Status       Status      `json:"status"`
	Label        string      `json:"label"`
	Priority     int         `json:"priority"`
	Operator     string      `json:"operator,omitempty"`
	Field        string      `json:"field,omitempty"`
	Index        *int        `json:"index,omitempty"`
	SkippedCount int         `json:"skipped_count,omitempty"`
	ValueText    string      `json:"value_text,omitempty"`
	Value        any         `json:"value,omitempty"`
	Exists       *bool       `json:"exists,omitempty"`
	Children     []TraceNode `json:"children,omitempty"`
}
