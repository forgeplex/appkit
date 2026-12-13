package acceptance

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/gen"
)

func TestCatalogExample(t *testing.T) {
	if testing.Short() {
		t.Skip("build independent modules")
	}
	w := newWorkspace(t)
	src := "../../examples/catalog/testdata"
	if err := gen.Contract(filepath.Join(src, "contract.yaml"), filepath.Join(w.contracts, "sample")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(w.reusable, "provider.go"), read(t, filepath.Join(src, "provider.go")))
	w.configureConsumers(t, "v0.1.0", "v0.1.0")
	for _, dir := range []string{w.contracts, w.reusable} {
		w.goOK(t, dir, nil, "build", "-mod=mod", "./...")
	}
	for i, dir := range w.consumers {
		write(t, filepath.Join(dir, "consumer_test.go"), read(t, filepath.Join(src, "consumer_test.go")))
		if i == 1 {
			if os.Getenv("TEST_DATABASE_URL") == "" {
				continue
			}
			write(t, filepath.Join(dir, "postgres_test.go"), read(t, filepath.Join(src, "postgres_test.go")))
		}
		deps := w.goOK(t, dir, nil, "list", "-mod=mod", "-deps", "-test", "./...")
		if bytes.Contains(deps, []byte("github.com/jackc/pgx/")) != (i == 1) {
			t.Fatal("unexpected driver selection")
		}
		start := time.Now()
		w.goOK(t, dir, nil, "test", "-mod=readonly", "-c", "-o", filepath.Join(t.TempDir(), "catalog.test"), ".")
		t.Logf("profile %d, deps=%d, warm build=%s", i, bytes.Count(deps, []byte("\n")), time.Since(start))
		t.Log(string(w.goOK(t, dir, nil, "test", "-count=1", "-mod=readonly", "-v", ".")))
	}
}
