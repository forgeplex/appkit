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
