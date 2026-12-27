package archcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	yaml "go.yaml.in/yaml/v3"
)

const sourceLineLimit = 400
const conformRule = "contract-conform"

// checkDomainSources is deliberately source-only: it checks for a wired smoke
// test, not whether the test is comprehensive, runs on this platform, or covers
// every registration. The ordinary test suite still owns behavioural evidence.
func checkDomainSources(dir string, cfg *Config, business *businessSources, localTransport bool) (violations, advice []Violation, err error) {
	// 只有存在第二种部署形态（可生成传输的契约）时，「两种形态语义一致」
	// 才验得出来：contract.yaml 的 mode: inprocess 只生成进程内 wrapper，
	// 没有 remote 绑定可对照。没有可对照的形态就不要求 Conform，
	// 也不许用两个相同绑定凑数。
	requiresConform := localTransport || hasTransportContract(dir, cfg.Project)
	var firstProvider *Violation
	hasConform := false
	fset := business.fset
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			if path != dir {
				switch d.Name() {
				case "vendor", "testdata":
					return filepath.SkipDir
				}
				if strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				// Do not attribute tests in a nested Go module to the owning domain.
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		rel, e := filepath.Rel(dir, path)
		if e != nil {
			return e
		}
		rel = filepath.ToSlash(rel)
		f, e := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if e != nil {
			if underDir(rel, "internal/"+cfg.Domain) && !strings.HasSuffix(rel, "_test.go") {
				business.unreadable = append(business.unreadable, rel)
			}
			return nil
		} // syntax/compile errors are reported by Go
		if ast.IsGenerated(f) && !(cfg.Project != nil && rel == "internal/module/module.go") {
			return nil
		}
		if strings.HasSuffix(d.Name(), "_test.go") {
			hasConform = hasConform || hasConformTest(f)
			return nil
		}
		if inDomain := underDir(rel, "internal/"+cfg.Domain); inDomain || business.hostFiles != nil {
			business.add(rel, f, inDomain)
		}
		if underDir(rel, "internal/"+cfg.Domain) || underDir(rel, "internal/http") {
			if n := fset.File(f.FileStart).LineCount(); n > sourceLineLimit {
				advice = append(advice, Violation{File: rel, Msg: fmt.Sprintf("[file-size] %d 行（建议 ≤ %d）；考虑按功能拆分，不要求机械拆文件", n, sourceLineLimit)})
			}
		}
		alias := importAlias(f, "github.com/forgeplex/appkit", "appkit")
		if alias == "" {
			return nil
		}
		ignores := conformIgnores(fset, f, rel, &violations)
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if ok && (qualifies(c.Fun, alias, "ProvideContract") || qualifies(c.Fun, alias, "ProvideContractNamed")) {
				line := fset.PositionFor(c.Pos(), false).Line
				if requiresConform && firstProvider == nil && !ignores[line] && !ignores[line-1] {
					firstProvider = &Violation{File: rel, Line: line, Msg: "[contract-conform] 本域注册了契约但没有调用 apptest.Conform 或 apptest.ConformWithMeta 的 Test：用同一组断言测试进程内与 HTTP 绑定；确需例外请加 //appkit:ignore contract-conform -- <理由>"}
				}
			}
			return true
		})
		return nil
	})
	if err == nil && !hasConform && firstProvider != nil {
		violations = append(violations, *firstProvider)
	}
	return violations, advice, err
}

// hasTransportContract 报告本域是否至少有一份可生成传输的契约声明。
// 找不到任何 contract.yaml 时返回 true：证明不了「只有进程内形态」，
// 就按需要 Conform 处理，避免规则被静默绕过。
func hasTransportContract(dir string, project *manifest.Project) bool {
	root := filepath.Join(dir, "contract")
	if _, err := os.Stat(root); err != nil {
		return true
	}
	requires, found := false, false
	// Only generated local Service declarations can prove the absence of a
	// remote counterpart. A dependency outside this tree cannot supply proof.
	pending := map[string]bool{}
	if project != nil {
		for _, pkg := range project.Packages {
			for _, provider := range pkg.Provides {
				if provider.Type != "Service" || !strings.HasPrefix(pkg.Path, project.Module+"/contract/") {
					return true
				}
				pending[pkg.Path] = true
			}
		}
		if len(pending) == 0 {
			return true
		}
	}
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if d.Name() != "contract.yaml" {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			requires = true
			return nil
		}
		// A protocol-only HTTP manifest supplies no second RPC binding.
		// Require a separate local declaration before waiving conformance.
		if project != nil && path == filepath.Join(dir, assembly.APIFile) {
			ops, protocols, _, err := gen.ParseOperations(project, data)
			if err != nil || len(ops) != 0 || len(protocols) == 0 {
				requires = true
			}
			return nil
		}
		found = true
		var decl struct {
			Mode string `yaml:"mode"`
		}
		if yaml.Unmarshal(data, &decl) != nil || decl.Mode != "inprocess" {
			requires = true
		} else if project != nil {
			rel, err := filepath.Rel(dir, filepath.Dir(path))
			if err != nil {
				return err
			}
			pkg := project.Module + "/" + filepath.ToSlash(rel)
			if pending[pkg] {
				if _, err := gen.RenderContractSource(path, data); err != nil {
					return err
				}
				delete(pending, pkg)
			}
		}
		return nil
	})
	if walkErr != nil || !found || len(pending) != 0 {
		return true
	}
	return requires
}

func importAlias(f *ast.File, path, defaultName string) string {
	for _, imp := range f.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == path {
			if imp.Name == nil {
				return defaultName
			}
			if imp.Name.Name != "_" {
				return imp.Name.Name
			}
		}
	}
	return ""
}

func qualifies(expr ast.Expr, alias, name string) bool {
	switch x := ast.Unparen(expr).(type) {
	case *ast.IndexExpr:
		return qualifies(x.X, alias, name)
	case *ast.IndexListExpr:
		return qualifies(x.X, alias, name)
	case *ast.Ident:
		return alias == "." && x.Name == name && x.Obj == nil
	case *ast.SelectorExpr:
		id, ok := x.X.(*ast.Ident)
		// The parser resolves same-file locals; an imported package name has no Obj.
		return ok && id.Name == alias && id.Obj == nil && x.Sel.Name == name
	}
	return false
}

func hasConformTest(f *ast.File) bool {
	alias := importAlias(f, "github.com/forgeplex/appkit/apptest", "apptest")
	testing := importAlias(f, "testing", "testing")
	if alias == "" || testing == "" {
		return false
	}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Body == nil || fn.Type.Results != nil || fn.Type.TypeParams != nil || len(fn.Type.Params.List) != 1 {
			continue
		}
		name, ok := strings.CutPrefix(fn.Name.Name, "Test")
		next, _ := utf8.DecodeRuneInString(name)
		p := fn.Type.Params.List[0]
		ptr, isPtr := p.Type.(*ast.StarExpr)
		if !ok || unicode.IsLower(next) || !isPtr || len(p.Names) > 1 || !qualifies(ptr.X, testing, "T") {
			continue
		}
		found := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && (qualifies(c.Fun, alias, "Conform") || qualifies(c.Fun, alias, "ConformWithMeta")) {
				found = true
			}
			return !found
		})
		if found {
			return true
		}
	}
	return false
}

func conformIgnores(fset *token.FileSet, f *ast.File, rel string, issues *[]Violation) map[int]bool {
	lines := map[int]bool{}
	for _, group := range f.Comments {
		for _, c := range group.List {
			text, ok := strings.CutPrefix(c.Text, "//")
			if !ok {
				continue
			}
			text, ok = strings.CutPrefix(strings.TrimSpace(text), "appkit:ignore ")
			if !ok {
				continue
			}
			names, reason, _ := strings.Cut(text, "--")
			for name := range strings.SplitSeq(names, ",") {
				if strings.TrimSpace(name) != conformRule {
					continue
				}
				line := fset.PositionFor(c.Pos(), false).Line
				if strings.TrimSpace(reason) == "" {
					*issues = append(*issues, Violation{File: rel, Line: line, Msg: "[contract-conform] 豁免必须写明理由：//appkit:ignore contract-conform -- <理由>"})
				} else {
					lines[line] = true
				}
				break
			}
		}
	}
	return lines
}
