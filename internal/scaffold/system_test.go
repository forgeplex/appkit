package scaffold

import (
	"path/filepath"
	"strings"
	"testing"
)

// systemWantFiles 是组合仓库骨架的完整文件集（name=psp）。
var systemWantFiles = []string{
	".appkit.yml",
	".gitignore",
	"Makefile",
	"README.md",
	"AGENTS.md",
	"CLAUDE.md",
	"go.mod",
	"cmd/psp/main.go",
	"config/dev.yaml",
	"config/prod.yaml",
	"deploy/README.md",
}

func TestSystemScaffold(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "psp")
	if err := System(Options{Name: "psp", Dir: dir, AppkitVersion: "(devel)"}, nil); err != nil {
		t.Fatalf("System: %v", err)
	}

	assertFileSet(t, dir, systemWantFiles)
	mustContain(t, "Makefile", readFile(t, dir, "Makefile"), "add: check-tool-version", "cd contract &&")
	mustContain(t, "AGENTS.md", readFile(t, dir, "AGENTS.md"), "action: read", "internal/psp/", "@middleware", "httpserver.Admission")
	assertRendered(t, dir)
	assertGoParses(t, dir)
	assertGofmt(t, dir)

	t.Run("appkit.yml 组合仓库标记", func(t *testing.T) {
		yml := readFile(t, dir, ".appkit.yml")
		mustContain(t, ".appkit.yml", yml,
			"version: 2",
			"kind: system",
			"system: psp", "modules: []",
			"module: github.com/forgeplex/psp",
		)
	})

	t.Run("main.go 只生成已选能力", func(t *testing.T) {
		main := readFile(t, dir, "cmd/psp/main.go")
		mustContain(t, "cmd/psp/main.go", main, `entry.Main(entry.HTTP("psp"`, "appkit.Module")
		for _, unused := range []string{"bootstrap.Postgres", "appkit.Remote", "NewClient", "pgxpool"} {
			if strings.Contains(main, unused) {
				t.Fatalf("unexpected %s in %s", unused, main)
			}
		}
	})

	t.Run("go.mod devel 提示联调", func(t *testing.T) {
		gomod := readFile(t, dir, "go.mod")
		mustContain(t, "go.mod", gomod,
			"module github.com/forgeplex/psp", "appkit dev", "forgeplex/ledger")
		// devel 模式不 require appkit（由 go.work 提供），与域仓库一致。
		if strings.Contains(gomod, "require github.com/forgeplex/appkit") {
			t.Errorf("devel 模式 go.mod 不应 require appkit：\n%s", gomod)
		}
	})

	t.Run("配置与部署说明", func(t *testing.T) {
		dev := readFile(t, dir, "config/dev.yaml")
		if strings.Contains(dev, "main.go") || strings.Contains(readFile(t, dir, "deploy/README.md"), "-target=relay") {
			t.Fatal("组合仓文档不能要求手改入口或使用未声明的独立 relay 目标")
		}
		mustContain(t, "config/dev.yaml", dev, "postgres: true", "make gen", "只选择无库域时忽略",
			"env: dev", "security:", "mode: disabled", "env=dev", "staging/prod",
			"telemetry:", "traces:", "metrics:", "enabled: false", "/v1/traces", "/v1/metrics")
		mustContain(t, "Makefile", readFile(t, dir, "Makefile"), "run-minimal:", "-minimal")
		mustContain(t, "config/prod.yaml", readFile(t, dir, "config/prod.yaml"),
			"env: prod", "security:", `mode: ""`, "user_facing",
			"internal_service/mixed", "fail closed", "pprof: false",
			"telemetry:", "traces:", "metrics:", "enabled: false", "otel.example.com/v1/traces", "otel.example.com/v1/metrics")
		mustContain(t, "deploy/README.md", readFile(t, dir, "deploy/README.md"),
			"-target=all", "Outbox relay 随域启动",
			"security.mode", "security.oidc", "internal_service/mixed",
			"fail closed", "-migrate", "不要求 security.mode",
			// 迁移与告警是部署时才想起来的两件事，写在这里而不是散在别处。
			"-migrate", "MIGRATION_DRIFT",
			"appkit.outbox.oldest_pending.age")
		mustContain(t, "AGENTS.md", readFile(t, dir, "AGENTS.md"),
			"HTTP 身份边界", "security.mode", "disabled", "user_facing",
			"internal_service", "mixed", "security.oidc", "pprof",
			"make gen", "make verify", "packages[].remotes")
		mustContain(t, "README.md", readFile(t, dir, "README.md"),
			"security.mode: disabled", "user_facing", "internal_service/mixed", "fail closed",
			"NewSecureClient", "security.service")
	})
}

// TestSystemCompiles 用 go.work（use 本地 appkit）完整编译生成仓库。
func TestSystemCompiles(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过编译")
	}
	dir := filepath.Join(t.TempDir(), "psp")
	if err := System(Options{Name: "psp", Dir: dir}, nil); err != nil {
		t.Fatalf("System: %v", err)
	}
	buildGenerated(t, dir)
}
