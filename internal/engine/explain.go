// Layer: explain/trace — ExplainNode/TraceNode aliases & ASCII tree rendering
package engine

import (
	"fmt"
	"strings"

	"github.com/mongoryhq/mongory-go/trace"
)

// TraceStatus is the evaluation outcome of one node in a TraceNode tree.
type TraceStatus = trace.Status

const (
	TracePass = trace.Pass
	TraceFail = trace.Fail
	TraceSkip = trace.Skip
)

// ExplainNode is one node in the structured tree returned by ExplainTree.
type ExplainNode = trace.ExplainNode

// TraceNode is one node in the structured evaluation trace returned by TraceTree.
type TraceNode = trace.TraceNode

func renderExplainNode(buf *strings.Builder, node *ExplainNode, prefix string, isLast, isRoot bool) {
	childPrefix := writeTreeLine(buf, prefix, isLast, isRoot, node.Label)
	for i := range node.Children {
		renderExplainNode(buf, &node.Children[i], childPrefix, i == len(node.Children)-1, false)
	}
}

func renderTraceNode(buf *strings.Builder, node *TraceNode, prefix string, isLast, isRoot bool) {
	var line string
	if node.Kind == "skip" {
		line = fmt.Sprintf("[SKIP] %s", node.Label)
	} else {
		line = fmt.Sprintf("[%s] %s | value=%s", strings.ToUpper(string(node.Status)), node.Label, node.ValueText)
	}
	childPrefix := writeTreeLine(buf, prefix, isLast, isRoot, line)
	for i := range node.Children {
		renderTraceNode(buf, &node.Children[i], childPrefix, i == len(node.Children)-1, false)
	}
}

func childPrefixFor(prefix string, isLast, isRoot bool) string {
	if isRoot {
		return ""
	}
	if isLast {
		return prefix + "    "
	}
	return prefix + "│   "
}

func writeTreeLine(buf *strings.Builder, prefix string, isLast, isRoot bool, line string) string {
	if isRoot {
		buf.WriteString(line)
		buf.WriteByte('\n')
		return ""
	}
	buf.WriteString(prefix)
	if isLast {
		buf.WriteString("└── ")
	} else {
		buf.WriteString("├── ")
	}
	buf.WriteString(line)
	buf.WriteByte('\n')
	return childPrefixFor(prefix, isLast, false)
}

// nodeMeta is a matcher's static description, the single source for the
// header fields of both its ExplainNode and its TraceNode.
type nodeMeta struct {
	kind     string
	label    string
	operator string
	field    string
	priority int
}

// explainBranch is implemented by matchers whose explain node has children.
type explainBranch interface {
	explainChildren() []matcher
}

// explainChildrenOf lets wrapper matchers expose their delegate's children.
func explainChildrenOf(m matcher) []matcher {
	if b, ok := m.(explainBranch); ok {
		return b.explainChildren()
	}
	return nil
}

// arrayRecordFailMeta describes a literal whose array-record matcher could not be built.
func arrayRecordFailMeta(priority int) nodeMeta {
	return nodeMeta{kind: "array_record", label: "ArrayRecord", priority: priority}
}

func explainOf(m matcher) ExplainNode {
	md := m.meta()
	out := ExplainNode{Kind: md.kind, Label: md.label, Priority: md.priority, Operator: md.operator, Field: md.field}
	if children := explainChildrenOf(m); len(children) > 0 {
		out.Children = make([]ExplainNode, len(children))
		for i, c := range children {
			out.Children[i] = explainOf(c)
		}
	}
	return out
}
