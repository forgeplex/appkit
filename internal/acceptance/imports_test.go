package acceptance

import (
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contracttest"
)

func TestSharedTypesSurviveTidy(t *testing.T) {
	w := newWorkspace(t)
	publisher := w.newProject(t, "stock", false, true, true)
	library := filepath.Join(publisher, "contract", "shared")
	const types = `syntax="v2" package shared type Item struct { Title string }`
	write(t, filepath.Join(library, "types.appkit"), []byte(types))
	write(t, filepath.Join(publisher, "contract", "stock.appkit"), []byte(`syntax="v2" domain stock
 permission read "Read"
 type Key struct { ID string }
 type Result struct { Title string }
 type Service interface { @query @permission(read) GetItem(Key) (Result,error) }`))
	if err := assembly.Generate(t.Context(), publisher, false); err != nil {
		t.Fatal(err)
	}
	d := w.newProject(t, "catalog", false, true, true)
	cf := filepath.Join(d, ".appkit.yml")
	write(t, cf, []byte(strings.NewReplacer("contracts: \"\"", "contracts: example.org/sample-contracts", "packages: []", "packages: [{path: example.org/sample-contracts/shared}]").Replace(string(read(t, cf)))))
	write(t, filepath.Join(d, "contract/catalog.appkit"), []byte(`syntax="v2"
domain catalog
import "example.org/sample-contracts/shared"
permission read "Read"
type Key struct { ID string }
type Service interface { @query @permission(read) GetItem(Key) (shared.Item,error) }`))
	const mod = "example.org/sample-contracts"
	proxy := contracttest.Pin(t, d, mod, "v1.0.0", map[string]string{"shared/types.appkit": types, "shared/appkit_types.gen.go": string(read(t, filepath.Join(library, "appkit_types.gen.go")))})
	w.goOK(t, d, nil, "mod", "edit", "-require="+mod+"@v1.0.0")
	if err := assembly.Generate(t.Context(), d, false); err != nil {
		t.Fatal(err)
	}
	local := strings.TrimSpace(string(w.goOK(t, d, nil, "env", "GOMODCACHE")))
	proxy += "," + (&url.URL{Scheme: "file", Path: filepath.Join(local, "cache", "download")}).String()
	env := []string{"GOPROXY=" + proxy, "GOMODCACHE=" + t.TempDir(), "GOFLAGS=-modcacherw"}
	w.goOK(t, d, env, "mod", "tidy")
	w.goOK(t, d, env, "mod", "tidy", "-diff")
	if err := assembly.Generate(t.Context(), d, true); err != nil {
		t.Fatal(err)
	}
}
