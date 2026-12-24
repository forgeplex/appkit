package appkit

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// App 是组合根：装配一组 Module，按 target 决定哪些本地实例化，
// 其余契约落到 Remote 绑定。同一镜像以不同 -target 部署即得
// modular monolith ↔ 微服务切换（Loki 模式）。
type App struct {
	cfg          appConfig
	reg          *Registry
	modules      []Module
	runtime      *appRuntime
	surfaceState *surfaceRuntime
}

type appConfig struct {
	taskSets          [][]string
	httpBindings      []HTTPBinding
	httpSelections    [][]HTTPSelection
	protocols         []selectedProtocol
	contractRoutes    []contractRoute
	confirmers        []confirmer
	operations        []OperationBinding
	publicPeers       publicProxyConfig
	target            string
	httpAddr          string
	httpEnabled       bool
	middleware        []func(http.Handler) http.Handler
	securityMode      SecurityMode
	logger            *slog.Logger
	shutdownTimeout   time.Duration
	drainDelay        time.Duration
	remotes           []func(*Registry) error
	migrator          func(ctx context.Context, sets []MigrationSet) error
	skipMigrations    bool
	disableMigrations bool
	bus               Subscriber
	httpServerOpts    []func(*http.Server)
	pprof             bool
	surfaces          []surfaceConfig
}

// Option 配置 App。
type Option func(*appConfig)

// Target 选择本地实例化的模块集："all"（默认）或逗号分隔的模块名列表。
func Target(t string) Option {
	return func(c *appConfig) { c.target = t }
}

// HTTPAddr 设置监听地址，默认 ":8080"。healthz/readyz 总是被挂载，
// 即使 target 内没有任何模块路由（worker 角色也需要探针）。
func HTTPAddr(addr string) Option {
	return func(c *appConfig) { c.httpAddr = addr }
}

// Headless 禁用 appkit 业务 HTTP Listener。若模块注册了 HTTP 路由或启用 pprof，
// 启动会 fail-fast，不会静默丢弃；就绪状态仍可通过 RunningApp.Readiness 在进程内
// 查询，或由独立 Probe Service 暴露。App.Run 仍拥有进程信号，App.Start 仍用于嵌入式调用。
func Headless() Option {
	return func(c *appConfig) { c.httpEnabled = false }
}

// Middleware 设置根 HTTP 中间件链（外层在前）。通常传 httpserver.Base(...)。
// Headless 时只有通过 SurfaceOperations 承载受管操作的监听面使用该链。
func Middleware(mw ...func(http.Handler) http.Handler) Option {
	return func(c *appConfig) { c.middleware = append(c.middleware, mw...) }
}

// Pprof 在主端口挂载 /debug/pprof/* 排障端点（goroutine/heap/profile/
// cmdline/symbol/trace 等）。默认关闭：这些端点暴露进程内部信息。
// UserFacing 模式会拒绝挂载；InternalService/Mixed 模式要求已验证服务身份；
// SecurityDisabled 下无身份保护，只能用于可信的 dev/test 环境。
//
// 开关走配置而不是代码（bootstrap 的 debug.pprof）：线上排障改
// configmap 重启即生效，不必发版。
func Pprof() Option {
	return func(c *appConfig) { c.pprof = true }
}

// Logger 设置框架日志器，默认 slog.Default()。
func Logger(l *slog.Logger) Option {
	return func(c *appConfig) { c.logger = l }
}

// ShutdownTimeout 设置关停预算（HTTP drain + 各 OnStop 的总时限），默认 20s。
func ShutdownTimeout(d time.Duration) Option {
	return func(c *appConfig) { c.shutdownTimeout = d }
}

// DrainDelay 设置摘流量（readyz 置 503）与开始关停 HTTP 之间的等待，
// 用于负载均衡器传播，默认 0（K8s 场景配合 preStop 使用）。
func DrainDelay(d time.Duration) Option {
	return func(c *appConfig) { c.drainDelay = d }
}

// Remote 注册 T 的远程兜底实现：当 T 的提供方模块不在 target 集内时，
// 用合约仓库生成的 client（实现同一接口）满足消费方。
func Remote[T any](ctor func(*Registry) (T, error)) Option {
	return func(c *appConfig) {
		c.remotes = append(c.remotes, func(reg *Registry) error {
			key := bindingKey{typ: typeOf[T]()}
			if ctor == nil {
				return fmt.Errorf("appkit: %s Remote 构造器为空", key)
			}
			reg.remotes[key] = &binding{
				module: "remote",
				ctor:   func(r *Registry) (any, error) { return ctor(r) },
			}
			return nil
		})
	}
}

// Bus 注入事件总线的订阅端（通常是 outbox.DirectBus）。登记过 Consumer
// 的应用必须设置，否则启动期报错——消费者绝不静默丢弃。
func Bus(s Subscriber) Option {
	return func(c *appConfig) { c.bus = s }
}

// HTTPServer 在框架默认值（ReadTimeout 60s、WriteTimeout 60s、IdleTimeout 120s、
// ReadHeaderTimeout 10s）之上调整 http.Server。可多次注册，按序应用。
// 所有安全模式下 Handler 都由框架固定为已分类路由与身份边界，回调对它的
// 修改不会生效。
func HTTPServer(fn func(*http.Server)) Option {
	return func(c *appConfig) { c.httpServerOpts = append(c.httpServerOpts, fn) }
}

// Migrator 注入迁移执行器（通常是 pgmigrate.Runner）。设置后，
// 启动时在依赖解析之后、Setup 之前应用全部已声明的 MigrationSet。
func Migrator(fn func(ctx context.Context, sets []MigrationSet) error) Option {
	return func(c *appConfig) { c.migrator = fn }
}

// SkipMigrations 声明迁移由进程外施加（典型是 K8s initContainer 或 Job 里
// 跑 appkit migrate），本进程启动时不执行。
//
// 登记了迁移、既没注入 Migrator 也没声明 SkipMigrations，启动即报错：
// 「没人跑迁移」不能靠沉默表达。
func SkipMigrations() Option {
	return func(c *appConfig) { c.skipMigrations = true }
}

// DisableMigrations 表示当前 Profile 未提供迁移能力；若启用模块声明迁移，
// 启动会失败，而不会静默应用或跳过迁移。适用于未提供数据库的组合 Profile。
func DisableMigrations() Option {
	return func(c *appConfig) { c.disableMigrations = true }
}

// New 构造 App。modules 全集在此声明，实际启用集由 Target 决定。
// 会调用 Run 的 App 必须通过 Security 显式选择 HTTP 安全模式；Migrate 不需要。
func New(modules []Module, opts ...Option) *App {
	cfg := appConfig{
		target:          "all",
		httpAddr:        ":8080",
		httpEnabled:     true,
		shutdownTimeout: 20 * time.Second,
	}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.logger == nil {
		cfg.logger = slog.Default()
	}
	reg := newRegistry()
	reg.configureOperations(&cfg)
	reg.publicPeers = cfg.publicPeers
	if reg.operationErr == nil && !cfg.publicPeers.valid() {
		reg.operationErr = fmt.Errorf("appkit: invalid or repeated public client proxy configuration")
	}
	reg.confirmers = cfg.confirmers
	return &App{
		cfg: cfg, reg: reg, modules: modules,
		runtime:      &appRuntime{serverErr: make(chan error, 1)},
		surfaceState: newSurfaceRuntime(),
	}
}

// enabledModules 按 target 过滤模块集，target 中的未知模块名报错。
func (a *App) enabledModules() ([]Module, error) {
	all := strings.TrimSpace(a.cfg.target) == "" || a.cfg.target == "all"
	byName := make(map[string]Module, len(a.modules))
	for _, m := range a.modules {
		if nilValue(m) || strings.TrimSpace(m.Name()) == "" {
			return nil, fmt.Errorf("appkit: 模块或模块名为空")
		}
		if _, exists := byName[m.Name()]; exists {
			return nil, fmt.Errorf("appkit: 重复模块 %q", m.Name())
		}
		byName[m.Name()] = m
	}
	if all {
		return a.modules, nil
	}
	selected := map[string]bool{}
	var enabled []Module
	for name := range strings.SplitSeq(a.cfg.target, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		m, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("appkit: -target 里的模块 %q 未注册（可用：%s）", name, moduleNames(a.modules))
		}
		if selected[name] {
			return nil, fmt.Errorf("appkit: -target 重复模块 %q", name)
		}
		selected[name] = true
		enabled = append(enabled, m)
	}
	if len(enabled) == 0 {
		return nil, fmt.Errorf("appkit: -target=%q 未选中任何模块", a.cfg.target)
	}
	return enabled, nil
}

func moduleNames(ms []Module) string {
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.Name()
	}
	return strings.Join(names, ", ")
}

// register 执行声明阶段：应用 Remote 绑定、逐个调用 Module.Register。
func (a *App) register(enabled []Module) error {
	if err := a.reg.selectTasks(a.cfg.taskSets, enabled); err != nil {
		return err
	}
	for _, r := range a.cfg.remotes {
		if err := r(a.reg); err != nil {
			return err
		}
	}
	return a.registerModules(enabled)
}

func (a *App) registerModules(enabled []Module) error {
	for _, m := range enabled {
		if err := a.registerModule(m); err != nil {
			return err
		}
	}
	// Preflight may remove implicit routes before Setup. Keep the original
	// registration positions on the surviving routes for the deferred groups.
	for i := range a.reg.mounts {
		a.reg.mounts[i].registration = i + 1
	}
	a.reg.current = ""
	// Register 阶段结束：此后 Permissions 声明视为迟到（Setup 期汇总即被
	// 提供方消费，迟到声明破坏时序）。
	a.reg.registered = true
	return nil
}

func (a *App) registerModule(m Module) (err error) {
	a.reg.current = m.Name()
	a.reg.registeringModule = true
	defer func() {
		a.reg.registeringModule = false
		if p := recover(); p != nil {
			err = fmt.Errorf("appkit: 模块 %q 的 Register panic: %v", m.Name(), p)
		}
	}()
	if err := m.Register(a.reg); err != nil {
		return fmt.Errorf("appkit: 模块 %q 注册失败: %w", m.Name(), err)
	}
	return nil
}
