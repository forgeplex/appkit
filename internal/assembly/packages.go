package assembly

import (
	"fmt"

	"path"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

type packageInputs struct {
	syntax      gen.DSLInput
	events      []gen.EventDeclaration
	consumers   map[string]ConsumerContract
	errors      []gen.ErrorDeclaration
	domain      map[string][]byte
	loadTypes   gen.PackageLoader
	typeImports map[string]bool
	adapters    map[string]gen.HTTPSet

	invocations gen.PublishedPackage
	files       map[string][]byte
	rpc         []protocol
	tree        workspace.DirectorySnapshot
	sources     []workspace.File
	retired     []string
}

// Discover the published packages once. Bind directory membership as well as
// the declaration bytes so an added or removed package invalidates a saved plan.
func publishedPackages(dir string, p *manifest.Project) (packageInputs, error) {
	tree, err := workspace.CaptureDirectory(dir, "contract")
	if err != nil {
		return packageInputs{}, err
	}
	out := map[string][]byte{}
	inputs := packageInputs{tree: tree, files: out}
	var candidates []string
	publishedPkgs := map[string]string{}
	for _, e := range tree.Entries {
		if e.Kind != workspace.DirectoryFile || e.Path == "contract.yaml" {
			continue
		}
		if strings.HasSuffix(e.Path, ".appkit") && path.Base(e.Path) != "contract.appkit" {
			if strings.Count(e.Path, "/") > 1 {
				return packageInputs{}, fmt.Errorf("contract/%s: expected contract/*.appkit or contract/<package>/*.appkit", e.Path)
			}
			if pkg, _, ok := strings.Cut(e.Path, "/"); ok {
				if !gen.ValidTypePackage(pkg) {
					return packageInputs{}, fmt.Errorf("invalid shared type package %s", pkg)
				}
				marker := "contract/" + pkg + "/" + typeMarker
				out[marker] = mark(marker, []byte("package "+pkg+"\n"))
			}
			data, state, err := required(dir, "contract/"+e.Path)
			if err != nil {
				return packageInputs{}, err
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
			if path.Base(rel) == "contract.yaml" || path.Base(rel) == "contract.appkit" {
				return packageInputs{}, fmt.Errorf("%s: 契约声明只能放在 contract/<包名>/contract.appkit 或 contract/<包名>/contract.yaml，api 和 catalog 为保留目录", rel)
			}
			continue
		}
		switch name {
		case "codes.yaml", "events.yaml", "codes.gen.go", "events.gen.go":
			return packageInputs{}, fmt.Errorf("%s: 请将 errors 和 events 合并到同包 contract.appkit/contract.yaml 并移走旧生成物", rel)
		case "contract.yaml", "contract.appkit":
			if prev, exists := publishedPkgs[pkg]; exists {
				return packageInputs{}, fmt.Errorf("%s: 与 %s 冲突，同一契约包只能保留一份契约声明", rel, prev)
			}
			publishedPkgs[pkg] = rel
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
				inputs.invocations = *files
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
	for _, decl := range p.Packages {
		if decl.Worker == nil {
			continue
		}
		pkg := strings.TrimPrefix(decl.Path, p.Module+"/contract/")
		if out["contract/"+pkg+"/service.gen.go"] == nil || out["contract/"+pkg+"/wrap.gen.go"] == nil {
			return packageInputs{}, fmt.Errorf("worker %s requires a generated Service and WrapService in %s", decl.Worker.Name, decl.Path)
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
