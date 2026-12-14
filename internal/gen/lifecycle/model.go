// Package lifecycle compiles an aggregate's finite state space.
package lifecycle

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Axis struct {
	Name     string
	Codes    []string
	Initial  string
	Terminal []string
}
type Step struct {
	Action string
	Guard  string
	From   []string
	To     []string
}
type Model struct {
	Axes  []Axis
	Steps []Step
}

var code = regexp.MustCompile("^[A-Z][A-Za-z0-9]{0,47}$")

func Parse(data []byte) (Model, error) {
	var m Model
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(&m); err != nil {
		return Model{}, err
	}
	if d.Decode(new(any)) != io.EOF {
		return Model{}, fmt.Errorf("state.yaml: expected one document")
	}
	if err := m.validate(); err != nil {
		return Model{}, err
	}
	return m, nil
}

// Tuples use declaration order. Reachability is computed across complete
// tuples, never by assuming that independent axis projections can coincide.
func (m Model) validate() error {
	if len(m.Axes) == 0 || len(m.Axes) > 16 || len(m.Steps) == 0 || len(m.Steps) > 4096 {
		return fmt.Errorf("invalid lifecycle size")
	}
	names := map[string]bool{}
	initial := []string{}
	for _, a := range m.Axes {
		if !code.MatchString(a.Name) || names[a.Name] || len(a.Codes) > 256 || !slices.Contains(a.Codes, a.Initial) {
			return fmt.Errorf("invalid axis %q", a.Name)
		}
		names[a.Name] = true
		seen := map[string]bool{}
		for _, c := range a.Codes {
			if !code.MatchString(c) || seen[c] {
				return fmt.Errorf("invalid or duplicate code %s.%s", a.Name, c)
			}
			seen[c] = true
		}
		for _, c := range a.Terminal {
			if !seen[c] {
				return fmt.Errorf("invalid terminal %s.%s", a.Name, c)
			}
			delete(seen, c)
		}
		initial = append(initial, a.Initial)
	}
	edges := map[string][]string{}
	keys := map[string]bool{}
	for i, s := range m.Steps {
		if !code.MatchString(s.Action) || !code.MatchString(s.Guard) || len(s.From) != len(m.Axes) || len(s.To) != len(m.Axes) || slices.Equal(s.From, s.To) {
			return fmt.Errorf("invalid transition %d", i)
		}
		for j, a := range m.Axes {
			if !slices.Contains(a.Codes, s.From[j]) || !slices.Contains(a.Codes, s.To[j]) || (s.From[j] != s.To[j] && slices.Contains(a.Terminal, s.From[j])) {
				return fmt.Errorf("invalid transition %d on %s", i, a.Name)
			}
		}
		src := strings.Join(s.From, "/")
		key := src + ":" + s.Action
		if keys[key] {
			return fmt.Errorf("ambiguous transition %s", key)
		}
		keys[key] = true
		edges[src] = append(edges[src], strings.Join(s.To, "/"))
	}
	queue := []string{strings.Join(initial, "/")}
	visited := map[string]bool{}
	reached := map[string]bool{}
	for len(queue) > 0 {
		v := queue[0]
		queue = queue[1:]
		if visited[v] {
			continue
		}
		visited[v] = true
		for i, c := range strings.Split(v, "/") {
			reached[m.Axes[i].Name+"."+c] = true
		}
		queue = append(queue, edges[v]...)
	}
	for _, s := range m.Steps {
		if !visited[strings.Join(s.From, "/")] {
			return fmt.Errorf("unreachable transition %s", s.Action)
		}
	}
	for _, a := range m.Axes {
		for _, c := range a.Codes {
			if !reached[a.Name+"."+c] {
				return fmt.Errorf("unreachable code %s.%s", a.Name, c)
			}
		}
	}
	return nil
}
