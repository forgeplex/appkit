package lifecycle

import (
	"fmt"
	"go/format"
	"go/token"
	"strings"
)

// Render applies whole tuples in one assignment after a successful guard.
// No method accepts a destination or mutates a single independent dimension.
func (m Model) Render(pkg string) ([]byte, []byte, error) {
	if !token.IsIdentifier(pkg) || pkg == "_" {
		return nil, nil, fmt.Errorf("invalid aggregate package")
	}
	if err := m.validate(); err != nil {
		return nil, nil, err
	}
	var src, doc strings.Builder
	fmt.Fprintf(&src, "package %s\n", pkg)
	fmt.Fprintln(&doc, "# Lifecycle\n\n```mermaid\nstateDiagram-v2")
	var init []string
	for i, a := range m.Axes {
		fmt.Fprintf(&src, "type axis%d string\n", i)
		for j, c := range a.Codes {
			fmt.Fprintf(&src, "const code%d_%d axis%d = %q\n", i, j, i, c)
		}
		init = append(init, a.Initial)
	}
	fmt.Fprintln(&src, "type lifecycle struct {")
	for i, a := range m.Axes {
		fmt.Fprintf(&src, "state%s axis%d\n", a.Name, i)
	}
	fmt.Fprintln(&src, "}")
	tuple := func(c []string) string {
		parts := make([]string, len(c))
		for i, v := range c {
			parts[i] = fmt.Sprintf("%q", v)
		}
		return "lifecycle{" + strings.Join(parts, ",") + "}"
	}
	fmt.Fprintf(&src, "func initialLifecycle()lifecycle{return %s}\n", tuple(init))
	m.snapshots(&src, tuple)
	nodes := map[string]int{}
	node := func(c []string) int {
		k := strings.Join(c, " / ")
		if id, ok := nodes[k]; ok {
			return id
		}
		id := len(nodes)
		nodes[k] = id
		fmt.Fprintf(&doc, "state %q as S%d\n", k, id)
		return id
	}
	fmt.Fprintf(&doc, "[*] --> S%d\n", node(init))
	actions := map[string][]Step{}
	var order []string
	for _, s := range m.Steps {
		if _, ok := actions[s.Action]; !ok {
			order = append(order, s.Action)
		}
		actions[s.Action] = append(actions[s.Action], s)
		fmt.Fprintf(&doc, "S%d --> S%d: %s [%s]\n", node(s.From), node(s.To), s.Action, s.Guard)
	}
	for _, a := range order {
		fmt.Fprintf(&src, "func(v *lifecycle)apply%s(f guardFacts)bool{switch *v{\n", a)
		for _, s := range actions[a] {
			fmt.Fprintf(&src, "case %s: if !guard%s(f){return false};*v=%s;return true\n", tuple(s.From), s.Guard, tuple(s.To))
		}
		fmt.Fprintln(&src, "};return false}")
	}
	fmt.Fprintln(&doc, "```\n\n| From | Action | Guard | To |\n|---|---|---|---|")
	for _, s := range m.Steps {
		fmt.Fprintf(&doc, "| %s | %s | %s | %s |\n", strings.Join(s.From, " / "), s.Action, s.Guard, strings.Join(s.To, " / "))
	}
	b, err := format.Source([]byte(src.String()))
	return b, []byte(doc.String()), err
}
