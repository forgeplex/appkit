package assembly

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/forgeplex/appkit/internal/manifest"
)

func write(t *testing.T, dir, name string, data []byte) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local", "GOVCS=*:off")
	b, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %v: %v\n%s", args, err, b)
	}
	return string(b)
}

func TestGeneratedExecutableResources(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, db := range []bool{false, true} {
		t.Run(fmt.Sprintf("postgres=%v", db), func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo)))
			modules := []manifest.Module{{Path: "example.org/shop/sample", Postgres: db}}
			output, err := Render(&manifest.Project{Kind: "system", System: "shop", Modules: modules}, nil)
			source := output["cmd/shop/main.go"]
			if err != nil {
				t.Fatal(err)
			}
			write(t, dir, "main.go", source)
			fields, imports, check := "", "", ""
			if db {
				fields = "Pool *pgxpool.Pool; Bus outbox.Bus"
				imports = "\"github.com/jackc/pgx/v5/pgxpool\";\"github.com/forgeplex/appkit/outbox\";"
				check = "if o.Pool==nil||o.Bus==nil{panic(\"missing capabilities\")}"
			}
			write(t, dir, "sample/module.go", []byte(fmt.Sprintf(`package sample
 import ("log/slog"; "net/http";%s"github.com/forgeplex/appkit")
 type Options struct {Log *slog.Logger;%s}
 func Module(o Options) appkit.Module{
  %s
  return appkit.ModuleFunc("sample",func(r *appkit.Registry)error{
   r.MountPublic("GET /sample/ping",http.HandlerFunc(func(w http.ResponseWriter,r *http.Request){w.WriteHeader(204)}))
   return nil
  })
 }`, imports, fields, check)))
			run(t, dir, "mod", "tidy")
			deps := run(t, dir, "list", "-mod=readonly", "-deps", ".")
			for _, d := range []string{"github.com/jackc/pgx", "github.com/forgeplex/appkit/outbox"} {
				if strings.Contains(deps, d) != db {
					t.Fatalf("postgres=%v, unexpected presence of %s", db, d)
				}
			}
			for _, d := range []string{"/appkit/internal/cli", "/appkit/internal/scaffold", "/appkit/internal/gen", "golang.org/x/tools/", "/appkit/lint/", "/appkit/cache/redis", "github.com/redis/"} {
				if strings.Contains(deps, d) {
					t.Fatal("development or unselected package", d)
				}
			}
			run(t, dir, "build", "-mod=readonly", "-o", "shop", ".")
			args := []string{}
			want := 204
			path := "/sample/ping"
			dsn := "unused-invalid"
			if db {
				dsn = os.Getenv("TEST_DATABASE_URL")
				if dsn == "" {
					args = append(args, "-minimal")
					path = "/healthz"
					want = 200
				}
			}
			serveBinary(t, dir, "shop", args, dsn, path, want)
		})
	}
}

func serveBinary(t *testing.T, dir, bin string, args []string, dsn, path string, want int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "config/dev.yaml", []byte("addr: "+addr+"\nenv: dev\nsecurity:\n  mode: disabled\n"))
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(dir, bin), args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), strings.ToUpper(bin)+"_DATABASE__URL="+dsn)
	var logs strings.Builder
	cmd.Stdout, cmd.Stderr = &logs, &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	client := http.Client{Timeout: time.Second}
	for {
		select {
		case err := <-done:
			t.Fatalf("server exited: %v\n%s", err, logs.String())
		case <-time.After(30 * time.Millisecond):
		}
		resp, err := client.Get("http://" + addr + path)
		if err != nil {
			continue
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil || resp.StatusCode != want {
			t.Fatalf("status=%d want=%d, shutdown=%v\n%s", resp.StatusCode, want, err, logs.String())
		}
		break
	}
}

// A generated single-entry host must not require its database operations in
// the explicit development probe process. Full startup still rejects omissions.
func TestGeneratedMinimalExposure(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module example.org/shop\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", repo)))
	output, err := Render(&manifest.Project{Kind: "system", System: "shop",
		Modules:  []manifest.Module{{Path: "example.org/shop/sample", Postgres: true}},
		Exposure: map[string]manifest.HTTPExposure{"sample.ReadItem": {Audience: "user"}, "sample.CreateItem": {Audience: "api", Provider: "gateway", Scheme: "signed", Policy: "write"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output["cmd/shop/main.go"]), `Provider: "gateway"`) {
		t.Fatal("generated system lost provider")
	}
	write(t, dir, "main.go", output["cmd/shop/main.go"])
	write(t, dir, "sample/module.go", []byte(`package sample
 import ("log/slog";"github.com/jackc/pgx/v5/pgxpool";"github.com/forgeplex/appkit/outbox";"github.com/forgeplex/appkit")
 type Options struct{Log *slog.Logger;Pool *pgxpool.Pool;Bus outbox.Bus}
 func Module(Options)appkit.Module{panic("minimal opened the data plane")}
`))
	write(t, dir, "main_test.go", []byte(`package main
 import ("testing";"strings";"github.com/jackc/pgx/v5/pgxpool";"github.com/forgeplex/appkit";"github.com/forgeplex/appkit/bootstrap")
 func TestRequiresBinding(t *testing.T){
  opts:=options()
  full:=opts.AppOptions(bootstrap.Deps{Pool:&pgxpool.Pool{}})
  app:=appkit.New(nil,append(full,appkit.Security(appkit.SecurityMixed))...)
  if err:=app.BuildHandlers(t.Context());err==nil||!strings.Contains(err.Error(),"unbound HTTP operation"){t.Fatal(err)}
 }
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "test", "-count=1", "-mod=readonly", ".")
	run(t, dir, "build", "-mod=readonly", "-o", "shop", ".")
	serveBinary(t, dir, "shop", []string{"-minimal"}, "unused-invalid", "/healthz", 200)
	serveBinary(t, dir, "shop", []string{"-minimal"}, "unused-invalid", "/sample/items/1", 404)
}

func TestGeneratedDomainMinimalProbe(t *testing.T) {
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	p, err := manifest.ParseV2([]byte(project))
	if err != nil {
		t.Fatal(err)
	}
	files, err := Render(p, []byte(empty))
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "go.mod", []byte(fmt.Sprintf("module %s\n\ngo 1.27.4\n\nrequire github.com/forgeplex/appkit v0.0.0\nreplace github.com/forgeplex/appkit => %q\n", p.Module, repo)))
	write(t, dir, "cmd/catalogd/main.go", files["cmd/catalogd/main.go"])
	write(t, dir, "catalog.go", []byte(`package catalog
 import ("log/slog";"github.com/jackc/pgx/v5/pgxpool";"github.com/forgeplex/appkit/outbox";"github.com/forgeplex/appkit")
 type Options struct{Log *slog.Logger;Pool *pgxpool.Pool;Bus outbox.Bus}
 func Module(Options)appkit.Module{panic("minimal opened the data plane")}
`))
	run(t, dir, "mod", "tidy")
	run(t, dir, "build", "-mod=readonly", "-o", "catalogd", "./cmd/catalogd")
	serveBinary(t, dir, "catalogd", []string{"-minimal"}, "unused-invalid", "/catalog/ping", http.StatusNoContent)
}
