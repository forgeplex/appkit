package assembly

import (
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

func targetSources(dir string, p *manifest.Project, syntax gen.DSLInput) (packageInputs, error) {
	var inputs packageInputs
	tree, err := workspace.CaptureDirectory(dir, "http")
	if err != nil {
		return inputs, err
	}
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
		set, err := syntax.ParseHTTP(path, data)
		if err != nil {
			return inputs, err
		}
		if err := inputs.addAdapter(dir, p, path, set); err != nil {
			return inputs, err
		}
		inputs.sources = append(inputs.sources, state)
	}
	if len(inputs.adapters) > 0 {
		inputs.tree = tree
	}
	return inputs, nil
}
