package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

func TestPlainDomainRouteRegistration(t *testing.T) {
	// A structural interface can receive the real registry or ServeMux without
	// mentioning either package. A method value still registers the same route.
	m := model{Project: &manifest.Project{Kind: "domain", Domain: "catalog", Module: "example.org/catalog"}}
	for _, name := range []string{"MountAuthenticated", "MountAuthScheme", "MountInternalService", "Handle", "HandleFunc", "MountOperation", "MountPermission", "MountPublic", "Mount"} {
		t.Run(name, func(t *testing.T) {
			extra := 0
			switch name {
			case "MountOperation", "MountAuthScheme":
				extra = 2
			case "MountPermission":
				extra = 1
			}
			src := `package catalog
func bind[T any](r interface{ ` + name + `(string,` + strings.Repeat("string,", extra) + ` T) }, handler T) {
 register:=r.` + name + `
 register("GET /other",` + strings.Repeat(`"value",`, extra) + `handler)
}`
			problems := inspectSource(m, "internal/catalog/register.go", []byte(src))
			if len(problems) != 1 || problems[0].Line != 3 || !strings.Contains(problems[0].Message, name) {
				t.Fatalf("%s: %+v", name, problems)
			}
		})
	}
}

func TestSystemMountOwnership(t *testing.T) {
	dir := systemFixture(t)
	const file = "internal/web/routes.go"
	for _, test := range []struct {
		code    string
		allowed bool
	}{
		{`func register(){r.MountPublic("GET /redacted",handler)}`, false},
		{`func register(){r.Surface("edge").MountAuthScheme(pattern,"signed","notice",handler)}`, false},
		{`func register(){(r.MountPermission)(pattern,access,handler)}`, false},
		{`func register(){register:=r.MountAuthenticated; register(pattern,handler)}`, false},
		{`func register(){register:=(*Registry).MountAuthenticated; register(r,pattern,handler)}`, false},
		{`func (m Wrapper) MountPermission(path, perm string, h Handler){m.Routes.MountPermission(path,"redacted",h)}`, false},
		{`func (m Wrapper) MountAuthenticated(path string, h Handler){m.Routes.MountAuthenticated("/redacted",h)}`, false},
		{`func (m Wrapper) MountPermission(path, code string, h Handler){m.Routes.MountPermission(code,path,h)}`, false},
		{`func (m Wrapper) MountAuthenticated(path string, h Handler){path="/redacted";m.Routes.MountAuthenticated(path,h)}`, false},
		{`func (m Wrapper) MountPublic(path string, h Handler){m.Routes.MountPublic(path,m.Other)}`, false},
		{`func (m Wrapper) MountPublic(path string, h Handler){m.Routes.MountPublic(path,h)}`, false},
		{`func (m Wrapper) MountPermission(path, code string, h Handler){m.Routes.MountPermission(path,code,m.Wrap(path,h))}`, false},
		{`func (m Wrapper) MountAuthenticated(path string, h Handler){m.Routes.MountAuthenticated(path,m.Wrap(path,h))}`, false},
		{`func (m Wrapper) MountAuthScheme(path, scheme, policy string, h Handler){m.Routes.MountAuthScheme(path,scheme,policy,h)}`, false},
		{`func standalone(){mux.HandleFunc("/health",h)}`, true},
	} {
		code := "//go:build special\n\npackage web\n//line spoof.go:824\n" + test.code + "\n"
		write(t, dir, file, []byte(code))
		issues := driftIssues(t, dir)
		if test.allowed {
			if len(issues) != 0 {
				t.Errorf("%s: unexpected issue %+v", test.code, issues)
			}
		} else if issue := issues[file]; len(issues) != 1 || issue.Line != 5 || issue.Kind != "rule" || !strings.Contains(issue.Message, systemMountFix) || strings.Contains(issue.Message, "redacted") {
			t.Errorf("%s: missing source or guidance %+v", test.code, issues)
		}
		if got, _, err := required(dir, file); err != nil || string(got) != code {
			t.Fatal("check changed source", err)
		}
	}
}
