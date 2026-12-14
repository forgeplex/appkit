package assembly

import (
	"fmt"
	"path"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/workspace"
)

type packageInputs struct {
	tree    workspace.DirectorySnapshot
	sources []workspace.File
	retired []string
}

// Discover the published packages once. Bind directory membership as well as
// the declaration bytes so an added or removed package invalidates a saved plan.
func publishedPackages(dir string, out map[string][]byte) (packageInputs, error) {
	tree, err := workspace.CaptureDirectory(dir, "contract")
	if err != nil {
		return packageInputs{}, err
	}
	inputs := packageInputs{tree: tree}
	var candidates []string
	for _, e := range tree.Entries {
		if e.Kind != workspace.DirectoryFile || e.Path == "contract.yaml" {
			continue
		}
		pkg, name, ok := strings.Cut(e.Path, "/")
		rel := "contract/" + e.Path
		if !ok || strings.Contains(name, "/") || pkg == "api" || pkg == "catalog" {
			if path.Base(rel) == "contract.yaml" {
				return packageInputs{}, fmt.Errorf("%s: 契约声明只能放在 contract/<包名>/contract.yaml，api 和 catalog 为保留目录", rel)
			}
			continue
		}
		switch name {
		case "codes.yaml", "events.yaml", "codes.gen.go", "events.gen.go":
			return packageInputs{}, fmt.Errorf("%s: 请将 errors 和 events 合并到同包 contract.yaml 并移走旧生成物", rel)
		case "contract.yaml":
			data, f, err := required(dir, rel)
			if err != nil {
				return packageInputs{}, err
			}
			inputs.sources = append(inputs.sources, f)
			files, err := gen.RenderPublishedPackage(rel, data, pkg)
			if err != nil {
				return packageInputs{}, err
			}
			for file, body := range files {
				target := "contract/" + pkg + "/" + file
				out[target] = mark(target, body)
			}
		default:
			if gen.PublishedOutput(name) {
				candidates = append(candidates, rel)
			}
		}
	}
	for _, rel := range candidates {
		if _, ok := out[rel]; !ok {
			inputs.retired = append(inputs.retired, rel)
		}
	}
	return inputs, nil
}
