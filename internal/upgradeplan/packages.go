package upgradeplan

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"path"
	"slices"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gosource"
)

// PackageDiff compares Go source, not wire semantics or type compatibility.
type PackageDiff struct {
	Path    string   `json:"path"`
	Change  string   `json:"change_sha256,omitempty"`
	Status  string   `json:"status"`
	Added   []string `json:"methods_added,omitempty"`
	Removed []string `json:"methods_removed,omitempty"`
	Changed []string `json:"signatures_changed,omitempty"`
}

type sourcePackage struct {
	name      string
	raw, body map[string][32]byte
	methods   map[string]string
	services  map[string]bool
	unknown   bool
}

type inventory map[string]*sourcePackage

func (inv inventory) add(module, name string, data []byte) {
	ignored, conditional := gosource.Classify(path.Base(name), data)
	if ignored {
		return
	}
	pkg := path.Join(module, path.Dir(name))
	p := inv[pkg]
	if p == nil {
		p = &sourcePackage{raw: make(map[string][32]byte), body: make(map[string][32]byte), methods: make(map[string]string), services: make(map[string]bool)}
		inv[pkg] = p
	}
	p.raw[name] = sha256.Sum256(data)
	// Only ignore a real, path-bound ownership stamp. Edited or copied
	// headers remain visible even when the file body did not change.
	data = assembly.GeneratedBody("contract/"+name, data)
	p.body[name] = sha256.Sum256(data)
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, data, parser.SkipObjectResolution)
	if conditional || err != nil || p.name != "" && p.name != f.Name.Name {
		p.unknown = true
		return
	}
	p.name = f.Name.Name
	for _, decl := range f.Decls {
		d, ok := decl.(*ast.GenDecl)
		if !ok || d.Tok != token.TYPE {
			continue
		}
		for _, spec := range d.Specs {
			t := spec.(*ast.TypeSpec)
			if !ast.IsExported(t.Name.Name) {
				continue
			}
			iface, ok := t.Type.(*ast.InterfaceType)
			if !ok {
				switch t.Name.Name {
				case "Service", "ServiceV2", "StreamingServiceV2":
					p.unknown = true
				}
				continue
			}
			if p.services[t.Name.Name] || t.TypeParams != nil || t.Assign.IsValid() {
				p.unknown = true
				continue
			}
			p.services[t.Name.Name] = true
			for _, field := range iface.Methods.List {
				if len(field.Names) != 1 {
					p.unknown = true
					continue
				}
				if !field.Names[0].IsExported() {
					continue
				}
				key := t.Name.Name + "." + field.Names[0].Name
				var sig bytes.Buffer
				if format.Node(&sig, fset, field.Type) != nil || p.methods[key] != "" {
					p.unknown = true
					continue
				}
				p.methods[key] = sig.String()
			}
		}
	}
}

func compare(old, next inventory) []PackageDiff {
	names := maps.Clone(old)
	maps.Copy(names, next)
	var diffs []PackageDiff
	for _, key := range slices.Sorted(maps.Keys(names)) {
		a, b := old[key], next[key]
		diff := PackageDiff{Path: key}
		switch {
		case a != nil && a.unknown || b != nil && b.unknown:
			diff.Status = "unverified"
		case a == nil:
			diff.Status = "added"
		case b == nil:
			diff.Status = "removed"
		case maps.Equal(a.raw, b.raw):
			diff.Status = "same"
		case maps.Equal(a.body, b.body):
			diff.Status = "ownership_only"
		default:
			diff.Status = "go_changed"
		}
		if diff.Status != "same" && diff.Status != "ownership_only" {
			// A second edit to the same method (or to a DTO) can leave
			// the same status and method names. Compare both Go bodies.
			diff.Change = goDigest(a, b)
		}
		if diff.Status != "unverified" {
			if a == nil {
				a = &sourcePackage{}
			}
			if b == nil {
				b = &sourcePackage{}
			}
			for _, m := range slices.Sorted(maps.Keys(a.methods)) {
				if s, ok := b.methods[m]; !ok {
					diff.Removed = append(diff.Removed, m)
				} else if s != a.methods[m] {
					diff.Changed = append(diff.Changed, m)
				}
			}
			for _, m := range slices.Sorted(maps.Keys(b.methods)) {
				if _, ok := a.methods[m]; !ok {
					diff.Added = append(diff.Added, m)
				}
			}
		}
		diffs = append(diffs, diff)
	}
	return diffs
}

// goDigest binds package paths and normalized Go bodies. The separator
// distinguishes an empty side of a comparison from the other side.
func goDigest(pkgs ...*sourcePackage) string {
	h := sha256.New()
	for _, pkg := range pkgs {
		if pkg != nil {
			for _, name := range slices.Sorted(maps.Keys(pkg.body)) {
				fmt.Fprintf(h, "%q%x", name, pkg.body[name])
			}
		}
		h.Write([]byte{0})
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (inv inventory) digest() string {
	var pkgs []*sourcePackage
	for _, name := range slices.Sorted(maps.Keys(inv)) {
		pkgs = append(pkgs, inv[name])
	}
	return goDigest(pkgs...)
}
