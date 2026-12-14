package viz

import (
	"github.com/forgeplex/appkit/internal/assembly"
	"os"
	"sort"
	"strings"

	"github.com/forgeplex/appkit/internal/gen/lifecycle"
	"github.com/forgeplex/appkit/internal/workspace"
)

type LifecycleInfo struct {
	Name  string   `json:"name"`
	Axes  []string `json:"axes"`
	Edges []string `json:"edges"`
	Gaps  []string `json:"gaps"`
}

// Static evidence only. Generated files do not establish runtime coverage.
func scanLifecycles(dir, domain string) []LifecycleInfo {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	base := "internal/" + domain + "/aggregate/"
	fd, err := root.Open(base)
	if err != nil {
		return nil
	}
	defer fd.Close()
	entries, err := fd.ReadDir(-1)
	if err != nil {
		return nil
	}
	var list []LifecycleInfo
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		prefix := base + entry.Name() + "/"
		data, state, err := workspace.ReadFile(dir, prefix+"state.yaml", 8<<20)
		if err == nil && !state.Exists {
			continue
		}
		info := LifecycleInfo{Name: entry.Name()}
		m, e := lifecycle.Parse(data)
		if err != nil || e != nil {
			info.Gaps = []string{"state.yaml"}
			list = append(list, info)
			continue
		}
		for _, axis := range m.Axes {
			info.Axes = append(info.Axes, axis.Name)
		}
		for _, s := range m.Steps {
			info.Edges = append(info.Edges, strings.Join(s.From, " / ")+" → "+strings.Join(s.To, " / ")+" · "+s.Action+" ["+s.Guard+"]")
		}
		source, _, err := workspace.ReadFile(dir, prefix+"aggregate.go", 8<<20)
		if err != nil || m.CheckGuards(source) != nil {
			info.Gaps = append(info.Gaps, "aggregate.go")
		}
		code, doc, e1 := m.Render(info.Name)
		tests, e2 := m.Tests(info.Name)
		for _, file := range []struct {
			name string
			want []byte
			err  error
		}{{"lifecycle.gen.go", code, e1}, {"lifecycle.gen_test.go", tests, e2}, {"lifecycle.gen.md", doc, e1}} {
			actual, _, err := workspace.ReadFile(dir, prefix+file.name, 8<<20)

			if file.err != nil || err != nil || !assembly.MatchesGenerated(prefix+file.name, actual, file.want) {
				info.Gaps = append(info.Gaps, file.name)
			}
		}
		list = append(list, info)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	return list
}
