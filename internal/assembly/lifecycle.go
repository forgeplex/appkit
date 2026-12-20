package assembly

import (
	"fmt"
	"github.com/forgeplex/appkit/internal/gen/lifecycle"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"os"
	"path/filepath"
)

func lifecycleSources(dir string, p *manifest.Project, writer bool, out map[string][]byte, before map[string]workspace.File, changes *[]workspace.Change, listRetired bool) error {
	if p.Kind != "domain" {
		return nil
	}
	base := "internal/" + p.Domain + "/aggregate"
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat(base)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: expected directory", base)
	}
	f, err := root.Open(base)
	if err != nil {
		return err
	}
	defer f.Close()
	entries, err := f.ReadDir(-1)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		folder := base + "/" + e.Name() + "/"
		name := folder + "state.yaml"
		data, state, err := workspace.ReadFile(dir, name, maxFile)
		if err != nil {
			return err
		}
		if changes != nil {
			before[name] = state
			*changes = append(*changes, workspace.Change{Path: name, Operation: workspace.OperationAssert})
		}
		code, doc := folder+"lifecycle.gen.go", folder+"lifecycle.gen.md"
		test := folder + "lifecycle.gen_test.go"
		adapter := "internal/postgres/lifecycle_" + e.Name() + ".gen.go"
		if state.Exists && writer {
			b, err := lifecycleAdapter(p, e.Name())
			if err != nil {
				return err
			}
			if b != nil {
				out[adapter] = mark(adapter, b)
			}
		}
		if !state.Exists {
			for _, k := range []string{code, doc, test} {
				if listRetired {
					out[k] = nil
					continue
				}
				b, s, err := workspace.ReadFile(dir, k, maxFile)
				if err != nil {
					return err
				}
				if !s.Exists {
					continue
				}
				if changes == nil || !intact(k, b) {
					return fmt.Errorf("%s: missing state.yaml", k)
				}
				out[k] = nil
			}
			continue
		}
		file := folder + "aggregate.go"
		aggregate, s, err := workspace.ReadFile(dir, file, maxFile)
		if err != nil {
			return err
		} else if !s.Exists {
			return fmt.Errorf("%s: missing aggregate.go", name)
		}
		m, err := lifecycle.Parse(data)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := m.CheckGuards(aggregate); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if changes != nil {
			before[file] = s
			*changes = append(*changes, workspace.Change{Path: file, Operation: workspace.OperationAssert})
		}
		src, graph, err := m.Render(filepath.Base(e.Name()))
		if err != nil {
			return err
		}
		tests, err := m.Tests(e.Name())
		if err != nil {
			return err
		}
		out[test] = mark(test, tests)
		out[code], out[doc] = mark(code, src), mark(doc, graph)
	}
	return nil
}
