package assembly

import (
	"bytes"
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

type MigrationOperation struct {
	Name, Permission, Input, Output, Implementation, PreviousPattern string
	Bind                                                             map[string]string
	Fields                                                           []string
}

type Migration struct {
	SourceReaders  []SourceReader      `json:"SourceReaders,omitempty"`
	HTTP           []HTTPMigrationSite `json:"HTTP,omitempty"`
	Module, Domain string
	Routes         []MigrationRoute
	Digest         string
	Operations     []MigrationOperation
	Changes        []workspace.PlannedChange
	AlreadyApplied bool
	Plan           workspace.Plan `json:"-"`
	source         []byte
}

// PlanDomainMigration accepts an explicit, reviewed contract. A legacy route
// alone does not identify an audience, a trusted principal or a grant.
func PlanDomainMigration(ctx context.Context, dir string, candidate []byte) (Migration, error) {
	var result Migration
	err := workspace.WithReadLock(ctx, dir, func() error {
		data, config, err := required(dir, declaration)
		if err != nil {
			return err
		}
		p, err := manifest.ParseV2(data)
		if err != nil {
			return err
		}
		if p.Kind != "domain" || p.Exposure != nil {
			return fmt.Errorf("%s: expected a domain without exposure, review HTTP targets separately", declaration)
		}
		if len(candidate) == 0 || len(candidate) > maxFile {
			return fmt.Errorf("empty or oversized candidate")
		}
		domain, err := gen.ParseDomain(p, map[string][]byte{"candidate.appkit": candidate})
		if err != nil {
			return err
		}
		if domain.LocalService {
			return fmt.Errorf("candidate.appkit: -migrate requires a host-bound interface, use -migrate-syntax to preserve local routes")
		}
		result.Module, result.Domain = p.Module, p.Domain
		result.source, err = gen.FormatDSL("candidate.appkit", candidate)
		if err != nil {
			return err
		}
		plan, err := prepare(dir, p, config, "", &result)
		if err != nil {
			return err
		}
		for _, c := range plan.Changes() {
			if c.Operation == workspace.OperationAssert {
				continue
			}
			if strings.HasPrefix(c.Path, "db/") || result.AlreadyApplied {
				return fmt.Errorf("%s: unrelated drift, verify the current generation first", c.Path)
			}
			result.Changes = append(result.Changes, c)
		}
		result.Digest = plan.Digest()
		result.Plan = plan
		return nil
	})
	if err != nil {
		return Migration{}, err
	}
	return result, nil
}

func (r *Migration) convert(dir string, old model, before map[string]workspace.File, changes *[]workspace.Change) (model, error) {
	path := "contract/" + old.Domain + ".appkit"
	if len(old.packages.domain) > 0 {
		if len(old.packages.domain) != 1 || !bytes.Equal(old.packages.domain[path], r.source) {
			return model{}, fmt.Errorf("%s: different DSL source already exists", path)
		}
		r.AlreadyApplied = true
		return old, nil
	}
	if len(old.Protocols) > 0 {
		return model{}, fmt.Errorf("%s: review protocol and RPC bindings separately", APIFile)
	}
	pkgs := old.packages
	pkgs.domain = map[string][]byte{path: r.source}
	next, err := resolveWithPackages(old.Project, nil, pkgs)
	if err != nil {
		return model{}, err
	}
	next.LoginRole = old.LoginRole
	if len(old.Operations) != len(next.Operations) {
		return model{}, fmt.Errorf("%s: operation set changed, check consumers before renaming or splitting", APIFile)
	}
	for i, op := range next.Operations {
		def := op.Declaration
		op.Declaration = nil
		if len(op.Rules) == 0 && old.Operations[i].Rules == nil {
			op.Rules = nil
		}
		// The previous HTTP path is checked against the host separately.
		op.Resource, op.Path = old.Operations[i].Resource, old.Operations[i].Path
		if !reflect.DeepEqual(old.Operations[i], op) {
			return model{}, fmt.Errorf("%s: %s differs from %s operation %s in order, fields, rules, permission or execution", def.Location, op.Name, APIFile, old.Operations[i].Name)
		}
		base := UseCase{Name: op.Name}.Base(old.Domain)
		for _, suffix := range []string{".go", "_test.go"} {
			name := base + suffix
			src, f, err := required(dir, name)
			if err != nil {
				return model{}, err
			}
			if suffix == ".go" && !hasAuthorizer(src, op.Name) {
				return model{}, fmt.Errorf("%s: provide and test Service.Authorize%s for object scope before migrating", name, op.Name)
			}
			before[name] = f
			*changes = append(*changes, workspace.Change{Path: name, Operation: workspace.OperationAssert})
		}
		r.Operations = append(r.Operations, MigrationOperation{Name: op.Name, Permission: op.Permission, Input: def.Input, Output: def.Output, Fields: op.Output, Implementation: base + ".go", PreviousPattern: op.Pattern(), Bind: op.Input})
	}
	if !maps.Equal(old.Permissions, next.Permissions) {
		return model{}, fmt.Errorf("%s: preserve exact permission catalog %v", path, slices.Sorted(maps.Keys(old.Permissions)))
	}
	if !maps.EqualFunc(old.SDK, next.SDK, bytes.Equal) {
		return model{}, fmt.Errorf("%s: SDK or OpenAPI changed, review consumers", path)
	}
	// Only switch sources from a clean baseline. The plan later binds the
	// generated files again, including any whose new bytes are unchanged.
	previous, err := old.renderFiles()
	if err != nil {
		return model{}, err
	}
	for _, file := range slices.Sorted(maps.Keys(previous)) {
		data, f, err := required(dir, file)
		if err != nil {
			return model{}, err
		}
		if !bytes.Equal(previous[file], data) {
			return model{}, fmt.Errorf("%s: restore generated baseline before migration", file)
		}
		before[file] = f
	}
	for i, c := range *changes {
		if c.Path == APIFile {
			(*changes)[i].Operation = workspace.OperationDelete
		}
	}
	before[path] = workspace.File{Path: path}
	*changes = append(*changes, workspace.Change{Path: path, Operation: workspace.OperationCreate, Mode: before[APIFile].Mode, Content: r.source})
	return next, nil
}

func hasAuthorizer(src []byte, name string) bool {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, parser.SkipObjectResolution)
	if err != nil {
		return false
	}
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Authorize"+name || fn.Recv == nil || len(fn.Recv.List) != 1 || fn.Body == nil {
			continue
		}
		recv := fn.Recv.List[0].Type
		if ptr, ok := recv.(*ast.StarExpr); ok {
			recv = ptr.X
		}
		if id, ok := recv.(*ast.Ident); ok && id.Name == "Service" {
			return true
		}
	}
	return false
}
