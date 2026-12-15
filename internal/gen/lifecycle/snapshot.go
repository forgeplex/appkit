package lifecycle

import (
	"fmt"
	"go/format"
	"go/token"
	"sort"
	"strings"
)

// Canonical keys include axis names, so reordering axes does not reinterpret stored values.
func (m Model) key(c []string) string {
	parts := make([]string, len(c))
	for i, v := range c {
		parts[i] = m.Axes[i].Name + "=" + v
	}
	sort.Strings(parts)
	return strings.Join(parts, "/")
}

func (m Model) tuples() [][]string {
	var all [][]string
	seen := map[string]bool{}
	for _, s := range m.Steps {
		for _, c := range [][]string{s.From, s.To} {
			k := m.key(c)
			if !seen[k] {
				all = append(all, c)
				seen[k] = true
			}
		}
	}
	return all
}

func (m Model) snapshots(src *strings.Builder, tuple func([]string) string) {
	states := m.tuples()
	fmt.Fprintln(src, "func restoreLifecycle(key string)(lifecycle,bool){switch key{")
	for _, c := range states {
		fmt.Fprintf(src, "case %q:return %s,true\n", m.key(c), tuple(c))
	}
	fmt.Fprintln(src, "};return lifecycle{},false}")
	fmt.Fprintln(src, "func(v lifecycle)snapshot()string{switch v{")
	for _, c := range states {
		fmt.Fprintf(src, "case %s:return %q\n", tuple(c), m.key(c))
	}
	fmt.Fprintln(src, "};return \"\"}")
}

// Tests use real guard outcomes for zero facts. Domains supply business-specific fixtures.
func (m Model) Tests(pkg string) ([]byte, error) {
	if !token.IsIdentifier(pkg) || pkg == "_" {
		return nil, fmt.Errorf("invalid aggregate package")
	}
	if err := m.validate(); err != nil {
		return nil, err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\nimport \"testing\"\nfunc TestGeneratedLifecycleMatrix(t *testing.T){\n", pkg)
	fmt.Fprintln(&b, `if _,ok:=restoreLifecycle("");ok{t.Fatal("empty snapshot accepted")}
 var facts guardFacts
 states:=[]string{`)
	for _, c := range m.tuples() {
		fmt.Fprintf(&b, "%q,\n", m.key(c))
	}
	fmt.Fprintln(&b, "}\nactions:=map[string]func(*lifecycle,guardFacts)(Transition,bool){")
	seen := map[string]bool{}
	for _, s := range m.Steps {
		if !seen[s.Action] {
			fmt.Fprintf(&b, "%q:(*lifecycle).apply%s,\n", s.Action, s.Action)
			seen[s.Action] = true
		}
	}
	fmt.Fprintln(&b, "}\nallowed:=map[[2]string]struct{to string;guard func(guardFacts)bool}{")
	for _, s := range m.Steps {
		fmt.Fprintf(&b, "{%q,%q}:{%q,guard%s},\n", m.key(s.From), s.Action, m.key(s.To), s.Guard)
	}
	fmt.Fprintln(&b, `}
 for _,from:=range states{
 start,ok:=restoreLifecycle(from)
 if !ok||start.snapshot()!=from{t.Fatal(from)}
 for action,apply:=range actions{
 v:=start
 edge,exists:=allowed[[2]string{from,action}]
 want:=exists&&edge.guard(facts)
 change,ok:=apply(&v,facts)
 if ok!=want||(!want&&(v!=start||change!=(Transition{})))||(want&&(v.snapshot()!=edge.to||change!=(Transition{action,from,edge.to}))){t.Fatal(from,action)}
 }
 }
 }`)
	return format.Source([]byte(b.String()))
}
