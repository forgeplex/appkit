// Package launch owns common initialization and shutdown for generated programs.
package launch

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/config"
	"github.com/forgeplex/appkit/httpserver"
)

// Flags 是运行期参数，对应 Main 解析出的命令行 flag。
type Flags struct {
	// Target 是本地实例化的模块集："all" 或逗号分隔的模块名。
	Target string
	// ConfigFile 是配置文件路径，可缺省（此时只读环境变量）。
	ConfigFile string
	// ConfigExplicit distinguishes an optional default from an explicit path that must exist.
	ConfigExplicit bool
	// MigrateOnly 为 true 时只应用迁移然后退出，不监听端口、不跑后台任务。
	MigrateOnly bool
	// Minimal 显式启用无数据库最小模式，仅允许 env=dev。
	Minimal bool
}

func Parse(fs *flag.FlagSet, args []string) (Flags, error) {
	var r Flags
	fs.StringVar(&r.Target, "target", "all",
		"本地实例化的模块集：all 或逗号分隔的模块名")
	fs.StringVar(&r.ConfigFile, "config", "config/dev.yaml", "配置文件路径（可缺省）")
	fs.BoolVar(&r.MigrateOnly, "migrate", false,
		"只应用数据库迁移然后退出（K8s initContainer / Job 用）")
	fs.BoolVar(&r.Minimal, "minimal", false,
		"显式启用无数据库最小模式（仅 env=dev，只有探针与占位路由）")

	if err := fs.Parse(args); err != nil {
		return Flags{}, err
	}
	if fs.NArg() != 0 {
		return Flags{}, fmt.Errorf("unexpected positional arguments")
	}
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "config" {
			r.ConfigExplicit = true
		}
	})
	if strings.TrimSpace(r.ConfigFile) == "" {
		return Flags{}, fmt.Errorf("-config requires a file path")
	}
	return r, nil
}

type Settings struct {
	Service, Addr, Env, Level, Format string
	Pprof                             bool
}

type Assemble func(log *slog.Logger, serve func([]appkit.Module, ...appkit.Option) error) error

func Run(ctx context.Context, o Settings, r Flags, copts config.Options, security SecurityOptions, build Assemble) error {
	const telShutdownTimeout = 5 * time.Second
	var err error
	var securityConfig RuntimeSecurityConfig
	if !r.MigrateOnly {
		securityConfig, err = config.Load[RuntimeSecurityConfig](copts)
		if err != nil {
			return fmt.Errorf("%s: 加载 HTTP 安全配置: %w", o.Service, err)
		}
	}
	if len(securityConfig.RemovedAuthn) != 0 {
		return fmt.Errorf("%s: 旧 authn 配置已移除，请迁移到 security.oidc.realms", o.Service)
	}
	securityMode := securityConfig.Security.Mode

	if r.Minimal && r.MigrateOnly {
		return fmt.Errorf("%s: -minimal 与 -migrate 不能同时使用", o.Service)
	}
	if r.Minimal && o.Env != "dev" {
		return fmt.Errorf("%s: -minimal 仅允许 env=dev，当前 env=%s", o.Service, o.Env)
	}
	if !r.MigrateOnly && securityConfig.Security.OIDC != nil {
		if security.UserVerifier != nil {
			return fmt.Errorf("%s: security.oidc 与 SecurityOptions.UserVerifier 不能同时配置", o.Service)
		}
		security.UserVerifier, err = securityConfig.Security.OIDC.Verifier(o.Env)
		if err != nil {
			return fmt.Errorf("%s: security.oidc 配置无效: %w", o.Service, err)
		}
	}
	if !r.MigrateOnly {
		if err := ApplyDeclarativeServiceSecurity(o.Service, securityConfig.Security.Service, &security); err != nil {
			return err
		}
	}
	if err := ValidateSecurity(o.Service, o.Env, securityMode, copts.EnvPrefix, r.MigrateOnly, security); err != nil {
		return err
	}

	tel, err := InitTelemetry(ctx, copts, o.Service, o.Env, o.Level, o.Format)
	if err != nil {
		return fmt.Errorf("%s: 初始化遥测: %w", o.Service, err)
	}
	// 遥测最后关：关停钩子产生的 span/metric 也要被 flush。
	// 用 WithoutCancel 派生——收到信号时 ctx 已取消，flush 仍须发出。
	defer func() {
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), telShutdownTimeout)
		defer cancel()
		if err := tel.Shutdown(sctx); err != nil {
			tel.Logger.Error(o.Service+": 遥测关停失败", "err", err)
		}
	}()

	opts := []appkit.Option{
		appkit.Target(r.Target),
		appkit.HTTPAddr(o.Addr),
		appkit.Logger(tel.Logger),
		appkit.Middleware(httpserver.Base(tel.Logger)...),
	}
	if !r.MigrateOnly && (securityMode == appkit.SecurityUserFacing || securityMode == appkit.SecurityMixed) {
		// 验签挂在 Base 之后（内一层）：RequestID/AccessLog 在外层，
		// 401 响应也进访问日志。
		opts = append(opts, appkit.Middleware(security.UserVerifier.Middleware))
	}
	if securityMode == appkit.SecurityInternalService || securityMode == appkit.SecurityMixed {
		// 用户验签先执行，服务验签器可检查 mixed 模式下两份已验证委托范围。
		// 迁移专用路径不挂 HTTP 中间件，允许没有服务验证器。
		if !r.MigrateOnly {
			opts = append(opts, appkit.Middleware(security.ServiceVerifier.Middleware))
		}
	}
	if o.Pprof {
		opts = append(opts, appkit.Pprof())
	}

	return build(tel.Logger, func(modules []appkit.Module, extra ...appkit.Option) error {
		opts = append(opts, extra...)
		// 安全模式来自已经校验过的部署配置，必须最后写入；否则 AppOptions 可用
		// 另一个 Security Option 覆盖生产模式，绕过身份边界与路由分类校验。
		opts = append(opts, appkit.Security(securityMode))
		app := appkit.New(modules, opts...)
		if r.MigrateOnly {
			return app.Migrate(ctx)
		}
		return app.Run(ctx)
	})
}
