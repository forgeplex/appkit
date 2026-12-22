package assembly

import (
	"fmt"
	"go/token"
	"path"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

type packageInputs struct {
	events      []gen.EventDeclaration
	consumers   map[string]ConsumerContract
	errors      []gen.ErrorDeclaration
	domain      map[string][]byte
	loadTypes   gen.PackageLoader
	typeImports map[string]bool
	httpSets    map[string]gen.HTTPSet

	invocationLimits map[string]int
	files            map[string][]byte
	rpc              []protocol
	tree             workspace.DirectorySnapshot
	sources          []workspace.File
	retired          []string
}

// Discover the published packages once. Bind directory membership as well as
// the declaration bytes so an added or removed package invalidates a saved plan.
func publishedPackages(dir string, p *manifest.Project, transform sourceTransform) (packageInputs, error) {
	tree, err := workspace.CaptureDirectory(dir, "contract")
	if err != nil {
		return packageInputs{}, err
	}
	out := map[string][]byte{}
	inputs := packageInputs{tree: tree, files: out}
	var candidates []string
	for _, e := range tree.Entries {
		if e.Kind != workspace.DirectoryFile || e.Path == "contract.yaml" {
			continue
		}
		if strings.HasSuffix(e.Path, ".appkit") {
			if strings.Count(e.Path, "/") > 1 {
				return packageInputs{}, fmt.Errorf("contract/%s: expected contract/*.appkit or contract/<package>/*.appkit", e.Path)
			}
			if pkg, _, ok := strings.Cut(e.Path, "/"); ok {
				if pkg == "catalog" || pkg == "api" || pkg == "_" || !token.IsIdentifier(pkg) {
					return packageInputs{}, fmt.Errorf("invalid shared type package %s", pkg)
				}
				marker := "contract/" + pkg + "/" + typeMarker
				out[marker] = mark(marker, []byte("package "+pkg+"\n"))
			}
			data, state, err := required(dir, "contract/"+e.Path)
			if err != nil {
				return packageInputs{}, err
			}
			if transform != nil {
				data, err = transform(state.Path, data)
				if err != nil {
					return inputs, err
				}
			}
			if inputs.domain == nil {
				inputs.domain = map[string][]byte{}
			}
			inputs.domain[state.Path] = data
			inputs.sources = append(inputs.sources, state)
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
			inputs.errors = append(inputs.errors, files.Errors...)
			inputs.events = append(inputs.events, files.Events...)
			if pkg == p.Domain+"v2" {
				inputs.invocationLimits = files.InvocationLimits
			}
			if len(files.Internal) > 0 {
				suffix := ""
				if files.Version == 2 {
					suffix = "V2"
				}
				alias := serviceAlias(p, pkg, "Service"+suffix)
				if alias == "" {
					return packageInputs{}, fmt.Errorf("%s: internalRPC 需要本域提供无名 Service%s", rel, suffix)
				}
				group := protocol{Name: "RPC" + gen.OperationField(pkg), RPC: alias, RPCSuffix: suffix, Routes: files.Internal}
				if p.Embedded {
					group.Unless = "Headless"
				}
				inputs.rpc = append(inputs.rpc, group)
			}
			for file, body := range files.Files {
				target := "contract/" + pkg + "/" + file
				out[target] = mark(target, body)
			}
		default:
			if name == typeMarker || gen.PublishedOutput(name) {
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

// Match the alias used by the generated provider. A consumer, an imported
// package with the same base name, or a named instance cannot satisfy it.
func serviceAlias(p *manifest.Project, pkg, service string) string {
	for i, decl := range p.Packages {
		if decl.Path == p.Module+"/contract/"+pkg && slices.Contains(decl.Provides, manifest.Instance{Type: service}) {
			return fmt.Sprintf("c%d", i)
		}
	}
	return ""
}
