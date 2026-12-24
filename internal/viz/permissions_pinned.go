package viz

import (
	"bytes"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// A System can depend on a domain with any repository name. Keep its
// verified declarations local to this host. A missing pin or a package
// without a literal declaration cannot make a permission known.
func pinnedPermissions(dir string, project *manifest.Project) []PermissionInfo {
	if project.Kind != "system" || len(project.Modules) == 0 {
		return nil
	}
	mod, _, err := workspace.ReadFile(dir, "go.mod", 8<<20)
	if err != nil {
		return nil
	}
	sum, _, err := workspace.ReadFile(dir, "go.sum", 8<<20)
	if err != nil {
		return nil
	}
	var out []PermissionInfo
	for _, dep := range project.Modules {
		a, err := contractpin.Load(mod, sum, dep.Path)
		if err != nil {
			continue
		}
		p, err := manifest.ParseV2(a.Files[".appkit.yml"])
		if err != nil || p.Kind != "domain" || p.Module != dep.Path {
			continue
		}
		source := RepoInfo{Name: dep.Path + "@" + a.Version, Domain: p.Domain}
		seen := map[string]bool{}
		var files []*parsedGoFile
		constants := map[string]string{}
		for _, name := range slices.Sorted(maps.Keys(a.Files)) {
			if path.Dir(name) != "internal/"+p.Domain || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			raw := a.Files[name]
			if !bytes.Contains(raw, []byte("PermissionDecl")) && !bytes.Contains(raw, []byte("const ")) {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), name, raw, 0)
			if err != nil {
				continue
			}
			collectStringConsts(f, f.Name.Name, constants)
			files = append(files, &parsedGoFile{rel: name, pkg: f.Name.Name, file: f})
		}
		for _, f := range files {
			extractPermissions(f, &source, constants, seen)
		}
		out = append(out, source.Permissions...)
	}
	return out
}
