package assembly

import (
	"fmt"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

func targetSources(dir string, p *manifest.Project, transform sourceTransform) (packageInputs, error) {
	var inputs packageInputs
	tree, err := workspace.CaptureDirectory(dir, "http")
	if err != nil {
		return inputs, err
	}
	sets := map[string]gen.HTTPSet{}
	inputs.adapters = map[string]gen.HTTPSet{}
	for _, e := range tree.Entries {
		if e.Kind != workspace.DirectoryFile || !strings.HasSuffix(e.Path, ".appkit") {
			continue
		}
		path := "http/" + e.Path
		data, state, err := required(dir, path)
		if err != nil {
			return inputs, err
		}
		if transform != nil {
			data, err = transform(state.Path, data)
			if err != nil {
				return inputs, err
			}
		}
		set, err := gen.ParseHTTP(path, data)
		if err != nil {
			return inputs, err
		}
		if set.Adapter != "" {
			if err := inputs.addAdapter(dir, p, path, set); err != nil {
				return inputs, err
			}
		} else {
			sets[strings.TrimSuffix(e.Path, ".appkit")] = set
		}
		inputs.sources = append(inputs.sources, state)
	}
	inputs.httpSets = map[string]gen.HTTPSet{}
	used := map[string]bool{}
	for _, target := range p.Targets {
		if target.HTTP == "" {
			continue
		}
		set, ok := sets[target.HTTP]
		if !ok {
			return inputs, fmt.Errorf("target %s: missing http/%s.appkit", target.Name, target.HTTP)
		}
		if target.Session == nil || set.Auth != target.Session.Policy {
			return inputs, fmt.Errorf("target %s: http/%s.appkit requires approved session policy", target.Name, target.HTTP)
		}
		for _, r := range set.Routes {
			for _, name := range r.Middleware {
				if slices.Contains(target.Middleware, name) {
					return inputs, fmt.Errorf("%s: middleware %s already runs on target %s", r.Location, name, target.Name)
				}
			}
		}
		inputs.httpSets[target.Name] = set
		used[target.HTTP] = true
	}
	for name := range sets {
		if !used[name] {
			return inputs, fmt.Errorf("http/%s.appkit is not selected by a target", name)
		}
	}
	if len(sets) > 0 || len(inputs.adapters) > 0 {
		inputs.tree = tree
	}
	return inputs, nil
}
