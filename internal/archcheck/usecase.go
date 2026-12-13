package archcheck

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/workspace"
)

// checkUseCases checks source ownership and the presence of a nonempty test.
// The ordinary compiler and test runner still own typing and behavior.
func checkUseCases(dir, domain string, ops []assembly.UseCase) []Violation {
	if domain == "" {
		return nil
	}
	var findings []Violation
	expected := map[string]bool{}

	for _, op := range ops {
		base := op.Base(domain)
		impl := op.Name
		if op.Write {
			impl = strings.ToLower(impl[:1]) + impl[1:]
		}
		for _, test := range []bool{false, true} {
			file, name := base+".go", impl
			if test {
				file, name = base+"_test.go", "Test"+op.Name
			}
			expected[file] = true
			data, state, err := workspace.ReadFile(dir, file, workspace.MaxPlanContentBytes)
			if err != nil || !state.Exists {
				reason := fmt.Sprintf("%s 必须在独立文件 %s 中实现", name, file)
				if err != nil {
					reason = err.Error()
				}
				findings = append(findings, Violation{File: file, Line: 1, Msg: reason})
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, filepath.Base(file), data, parser.ParseComments|parser.SkipObjectResolution)
			if err != nil {
				findings = append(findings, parseErrViolation(file, err))
				continue
			}
			if hasStarterLiteral(f, op.Name) {
				findings = append(findings, Violation{File: file, Line: 1, Msg: "请完成 " + op.Name + " 的业务实现、授权和测试，移除脚手架占位"})
				continue
			}
			valid := false
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Name.Name != name || fn.Body == nil || len(fn.Body.List) == 0 {
					continue
				}
				if test {
					valid = hasAssertion(fn)
				} else if op.Write {
					valid = fn.Recv == nil
				} else if fn.Recv != nil && len(fn.Recv.List) == 1 {
					star, ok := fn.Recv.List[0].Type.(*ast.StarExpr)
					if ok {
						typ, ok := star.X.(*ast.Ident)
						valid = ok && typ.Name == "Service"
					}
				}
				if valid {
					break
				}
			}
			if !valid {
				msg := "缺少非空实现 " + name
				if test {
					msg = "需要 " + name + "(*testing.T) 及失败断言，不能使用空测试占位"
				}
				findings = append(findings, Violation{File: file, Line: 1, Msg: msg})
			}
		}
	}
	root := "internal/" + domain
	entries, err := os.ReadDir(filepath.Join(dir, root))
	if err != nil && !os.IsNotExist(err) {
		findings = append(findings, Violation{File: root, Line: 1, Msg: err.Error()})
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && strings.HasPrefix(name, "usecase_") && strings.HasSuffix(name, ".go") && !expected[root+"/"+name] {
			findings = append(findings, Violation{File: root + "/" + name, Line: 1, Msg: "声明中没有对应操作，请核对已删除或改名的业务文件"})
		}
	}
	return findings
}

func hasAssertion(fn *ast.FuncDecl) bool {
	if fn.Recv != nil || fn.Type.Params.NumFields() != 1 || fn.Type.Results != nil {
		return false
	}
	param := fn.Type.Params.List[0]
	ptr, ok := param.Type.(*ast.StarExpr)
	if !ok || len(param.Names) != 1 {
		return false
	}
	typ, ok := ptr.X.(*ast.SelectorExpr)
	if !ok || typ.Sel.Name != "T" {
		return false
	}
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := sel.X.(*ast.Ident)
		if !ok || id.Name != param.Names[0].Name {
			return true
		}
		switch sel.Sel.Name {
		case "Error", "Errorf", "Fatal", "Fatalf", "Fail", "FailNow":
			found = true
		}
		return true
	})
	return found
}

func hasStarterLiteral(f *ast.File, name string) bool {
	var found bool
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if ok && lit.Kind == token.STRING {
			value, _ := strconv.Unquote(lit.Value)
			if value == "implement "+name || value == "implement "+name+" authorization" || value == "replace with a business assertion" {
				found = true
			}
		}
		return !found
	})
	return found
}
