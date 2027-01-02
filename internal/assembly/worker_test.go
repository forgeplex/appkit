package assembly

import (
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/manifest"
)

const workerProject = `version: 2
kind: domain
domain: ledger
module: github.com/exampleorg/ledger
builtinPackages: true
packages:
- path: github.com/exampleorg/ledger/contract/events
  worker:
    name: accrual
    inputs:
    - {field: Policy, path: github.com/exampleorg/settings/contract/policy, type: Provider}
- path: github.com/exampleorg/settings/contract/policy
`

func TestWorkerBinding(t *testing.T) {
	for _, pg := range []bool{false, true} {
		p, err := manifest.ParseV2([]byte(workerProject))
		if err != nil {
			t.Fatal(err)
		}
		p.Postgres = pg
		files, err := Render(p, []byte(empty))
		if err != nil {
			t.Fatal(err)
		}
		text := string(files["builtin/accrual/binding.gen.go"])
		args := "opts.Log, opts.Policy"
		if pg {
			args = "opts.Pool, " + args
		}
		for _, want := range []string{"package accrual", "github.com/exampleorg/ledger/internal/module/accrual", "Policy dep0.Provider", "func Bind(opts Options) api.Service", "api.WrapService(wiring.New(" + args + "), 0)"} {
			if !strings.Contains(text, want) {
				t.Fatalf("missing %s in %s", want, text)
			}
		}
	}
}
func TestRejectInvalidWorker(t *testing.T) {
	for _, change := range [][2]string{
		{"builtinPackages: true", "builtinPackages: false"},
		{"name: accrual", "name: ../foo"},
		{"name: accrual", "name: func"},
		{"name: accrual", "name: main"},
		{"ledger/contract/events", "other/contract/events"},
		{"field: Policy", "field: policy"},
		{"field: Policy", "field: Pool"},
		{"type: Provider", "type: 'Provider; panic()'"},
		{"path: github.com/exampleorg/settings/contract/policy,", "path: github.com/exampleorg/settings/contract/missing,"},
		{"- path: github.com/exampleorg/settings/contract/policy", "- path: github.com/exampleorg/ledger/contract/refund\n  worker: {name: accrual}\n- path: github.com/exampleorg/settings/contract/policy"},
	} {
		if _, err := manifest.ParseV2([]byte(strings.Replace(workerProject, change[0], change[1], 1))); err == nil {
			t.Errorf("accepted %v", change)
		}
	}
}

func TestWorkerNeedsPublishedService(t *testing.T) {
	p, err := manifest.ParseV2([]byte(workerProject))
	if err != nil {
		t.Fatal(err)
	}
	d := t.TempDir()
	const source = "contract/events/contract.yaml"
	for _, doc := range []string{"", "version: 1\npackage: events\nevents:\n  - {name: Pinged, topic: greet.pinged, fields: [{name: id, type: string}]}\n"} {
		if doc != "" {
			write(t, d, source, []byte(doc))
		}
		if _, err := publishedPackages(d, p); err == nil || !strings.Contains(err.Error(), "WrapService") {
			t.Fatalf("missing worker service: %v", err)
		}
	}
	write(t, d, source, []byte(strings.Replace(published, "fixturev2", "events", 1)))
	if _, err := publishedPackages(d, p); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerCommandWrites(t *testing.T) {
	p, err := manifest.ParseV2([]byte(project + `builtinPackages: true
packages:
- path: example.org/catalog/contract/alerts
  worker: {name: alerts, writes: true}
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Render(p, []byte(empty)); err == nil {
		t.Fatal("worker accepted without command")
	}
	for _, tenant := range []bool{false, true} {
		p.Tenant = tenant
		p.WriteCodec = tenant
		files, err := Render(p, []byte(ops+writeOp+typedRoutes))
		if err != nil {
			t.Fatal(err)
		}
		src := string(files["internal/module/alerts/writes.gen.go"])
		want := "postgres.BindWrites(svc, pgtx.New(pool))"
		if tenant {
			want = "postgres.BindWrites(svc, pgtx.NewTenant(pool), codec)"
		}
		if !strings.Contains(src, want) {
			t.Fatalf("want %s in %s", want, src)
		}
	}
}

func TestWorkerGenerateAndCheck(t *testing.T) {
	d := t.TempDir()
	write(t, d, declaration, []byte(project+`builtinPackages: true
packages:
- path: example.org/catalog/contract/alerts
  worker: {name: alerts, writes: true}
`))
	write(t, d, APIFile, []byte(ops+writeOp+typedRoutes))
	const src = "contract/alerts/contract.yaml"
	write(t, d, src, []byte("version: 1\npackage: alerts\nevents:\n  - {name: Pinged, topic: greet.pinged, fields: [{name: id, type: string}]}\n"))
	if err := Generate(t.Context(), d, false); err == nil || !strings.Contains(err.Error(), "WrapService") {
		t.Fatalf("events only: %v", err)
	}
	write(t, d, src, []byte(strings.Replace(published, "fixturev2", "alerts", 1)))
	const ctor = "internal/module/alerts/worker.go"
	write(t, d, ctor, []byte(`package alerts
import (
"log/slog"
"example.org/catalog/internal/catalog"
"example.org/catalog/contract/alerts"
"github.com/jackc/pgx/v5/pgxpool"
)
func New(pool *pgxpool.Pool,_ *slog.Logger)alerts.Service{
 svc:=new(catalog.Service)
 bindWorkerWrites(svc,pool)
 return nil
}
`))
	for _, check := range []bool{false, true} {
		if err := Generate(t.Context(), d, check); err != nil {
			t.Fatalf("check=%v: %v", check, err)
		}
	}
	write(t, d, ctor, []byte("package alerts\nimport \"example.org/catalog/internal/postgres\"\nfunc New(){postgres.BindWrites(svc,pool)}"))
	if err := Generate(t.Context(), d, true); err == nil || !strings.Contains(err.Error(), "BindWrites") {
		t.Fatalf("unmanaged writes: %v", err)
	}
}
