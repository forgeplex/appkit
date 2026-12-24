package gen

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/manifest"
)

// PackageLoader reads only pinned declaration bytes, never Go programs.
type PackageLoader func(string) (map[string][]byte, error)

type structScope struct {
	files  map[string]sourceFile
	types  map[string]map[string]wire.Rule
	owners map[string]string
}

// linkSources resolves package names before expanding named structs. The budget
// applies to the expanded tree too: repeated aliases must not amplify input.
func (syntax DSLInput) linkSources(p *manifest.Project, data map[string][]byte, load PackageLoader) (map[string]sourceFile, map[string]map[string]wire.Rule, error) {
	root := p.Module + "/contract"
	sources := map[string]map[string][]byte{}
	for file, b := range data {
		dir := path.Dir(file)
		pkg := root
		if strings.HasPrefix(dir, "contract/") {
			pkg = p.Module + "/" + dir
		}
		if sources[pkg] == nil {
			sources[pkg] = map[string][]byte{}
		}
		sources[pkg][file] = b
	}
	scopes := map[string]*structScope{}
	visiting := map[string]bool{}
	var collect func(string) error
	collect = func(pkg string) error {
		if visiting[pkg] {
			return fmt.Errorf("cyclic import %s", pkg)
		}
		if scopes[pkg] != nil {
			return nil
		}
		if len(scopes) >= 128 {
			return fmt.Errorf("too many contract packages")
		}
		scope := &structScope{map[string]sourceFile{}, map[string]map[string]wire.Rule{}, map[string]string{}}
		scopes[pkg] = scope
		visiting[pkg] = true
		defer delete(visiting, pkg)
		files := sources[pkg]
		if files == nil && load != nil && pkg != root && !strings.HasPrefix(pkg, root+"/") {
			var err error
			files, err = load(pkg)
			if err != nil {
				return err
			}
		}
		if len(files) == 0 {
			return fmt.Errorf("missing contract package %s", pkg)
		}
		for _, file := range slices.Sorted(maps.Keys(files)) {
			src, err := syntax.read(file, files[file])
			if err != nil {
				return err
			}
			if pkg == root {
				if src.library || src.Domain != p.Domain {
					return fmt.Errorf("%s: expected domain %s", file, p.Domain)
				}
			} else if !src.library || !ValidTypePackage(src.Domain) || src.Domain != path.Base(pkg) {
				return fmt.Errorf("%s: expected package %s (types only)", file, path.Base(pkg))
			}
			scope.files[file] = src
			for _, name := range slices.Sorted(maps.Keys(src.Types)) {
				if prev := scope.owners[name]; prev != "" {
					return fmt.Errorf("%s: duplicate type %s in %s", file, name, prev)
				}
				scope.owners[name] = file
				scope.types[name] = src.Types[name]
			}
			for _, alias := range slices.Sorted(maps.Keys(src.imports)) {
				dep := src.imports[alias]
				if dep == "time" {
					continue
				}
				if err := collect(dep); err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
			}
		}
		return nil
	}
	for _, pkg := range slices.Sorted(maps.Keys(sources)) {
		if err := collect(pkg); err != nil {
			return nil, nil, err
		}
	}
	if scopes[root] == nil {
		return nil, nil, fmt.Errorf("missing domain declarations")
	}
	return resolveScopes(scopes, root)
}
func resolveScopes(scopes map[string]*structScope, root string) (map[string]sourceFile, map[string]map[string]wire.Rule, error) {
	budget := 65536
	resolving := map[string]bool{}
	var expand func(string, string, map[string]wire.Rule, fieldDocs, int) (map[string]wire.Rule, fieldDocs, error)
	var resolve func(string, string, string, int) (map[string]wire.Rule, fieldDocs, error)
	resolve = func(pkg, file, name string, depth int) (map[string]wire.Rule, fieldDocs, error) {
		if alias, n, ok := strings.Cut(name, "."); ok {
			pkg = scopes[pkg].files[file].imports[alias]
			name = n
		}
		if scopes[pkg] == nil || scopes[pkg].owners[name] == "" {
			return nil, nil, fmt.Errorf("%s: unresolved type %s.%s", file, pkg, name)
		}
		key := pkg + "." + name
		if resolving[key] {
			return nil, nil, fmt.Errorf("%s: recursive type %s", file, key)
		}
		resolving[key] = true
		defer delete(resolving, key)
		owner := scopes[pkg].owners[name]
		return expand(pkg, owner, scopes[pkg].types[name], scopes[pkg].files[owner].docs[name], depth)
	}
	expand = func(pkg, file string, fields map[string]wire.Rule, source fieldDocs, depth int) (map[string]wire.Rule, fieldDocs, error) {
		if depth > 7 || budget < len(fields) {
			return nil, nil, fmt.Errorf("%s: contract type expansion limit", file)
		}
		budget -= len(fields)
		out := maps.Clone(fields)
		docs := maps.Clone(source)
		for _, key := range slices.Sorted(maps.Keys(out)) {
			r := out[key]
			doc := docs[key]
			dst := &r
			for dst.Items != nil {
				item := *dst.Items
				dst.Items = &item
				dst = &item
			}
			var err error
			if name, ok := strings.CutPrefix(dst.Format, "@"); ok {
				alias, t, _ := strings.Cut(name, ".")
				if scopes[pkg].files[file].imports[alias] == "time" && t == "Time" {
					dst.Format = "utc"
				} else {
					dst.Format = ""
					if !strings.Contains(name, ".") {
						dst.TypeName = name
					}
					dst.Fields, doc.fields, err = resolve(pkg, file, name, depth+1)
				}
			} else if dst.Fields != nil {
				dst.Fields, doc.fields, err = expand(pkg, file, dst.Fields, doc.fields, depth+1)
			}
			if err != nil {
				return nil, nil, err
			}
			if err = r.Check(); err != nil {
				return nil, nil, fmt.Errorf("%s: field %s: %w", file, key, err)
			}
			if len(doc.fields) > 0 {
				if docs == nil {
					docs = fieldDocs{}
				}
				docs[key] = doc
			}
			out[key] = r
		}
		return out, docs, nil
	}
	resolved := map[string]map[string]wire.Rule{}
	resolvedDocs := map[string]fieldDocs{}
	for _, pkg := range slices.Sorted(maps.Keys(scopes)) {
		for _, name := range slices.Sorted(maps.Keys(scopes[pkg].types)) {
			fields, docs, err := resolve(pkg, scopes[pkg].owners[name], name, 0)
			if err != nil {
				return nil, nil, err
			}
			if pkg == root {
				resolved[name], resolvedDocs[name] = fields, docs
			}
		}
	}
	for file, f := range scopes[root].files {
		for op, def := range f.Operations {
			for _, ref := range []*string{&def.Input, &def.Output} {
				if alias, name, ok := strings.Cut(*ref, "."); ok {
					fields, docs, err := resolve(root, file, *ref, 0)
					if err != nil {
						return nil, nil, err
					}
					*ref = f.imports[alias] + "." + name
					resolved[*ref], resolvedDocs[*ref] = fields, docs
				}
			}
			f.Operations[op] = def
		}
	}
	for file, src := range scopes[root].files {
		src.docs = resolvedDocs
		scopes[root].files[file] = src
	}
	return scopes[root].files, resolved, nil
}
