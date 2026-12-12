package bootstrap

import (
	"context"
	"fmt"
	"github.com/forgeplex/appkit/bootstrap/entry"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/config"
	"github.com/forgeplex/appkit/pgtx"
)

type noopModule struct{}

func (noopModule) Name() string                      { return "noop" }
func (noopModule) Register(_ *appkit.Registry) error { return nil }

// TestDebugPprofConfigMapping 锁住配置到框架开关的映射：BPTEST_DEBUG__PPROF=true
// 必须落到 Base.Debug.Pprof。koanf 标签写错这类事编译器看不见，端点会
// 「配了但没挂上」地静默失效——这正是「配了个摆设」那类坑。
func TestDebugPprofConfigMapping(t *testing.T) {
	t.Setenv("BPTEST_DEBUG__PPROF", "true")
	base, err := config.Load[Base](config.Options{EnvPrefix: "BPTEST", Optional: true})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !base.Debug.Pprof {
		t.Fatal("BPTEST_DEBUG__PPROF=true 未映射到 Base.Debug.Pprof——检查 koanf 标签")
	}
}

func TestSecurityModeConfigMapping(t *testing.T) {
	t.Setenv("BPTEST_SECURITY__MODE", "user_facing")
	base, err := config.Load[runtimeSecurityConfig](config.Options{EnvPrefix: "BPTEST", Optional: true})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if base.Security.Mode != appkit.SecurityUserFacing {
		t.Fatalf("BPTEST_SECURITY__MODE 未映射，实际 %q", base.Security.Mode)
	}
}

func TestSecurityModeMustBeExplicit(t *testing.T) {
	err := exerciseProgram(context.Background(), Options{
		Service: "bpsecuritymissing",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
	}, entry.Flags{ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
	if err == nil || !strings.Contains(err.Error(), "security.mode") ||
		!strings.Contains(err.Error(), "BPSECURITYMISSING_SECURITY__MODE") {
		t.Fatalf("缺安全模式应在数据库/监听前报错并给出环境变量，实际 %v", err)
	}
}

func TestDisabledSecurityRejectedOutsideDev(t *testing.T) {
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("BPSECURITYDISABLED_ENV", env)
			t.Setenv("BPSECURITYDISABLED_SECURITY__MODE", "disabled")
			err := exerciseProgram(context.Background(), Options{
				Service: "bpsecuritydisabled",
				Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
			}, entry.Flags{ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
			if err == nil || !strings.Contains(err.Error(), "disabled 仅允许 env=dev") {
				t.Fatalf("env=%s 不得关闭安全边界，实际 %v", env, err)
			}
		})
	}
}

func TestUserFacingRequiresUserVerifier(t *testing.T) {
	t.Setenv("BPUSERSEC_SECURITY__MODE", "user_facing")
	err := exerciseProgram(context.Background(), Options{
		Service: "bpusersec",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
	}, entry.Flags{ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
	if err == nil || !strings.Contains(err.Error(), "UserVerifier") {
		t.Fatalf("user_facing 缺 UserVerifier 应 fail closed，实际 %v", err)
	}
}

func TestDisabledSecurityRejectsUserCredentials(t *testing.T) {
	t.Setenv("BPDISABLEDCREDS_SECURITY__MODE", "disabled")
	verifier, _ := testOIDCVerifier(t)
	err := exerciseProgram(context.Background(), Options{
		Service: "bpdisabledcreds",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
	}, entry.Flags{ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")}, SecurityOptions{UserVerifier: verifier})
	if err == nil || !strings.Contains(err.Error(), "与 ServiceVerifier/UserVerifier 冲突") {
		t.Fatalf("disabled 不得静默忽略用户验签配置，实际 %v", err)
	}
}

func TestAppOptionsCannotOverrideValidatedSecurityMode(t *testing.T) {
	t.Setenv("BPSECURITYOVERRIDE_SECURITY__MODE", "user_facing")
	verifier, _ := testOIDCVerifier(t)
	unsafe := appkit.ModuleFunc("unsafe", func(reg *appkit.Registry) error {
		reg.MountInternalService("GET /unsafe", http.NotFoundHandler())
		return nil
	})
	err := exerciseProgram(context.Background(), Options{
		Service: "bpsecurityoverride",
		Modules: func(Deps) ([]appkit.Module, error) {
			return []appkit.Module{unsafe}, nil
		},
		Minimal: func(Deps) ([]appkit.Module, error) {
			return []appkit.Module{unsafe}, nil
		},
		AppOptions: func(Deps) []appkit.Option {
			return []appkit.Option{appkit.Security(appkit.SecurityDisabled)}
		},
	}, entry.Flags{Minimal: true, ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")}, SecurityOptions{UserVerifier: verifier})
	if err == nil || !strings.Contains(err.Error(), "InternalService") {
		t.Fatalf("AppOptions 不得覆盖已校验安全模式，实际 %v", err)
	}
}

func TestValidateHTTPSecurityModeMatrix(t *testing.T) {
	verifier, _ := testOIDCVerifier(t)
	userSec := SecurityOptions{UserVerifier: verifier}
	tests := []struct {
		name        string
		options     Options
		security    SecurityOptions
		env         string
		mode        appkit.SecurityMode
		migrateOnly bool
		wantErr     string
	}{
		{"valid user facing", Options{Service: "matrix"}, userSec, "prod", appkit.SecurityUserFacing, false, ""},
		{"internal fails closed", Options{Service: "matrix"}, SecurityOptions{}, "prod", appkit.SecurityInternalService, false, "服务身份配置"},
		{"mixed fails closed", Options{Service: "matrix"}, userSec, "prod", appkit.SecurityMixed, false, "服务身份配置"},
		{"unknown", Options{Service: "matrix"}, SecurityOptions{}, "dev", appkit.SecurityMode("unknown"), false, "未知 security.mode"},
		{"migration ignores HTTP security", Options{Service: "matrix"}, SecurityOptions{}, "prod", appkit.SecurityUnspecified, true, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateHTTPSecurityWithOptions(tc.options, tc.env, tc.mode, "MATRIX", tc.migrateOnly, tc.security)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("应通过，实际 %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("应包含 %q，实际 %v", tc.wantErr, err)
			}
		})
	}
}

func TestSplitTargetRejectsImplicitDirectBus(t *testing.T) {
	err := exerciseProgram(context.Background(), Options{
		Service: "bpsplit",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
	}, entry.Flags{Target: "gateway", ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
	if err == nil || !strings.Contains(err.Error(), "禁止隐式使用进程内 DirectBus") {
		t.Fatalf("拆分 target 应在连接数据库前拒绝默认 DirectBus，实际 %v", err)
	}
}

func TestSplitTargetDirectBusRequiresExplicitOptIn(t *testing.T) {
	t.Setenv("BPSPLITALLOW_SECURITY__MODE", "disabled")
	options := Options{
		Service: "bpsplitallow",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
	}
	options.AllowDirectBusForSplit = true
	err := exerciseProgram(context.Background(), options,
		entry.Flags{Target: "gateway", ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
	if err == nil || !strings.Contains(err.Error(), "未配置 database.url") {
		t.Fatalf("显式 opt-in 应越过 Bus 守卫并继续正常校验，实际 %v", err)
	}
}

// TestPoolOptionsReachProductionPool 验证 Options.PoolOptions 真的接到
// bootstrap 建的生产池上：AfterConnect 钩子在真实路径被调用。域要给池装
// otelpgx tracer 或会话级 GUC 时用这个注入口；此前只能整个自建池绕开
// bootstrap（迁移/outbox/幂等装配全部重写一遍）。
func TestPoolOptionsReachProductionPool(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL 未设置，跳过需要 Postgres 的测试")
	}
	// EnvPrefix 默认 TOUPPER(Service)。
	t.Setenv("BPTEST_DATABASE__URL", dsn)

	var hooked atomic.Bool
	err := exerciseProgram(context.Background(), Options{
		Service: "bptest",
		Modules: func(d Deps) ([]appkit.Module, error) {
			// 摸一下池，逼出一条真实连接（pgxpool 默认惰性建连）。
			if _, err := d.Pool.Exec(context.Background(), "SELECT 1"); err != nil {
				return nil, err
			}
			return []appkit.Module{noopModule{}}, nil
		},
		PoolOptions: []pgtx.PoolOption{
			pgtx.WithAfterConnect(func(context.Context, *pgx.Conn) error {
				hooked.Store(true)
				return nil
			}),
		},
	}, entry.Flags{
		MigrateOnly: true,
		ConfigFile:  filepath.Join(t.TempDir(), "不存在.yaml"), // Optional 跳过
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !hooked.Load() {
		t.Fatal("AfterConnect 钩子未被调用——PoolOptions 没接到 bootstrap 建的池上")
	}
}

func TestMissingDatabaseDoesNotImplicitlyEnterMinimal(t *testing.T) {
	t.Setenv("BPFAILCLOSED_SECURITY__MODE", "disabled")
	minimalCalled := false
	err := exerciseProgram(context.Background(), Options{
		Service: "bpfailclosed",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
		Minimal: func(Deps) ([]appkit.Module, error) {
			minimalCalled = true
			return nil, nil
		},
	}, entry.Flags{ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
	if err == nil || !strings.Contains(err.Error(), "未配置 database.url") ||
		!strings.Contains(err.Error(), "-minimal") {
		t.Fatalf("缺数据库应 fail closed 并给出本地最小模式提示，实际 %v", err)
	}
	if minimalCalled {
		t.Fatal("仅提供 Options.Minimal 不应授权隐式降级")
	}
}

func TestExplicitMinimalStartsOnlyInDev(t *testing.T) {
	t.Setenv("BPMINIMAL_ADDR", "127.0.0.1:0")
	t.Setenv("BPMINIMAL_SECURITY__MODE", "disabled")
	ready := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- exerciseProgram(ctx, Options{
			Service: "bpminimal",
			Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
			Minimal: func(d Deps) ([]appkit.Module, error) {
				if !d.IsMinimal() || d.Pool != nil || d.Bus != nil {
					return nil, fmt.Errorf("最小模式依赖不为空")
				}
				return []appkit.Module{appkit.ModuleFunc("minimal", func(reg *appkit.Registry) error {
					reg.OnStart(appkit.StageServer+1, func(context.Context) error {
						close(ready)
						return nil
					})
					return nil
				})}, nil
			},
		}, entry.Flags{
			Minimal:    true,
			ConfigFile: filepath.Join(t.TempDir(), "absent.yaml"),
		})
	}()

	select {
	case <-ready:
		cancel()
	case err := <-done:
		cancel()
		t.Fatalf("显式 dev 最小模式启动失败: %v", err)
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("等待最小模式启动超时")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run 返回错误: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待最小模式关停超时")
	}
}

func TestExplicitMinimalRejectedOutsideDev(t *testing.T) {
	for _, env := range []string{"staging", "prod"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("BPMINIMALENV_ENV", env)
			err := exerciseProgram(context.Background(), Options{
				Service: "bpminimalenv",
				Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
				Minimal: func(Deps) ([]appkit.Module, error) { return nil, nil },
			}, entry.Flags{Minimal: true, ConfigFile: filepath.Join(t.TempDir(), "absent.yaml")})
			if err == nil || !strings.Contains(err.Error(), "-minimal 仅允许 env=dev") {
				t.Fatalf("env=%s 应拒绝最小模式，实际 %v", env, err)
			}
		})
	}
}

func TestMinimalAndMigrateAreMutuallyExclusive(t *testing.T) {
	err := exerciseProgram(context.Background(), Options{
		Service: "bpminimalmigrate",
		Modules: func(Deps) ([]appkit.Module, error) { return nil, nil },
		Minimal: func(Deps) ([]appkit.Module, error) { return nil, nil },
	}, entry.Flags{
		Minimal:     true,
		MigrateOnly: true,
		ConfigFile:  filepath.Join(t.TempDir(), "absent.yaml"),
	})
	if err == nil || !strings.Contains(err.Error(), "-minimal 与 -migrate 不能同时使用") {
		t.Fatalf("冲突模式应 fail-fast，实际 %v", err)
	}
}

func TestDisableEnvOverrideRequiresConfigFileValues(t *testing.T) {
	t.Setenv("BPDISABLEENV_ENV", "prod")
	t.Setenv("BPDISABLEENV_SECURITY__MODE", "user_facing")
	t.Setenv("BPDISABLEENV_DATABASE__URL", "postgres://should-be-ignored")
	cfgFile := filepath.Join(t.TempDir(), "empty.yaml")
	if err := os.WriteFile(cfgFile, []byte("addr: ':8080'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := exerciseProgram(context.Background(), Options{
		Service:            "bpdisableenv",
		DisableEnvOverride: true,
		Modules:            func(Deps) ([]appkit.Module, error) { return nil, nil },
	}, entry.Flags{ConfigFile: cfgFile})
	if err == nil || !strings.Contains(err.Error(), "请在配置文件的 security.mode 配置") || strings.Contains(err.Error(), "BPDISABLEENV_SECURITY__MODE") {
		t.Fatalf("DisableEnvOverride=true 时应忽略环境变量并提示配置文件，实际 %v", err)
	}
}

func TestPoolOptionsFromDatabaseAndValidation(t *testing.T) {
	if _, err := poolOptionsFromDatabase(Database{QueryExecMode: "bad_mode"}, nil); err == nil {
		t.Fatal("expected invalid query_exec_mode error")
	}
	opts, err := poolOptionsFromDatabase(Database{MaxConns: 12, QueryExecMode: "simple_protocol"}, []pgtx.PoolOption{
		pgtx.WithMaxConns(32),
	})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := pgxpool.ParseConfig("postgres://u:p@127.0.0.1:5432/db")
	if err != nil {
		t.Fatal(err)
	}
	for _, o := range opts {
		o(cfg)
	}
	if cfg.MaxConns != 32 || cfg.ConnConfig.DefaultQueryExecMode != pgx.QueryExecModeSimpleProtocol {
		t.Fatalf("MaxConns=%d QueryExecMode=%v", cfg.MaxConns, cfg.ConnConfig.DefaultQueryExecMode)
	}
}

// Invoke the same program and flags used by a generated main.
func exerciseProgram(ctx context.Context, o Options, flags entry.Flags, security ...SecurityOptions) error {
	if len(security) > 0 {
		o.Security = security[0]
	}
	return Postgres(o)(ctx, flags)
}
