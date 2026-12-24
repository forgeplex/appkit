package appkit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/health"
)

// SurfaceOption 配置一个具名 HTTP 监听面（Surface）。
type SurfaceOption func(*surfaceConfig)

type surfaceConfig struct {
	operationModules  []string
	name              string
	addr              string
	middleware        []func(http.Handler) http.Handler
	securityMode      SecurityMode
	readHeaderTimeout time.Duration
	readTimeout       time.Duration
	writeTimeout      time.Duration
	idleTimeout       time.Duration
	httpServerOpts    []func(*http.Server)
	probes            bool
	pprof             bool
	alwaysServe       bool
	fallback          http.Handler
	health            *health.Registry
}

func (s surfaceConfig) effectiveSecurityMode(appMode SecurityMode) SecurityMode {
	if s.securityMode != SecurityUnspecified {
		return s.securityMode
	}
	return appMode
}

func (s surfaceConfig) effectiveHealth(defaultHealth *health.Registry) *health.Registry {
	if s.health != nil {
		return s.health
	}
	return defaultHealth
}

// Surface 在 App 上声明一个具名 HTTP 监听面（例如 "authd" 监听 ":8081"、
// "mgmtd" 监听 ":8082"）。模块通过 Registry.Surface(name) 挂载路由与中间件，
// 每个监听面拥有独立的 ServeMux、中间件链与传输超时，并统一受 identityBoundary、
// 安全模式矩阵、权限目录与 AuthScheme 启动期校验保护。
//
// 仅当某 Surface 存在已挂载路由，或显式启用 SurfaceAlwaysServe / SurfaceFallback /
// SurfacePprof 时，Run/Start 才会为其绑定端口；因此 Loki 模式下声明多个 Surface
// 并按 -target 启用子集模块时，未激活模块的 Surface 不会占用端口。
// Headless() 只关闭默认 HTTP Listener，不影响已声明的具名 Surface。
func Surface(name, addr string, opts ...SurfaceOption) Option {
	sc := surfaceConfig{
		name:              name,
		addr:              addr,
		readHeaderTimeout: 10 * time.Second,
		readTimeout:       60 * time.Second,
		writeTimeout:      60 * time.Second,
		idleTimeout:       120 * time.Second,
		probes:            true,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&sc)
		}
	}
	return func(c *appConfig) {
		c.surfaces = append(c.surfaces, sc)
	}
}

// SurfaceOperations 将指定模块显式开放的受管操作放在这个具名监听面。
// 用于 Headless 关闭默认监听、多个监听面隔离服务的宿主。每个模块只归属一个面。
// 仅保留 ExposeOperations 选定的操作，以及 ExposeProtocols 明确选择在本面开放的协议。
// 应用根中间件（包括生成的请求守卫）在本面的中间件之前运行，身份边界仍在最外层。
func SurfaceOperations(module string, others ...string) SurfaceOption {
	names := append([]string{module}, others...)
	return func(s *surfaceConfig) { s.operationModules = append(s.operationModules, names...) }
}

// SurfaceMiddleware 为指定 Surface 追加根级中间件链（外层在前，运行在
// identityBoundary 之内、模块经 SurfaceRegistry.Middleware 注册的中间件之外）。
// 本面中间件不会传播到其他面。SurfaceOperations 额外继承应用的根中间件。
func SurfaceMiddleware(mw ...func(http.Handler) http.Handler) SurfaceOption {
	return func(c *surfaceConfig) {
		for _, m := range mw {
			if m != nil {
				c.middleware = append(c.middleware, m)
			}
		}
	}
}

// SurfaceSecurityMode 为指定 Surface 覆盖安全模式。未设置时继承 App 的 Security。
func SurfaceSecurityMode(mode SecurityMode) SurfaceOption {
	return func(c *surfaceConfig) { c.securityMode = mode }
}

// SurfaceReadHeaderTimeout 设置该 Surface 的 ReadHeaderTimeout（默认 10s）。
func SurfaceReadHeaderTimeout(d time.Duration) SurfaceOption {
	return func(c *surfaceConfig) { c.readHeaderTimeout = d }
}

// SurfaceReadTimeout 设置该 Surface 的 ReadTimeout（默认 60s）。
func SurfaceReadTimeout(d time.Duration) SurfaceOption {
	return func(c *surfaceConfig) { c.readTimeout = d }
}

// SurfaceWriteTimeout 设置该 Surface 的 WriteTimeout（默认 60s）。
func SurfaceWriteTimeout(d time.Duration) SurfaceOption {
	return func(c *surfaceConfig) { c.writeTimeout = d }
}

// SurfaceIdleTimeout 设置该 Surface 的 IdleTimeout（默认 120s）。
func SurfaceIdleTimeout(d time.Duration) SurfaceOption {
	return func(c *surfaceConfig) { c.idleTimeout = d }
}

// SurfaceHTTPServer 在 Surface 默认超时参数之上调整底层 http.Server。
// 可多次注册，按序应用；Handler 始终由框架强制恢复，防止绕过身份边界与路由守卫。
func SurfaceHTTPServer(fn func(*http.Server)) SurfaceOption {
	return func(c *surfaceConfig) {
		if fn != nil {
			c.httpServerOpts = append(c.httpServerOpts, fn)
		}
	}
}

// SurfaceProbes 控制是否在该 Surface 自动挂载 /healthz 与 /readyz 探针（默认 true）。
// 若该 Surface 需自定义探针或不对外部暴露探针，可设为 false。
func SurfaceProbes(enabled bool) SurfaceOption {
	return func(c *surfaceConfig) { c.probes = enabled }
}

// SurfacePprof 在该 Surface 挂载 /debug/pprof/* 排障端点。
// 安全规则与顶层 Pprof 一致，受该 Surface 的有效 SecurityMode 约束。
func SurfacePprof() SurfaceOption {
	return func(c *surfaceConfig) { c.pprof = true }
}

// SurfaceHealth 为该 Surface 指定独立的 health.Registry（用于 /healthz 与 /readyz）。
// 未设置时默认复用 App 的共享 health.Registry。
func SurfaceHealth(h *health.Registry) SurfaceOption {
	return func(c *surfaceConfig) { c.health = h }
}

// SurfaceAlwaysServe 声明即使没有任何模块在该 Surface 上挂载路由，也仍启动其
// HTTP Listener（例如纯探针监听面）。
func SurfaceAlwaysServe() SurfaceOption {
	return func(c *surfaceConfig) { c.alwaysServe = true }
}

// SurfaceFallback 为该 Surface 指定未匹配任何显式路由时的兜底 Handler（挂载于 "/"）。
// 兜底 Handler 仍运行在 identityBoundary 与该 Surface 的中间件链之内；设置非 nil
// 兜底 Handler 同时使该 Surface 处于启用状态。
func SurfaceFallback(h http.Handler) SurfaceOption {
	return func(c *surfaceConfig) { c.fallback = h }
}

// SurfaceRegistry 是面向单个具名 HTTP Surface 的路由与中间件挂载句柄，
// 通过 Registry.Surface(name) 取得。与 Registry 共享全部已声明的权限目录、
// AuthScheme/AuthPolicies 与装配冻结守卫。
type SurfaceRegistry struct {
	reg  *Registry
	name string
}

type surfaceMiddlewareReg struct {
	mw     func(http.Handler) http.Handler
	module string
}

// Surface 返回具名 HTTP Surface 的挂载句柄。name 不能为空或包含空白/路径分隔符；
// 挂载路由的 Surface 必须在 App 构造时通过 appkit.Surface(name, addr, ...) 声明，
// 否则启动期 fail-fast。
func (r *Registry) Surface(name string) *SurfaceRegistry {
	if err := validateSurfaceName(name); err != nil {
		panic(err)
	}
	return &SurfaceRegistry{reg: r, name: name}
}

// Name 返回该 Surface 的名称。
func (s *SurfaceRegistry) Name() string { return s.name }

// Middleware 为该 Surface 追加模块级中间件（外层在前，运行在 SurfaceMiddleware
// 之后、该 Surface 的 ServeMux 之前）。仅可在 Register 或 Setup 阶段调用。
func (s *SurfaceRegistry) Middleware(mw ...func(http.Handler) http.Handler) {
	s.reg.guardWritable(fmt.Sprintf("为 Surface %q 注册中间件", s.name))
	if s.reg.httpRestrictions[s.reg.current] != "" {
		return
	}
	for _, m := range mw {
		if m == nil {
			panic(fmt.Sprintf("appkit: Surface %q 的中间件不能为 nil", s.name))
		}
		s.reg.surfaceMiddlewares[s.name] = append(s.reg.surfaceMiddlewares[s.name], surfaceMiddlewareReg{
			mw:     m,
			module: s.reg.current,
		})
	}
}

// MountPublic 在该 Surface 挂载无需身份的公开路由。
func (s *SurfaceRegistry) MountPublic(pattern string, h http.Handler) {
	s.reg.mountOn(s.name, pattern, h, routePublic, "")
}

// MountAuthenticated 在该 Surface 挂载只要求有效用户身份的路由。
func (s *SurfaceRegistry) MountAuthenticated(pattern string, h http.Handler) {
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	s.reg.mountOn(s.name, pattern, requireUser(h), routeAuthenticated, "")
}

// MountPermission 在该 Surface 挂载要求指定权限码的用户路由；code 必须已由某模块声明。
func (s *SurfaceRegistry) MountPermission(pattern, code string, h http.Handler) {
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	s.reg.mountOn(s.name, pattern, s.reg.Require(code, h), routePermission, code)
}

// MountInternalService 在该 Surface 挂载只接受已验证服务身份的内部路由。
func (s *SurfaceRegistry) MountInternalService(pattern string, h http.Handler) {
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	s.reg.mountOn(s.name, pattern, requireService(h), routeInternalService, "")
}

// MountAuthScheme 在该 Surface 挂载由声明式外部/API 认证方案保护的路由。
// scheme 与 policy 共享 Registry 的声明目录并在启动期校验。
func (s *SurfaceRegistry) MountAuthScheme(pattern, scheme, policy string, h http.Handler) {
	s.reg.mountAuthSchemeOn(s.name, pattern, scheme, policy, h)
}

func validateSurfaceName(name string) error {
	if name == "" || strings.TrimSpace(name) != name {
		return fmt.Errorf("appkit: Surface 名称 %q 非法：不能为空或包含首尾空白", name)
	}
	for _, r := range name {
		if r <= ' ' || r == '/' || r == '\\' {
			return fmt.Errorf("appkit: Surface 名称 %q 非法：不能包含空白或路径分隔符", name)
		}
	}
	return nil
}

// RouteMeta 是已装配 HTTP 路由的只读元信息快照，供权限矩阵测试与审计自检使用。
type RouteMeta struct {
	// Surface 为具名监听面名称；默认监听面为空串 ""。
	Surface string
	// Pattern 为挂载时声明的路由模式（如 "GET /api/v2/users"）。
	Pattern string
	// Module 为挂载该路由的模块名。
	Module string
	// Security 为路由安全分类："public" | "authenticated" | "permission" | "internal_service" | "auth_scheme"。
	Security string
	// Permission 为 MountPermission 绑定的权限码（其余分类为空）。
	Permission string
	// AuthScheme 为 MountAuthScheme 绑定的认证方案名（其余分类为空）。
	AuthScheme string
	// AuthPolicy 为 MountAuthScheme 绑定的访问策略码（其余分类为空）。
	AuthPolicy string
}

// surfaceRuntime 保存运行期或 BuildHandlers 装配后的默认面与具名面快照，并发安全。
type surfaceRuntime struct {
	mu              sync.RWMutex
	defaultHandler  http.Handler
	defaultAddr     string
	surfaceHandlers map[string]http.Handler
	surfaceAddrs    map[string]string
	surfaceOrder    []string
	routes          []RouteMeta
}

func newSurfaceRuntime() *surfaceRuntime {
	return &surfaceRuntime{
		surfaceHandlers: make(map[string]http.Handler),
		surfaceAddrs:    make(map[string]string),
	}
}

func (sr *surfaceRuntime) setDefaultHandler(h http.Handler) {
	sr.mu.Lock()
	sr.defaultHandler = h
	sr.mu.Unlock()
}

func (sr *surfaceRuntime) setDefaultAddr(addr string) {
	sr.mu.Lock()
	sr.defaultAddr = addr
	sr.mu.Unlock()
}

func (sr *surfaceRuntime) setSurfaceHandler(name string, h http.Handler) {
	sr.mu.Lock()
	if _, exists := sr.surfaceHandlers[name]; !exists {
		sr.surfaceOrder = append(sr.surfaceOrder, name)
	}
	sr.surfaceHandlers[name] = h
	sr.mu.Unlock()
}

func (sr *surfaceRuntime) setSurfaceAddr(name, addr string) {
	sr.mu.Lock()
	sr.surfaceAddrs[name] = addr
	sr.mu.Unlock()
}

func (sr *surfaceRuntime) getDefaultHandler() http.Handler {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	return sr.defaultHandler
}

func (sr *surfaceRuntime) getDefaultAddr() string {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	return sr.defaultAddr
}

func (sr *surfaceRuntime) getSurfaceHandler(name string) (http.Handler, bool) {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	h, ok := sr.surfaceHandlers[name]
	return h, ok
}

func (sr *surfaceRuntime) getSurfaceAddr(name string) (string, bool) {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	addr, ok := sr.surfaceAddrs[name]
	return addr, ok
}

func (sr *surfaceRuntime) surfaces() []string {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	return slices.Clone(sr.surfaceOrder)
}

func (sr *surfaceRuntime) setRoutes(mounts []mountReg) {
	snapshot := make([]RouteMeta, len(mounts))
	for i, m := range mounts {
		snapshot[i] = RouteMeta{
			Surface:    m.surface,
			Pattern:    m.pattern,
			Module:     m.module,
			Security:   string(m.security),
			Permission: m.permission,
			AuthScheme: m.authScheme,
			AuthPolicy: m.authPolicy,
		}
	}
	sr.mu.Lock()
	sr.routes = snapshot
	sr.mu.Unlock()
}

func (sr *surfaceRuntime) getRoutes() []RouteMeta {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	return slices.Clone(sr.routes)
}

func (sr *surfaceRuntime) getSurfaceRoutes(name string) []RouteMeta {
	sr.mu.RLock()
	defer sr.mu.RUnlock()
	var out []RouteMeta
	for _, r := range sr.routes {
		if r.Surface == name {
			out = append(out, r)
		}
	}
	return out
}

// managedHTTPServer 封装单个 HTTP 监听面（默认面 name="" 或具名 Surface）。
type managedHTTPServer struct {
	name      string
	server    *http.Server
	health    *health.Registry
	ln        net.Listener
	started   bool
	boundAddr string
}

func (a *App) validateDeclaredSurfaces() error {
	seen := make(map[string]bool, len(a.cfg.surfaces))
	for _, s := range a.cfg.surfaces {
		if err := validateSurfaceName(s.name); err != nil {
			return err
		}
		if seen[s.name] {
			return fmt.Errorf("appkit: 重复声明 HTTP Surface %q", s.name)
		}
		seen[s.name] = true
		if s.securityMode != SecurityUnspecified {
			if err := validateSecurityMode(s.securityMode); err != nil {
				return fmt.Errorf("appkit: Surface %q: %w", s.name, err)
			}
		}
	}
	return nil
}

func (a *App) surfaceHasRoutes(name string) bool {
	for _, m := range a.reg.mounts {
		if m.surface == name {
			return true
		}
	}
	return false
}

func (a *App) isSurfaceActive(s surfaceConfig) bool {
	return s.alwaysServe || s.fallback != nil || s.pprof || a.surfaceHasRoutes(s.name)
}

func (a *App) activeSurfaces() []surfaceConfig {
	var active []surfaceConfig
	for _, s := range a.cfg.surfaces {
		if a.isSurfaceActive(s) {
			active = append(active, s)
		}
	}
	return active
}

func (a *App) validateActiveSurfaces(requireAddr bool) ([]surfaceConfig, error) {
	declared := make(map[string]surfaceConfig, len(a.cfg.surfaces))
	for _, s := range a.cfg.surfaces {
		declared[s.name] = s
	}
	for _, m := range a.reg.mounts {
		if m.surface == "" {
			continue
		}
		if _, ok := declared[m.surface]; !ok {
			return nil, fmt.Errorf("appkit: 模块 %q 在未声明的 HTTP Surface %q 上挂载了路由 %q——请通过 appkit.Surface(%q, addr, ...) 声明",
				m.module, m.surface, m.pattern, m.surface)
		}
	}
	for name, mws := range a.reg.surfaceMiddlewares {
		if len(mws) == 0 {
			continue
		}
		if _, ok := declared[name]; !ok {
			return nil, fmt.Errorf("appkit: 模块 %q 为未声明的 HTTP Surface %q 注册了中间件——请通过 appkit.Surface(%q, addr, ...) 声明",
				mws[0].module, name, name)
		}
	}

	active := a.activeSurfaces()
	for _, s := range active {
		mode := s.effectiveSecurityMode(a.cfg.securityMode)
		if err := validateSecurityMode(mode); err != nil {
			return nil, fmt.Errorf("appkit: Surface %q: %w", s.name, err)
		}
		if err := a.reg.validateRouteSecurityForSurface(s.name, mode, s.pprof); err != nil {
			return nil, err
		}
		if requireAddr && strings.TrimSpace(s.addr) == "" {
			return nil, fmt.Errorf("appkit: Surface %q 的监听地址不能为空", s.name)
		}
	}
	return active, nil
}

func patternTargetsPath(pattern, targetPath string) bool {
	p := strings.TrimSpace(pattern)
	if _, rest, ok := strings.Cut(p, " "); ok {
		p = strings.TrimSpace(rest)
	}
	return p == targetPath
}

func (a *App) surfaceMountsPath(surface, targetPath string) bool {
	for _, m := range a.reg.mounts {
		if m.surface == surface && patternTargetsPath(m.pattern, targetPath) {
			return true
		}
	}
	return false
}

func (a *App) buildSurfaceMux(s surfaceConfig, dry bool) (mux *http.ServeMux, err error) {
	mux = http.NewServeMux()
	if s.probes {
		hreg := s.effectiveHealth(a.reg.health)
		// 若模块已显式挂载自定义 /healthz 或 /readyz，则让位给模块实现，避免 ServeMux 冲突。
		if !a.surfaceMountsPath(s.name, "/healthz") {
			mux.Handle("/healthz", hreg.LiveHandler())
		}
		if !a.surfaceMountsPath(s.name, "/readyz") {
			mux.Handle("/readyz", hreg.ReadyHandler())
		}
	}
	if s.pprof {
		mode := s.effectiveSecurityMode(a.cfg.securityMode)
		guard := func(h http.Handler) http.Handler { return h }
		if mode == SecurityInternalService || mode == SecurityMixed {
			guard = requireService
		}
		mountPprof(mux, guard)
	}
	hasRoot, err := a.mountRoutesIntoMux(mux, s.name, dry)
	if err != nil {
		return nil, err
	}
	if s.fallback != nil {
		if hasRoot {
			return nil, fmt.Errorf("appkit: Surface %q 同时挂载了根路由 \"/\" 与 SurfaceFallback", s.name)
		}
		mux.Handle("/", s.fallback)
	}
	return mux, nil
}

func (a *App) wrapSurface(s surfaceConfig, h http.Handler) http.Handler {
	regMW := a.reg.surfaceMiddlewares[s.name]
	for i := len(regMW) - 1; i >= 0; i-- {
		h = regMW[i].mw(h)
	}
	for i := len(s.middleware) - 1; i >= 0; i-- {
		h = s.middleware[i](h)
	}
	if len(s.operationModules) > 0 || a.reg.protocolEntries[s.name] {
		return a.wrap(h)
	}
	// 与默认监听面一致：identityBoundary 始终包在最外层，保证不可信头与预置主体被剥离。
	return identityBoundary(h)
}

func (a *App) buildSurfaceServer(s surfaceConfig, h http.Handler) *http.Server {
	server := &http.Server{
		Addr:              s.addr,
		Handler:           h,
		ReadHeaderTimeout: s.readHeaderTimeout,
		ReadTimeout:       s.readTimeout,
		WriteTimeout:      s.writeTimeout,
		IdleTimeout:       s.idleTimeout,
	}
	for _, f := range s.httpServerOpts {
		f(server)
	}
	// 与 buildServer 同契约：回调不能替换根 Handler 绕过身份边界与路由守卫。
	server.Handler = h
	return server
}

// BuildHandlers 完成依赖装配、迁移、Setup、安全与契约校验，并构建默认监听面及全部
// 活跃具名 Surface 的 http.Handler，不绑定 TCP 端口、不启动 OnStart 或 ManagedService。
// 适合 httptest 单测直接驱动 App.Handler() 与 App.SurfaceHandler(name)。
// 与 Run/Start/Migrate 互斥（同属一次性消费入口）。
func (a *App) BuildHandlers(ctx context.Context) error {
	if ctx == nil {
		return apperr.InvalidArgument("BuildHandlers Context 不能为空")
	}
	if err := a.claimUse("BuildHandlers"); err != nil {
		return err
	}
	a.reg.health.SetLogger(a.cfg.logger)

	enabled, err := a.enabledModules()
	if err != nil {
		return err
	}
	if err := a.register(enabled); err != nil {
		return err
	}
	if err := a.preflight(false); err != nil {
		return fmt.Errorf("appkit: target=%q 预检: %w", a.cfg.target, err)
	}
	if err := a.reg.resolveAll(); err != nil {
		return err
	}
	if err := a.migrate(ctx); err != nil {
		return err
	}
	if err := a.reg.runSetups(ctx); err != nil {
		return err
	}
	activeSurfaces, err := a.validateRoutes(false)
	if err != nil {
		return err
	}
	a.reg.frozen = true
	a.surfaceState.setRoutes(a.reg.mounts)

	if a.cfg.httpEnabled {
		mux, err := a.buildMux()
		if err != nil {
			return err
		}
		a.surfaceState.setDefaultHandler(a.wrap(mux))
	}
	for _, s := range activeSurfaces {
		mux, err := a.buildSurfaceMux(s, false)
		if err != nil {
			return err
		}
		a.surfaceState.setSurfaceHandler(s.name, a.wrapSurface(s, mux))
		if s.health != nil {
			s.health.SetLogger(a.cfg.logger)
			s.health.SetReady(true)
		}
	}
	a.reg.health.SetReady(true)
	return nil
}

// Handler 返回默认 HTTP 监听面的完整 http.Handler（含 identityBoundary、根中间件与全部路由）。
// 仅在 Start/Run 完成装配或 BuildHandlers 成功后非空；Headless 模式返回 nil。
func (a *App) Handler() http.Handler {
	if a == nil || a.surfaceState == nil {
		return nil
	}
	return a.surfaceState.getDefaultHandler()
}

// SurfaceHandler 返回指定具名 HTTP Surface 的完整 http.Handler（含 identityBoundary、
// 该 Surface 中间件链、AuthScheme 包装器与路由）。
// 仅在 Start/Run 完成装配或 BuildHandlers 成功后非空；未知或未激活 Surface 返回 nil。
func (a *App) SurfaceHandler(name string) http.Handler {
	if a == nil || a.surfaceState == nil {
		return nil
	}
	h, _ := a.surfaceState.getSurfaceHandler(name)
	return h
}

// Handler 返回默认 HTTP 监听面的完整 http.Handler；Headless 模式返回 nil。
func (h *RunningApp) Handler() http.Handler {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.Handler()
}

// SurfaceHandler 返回指定具名 HTTP Surface 的完整 http.Handler。
func (h *RunningApp) SurfaceHandler(name string) (http.Handler, bool) {
	if h == nil || h.app == nil || h.app.surfaceState == nil {
		return nil, false
	}
	return h.app.surfaceState.getSurfaceHandler(name)
}

// Addr 返回默认 HTTP 监听面实际绑定的 TCP 地址（含 ":0" 分配的真实端口）；
// Headless 模式返回 ""。
func (h *RunningApp) Addr() string {
	if h == nil || h.app == nil || h.app.surfaceState == nil {
		return ""
	}
	return h.app.surfaceState.getDefaultAddr()
}

// SurfaceAddr 返回指定具名 HTTP Surface 实际绑定的 TCP 地址；未启动该 Surface 返回 ("", false)。
func (h *RunningApp) SurfaceAddr(name string) (string, bool) {
	if h == nil || h.app == nil || h.app.surfaceState == nil {
		return "", false
	}
	return h.app.surfaceState.getSurfaceAddr(name)
}

// Routes 返回已装配的全部 HTTP 路由只读快照（含默认监听面与全部具名 Surface）。
// 仅在 Start/Run 完成装配或 BuildHandlers 成功后非空。
func (a *App) Routes() []RouteMeta {
	if a == nil || a.surfaceState == nil {
		return nil
	}
	return a.surfaceState.getRoutes()
}

// SurfaceRoutes 返回指定具名 HTTP Surface 的已装配路由只读快照；传 "" 返回默认监听面路由。
func (a *App) SurfaceRoutes(name string) []RouteMeta {
	if a == nil || a.surfaceState == nil {
		return nil
	}
	return a.surfaceState.getSurfaceRoutes(name)
}

// Routes 返回已装配的全部 HTTP 路由只读快照。
func (h *RunningApp) Routes() []RouteMeta {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.Routes()
}

// SurfaceRoutes 返回指定具名 HTTP Surface 的已装配路由只读快照；传 "" 返回默认监听面路由。
func (h *RunningApp) SurfaceRoutes(name string) []RouteMeta {
	if h == nil || h.app == nil {
		return nil
	}
	return h.app.SurfaceRoutes(name)
}

// Surfaces 返回本进程已激活的具名 HTTP Surface 名称列表（按声明顺序）。
func (h *RunningApp) Surfaces() []string {
	if h == nil || h.app == nil || h.app.surfaceState == nil {
		return nil
	}
	return h.app.surfaceState.surfaces()
}

func formatActiveSurfacesLog(servers []*managedHTTPServer) string {
	var parts []string
	for _, srv := range servers {
		if srv.name == "" {
			continue
		}
		addr := srv.boundAddr
		if addr == "" {
			addr = srv.server.Addr
		}
		parts = append(parts, srv.name+"="+addr)
	}
	return strings.Join(parts, ",")
}

// shutdownServers 并行对所有已启动的 HTTP Server 发起优雅关停，返回汇总结果通道。
func shutdownServers(ctx context.Context, servers []*managedHTTPServer) <-chan error {
	done := make(chan error, 1)
	var active []*managedHTTPServer
	for _, srv := range servers {
		if srv != nil && srv.server != nil && srv.started {
			active = append(active, srv)
		}
	}
	if len(active) == 0 {
		done <- nil
		return done
	}
	go func() {
		var (
			wg   sync.WaitGroup
			mu   sync.Mutex
			errs []error
		)
		for _, srv := range active {
			wg.Add(1)
			go func(s *managedHTTPServer) {
				defer wg.Done()
				label := "HTTP"
				if s.name != "" {
					label = fmt.Sprintf("HTTP Surface %q", s.name)
				}
				errCh := make(chan error, 1)
				go func() { errCh <- s.server.Shutdown(ctx) }()
				select {
				case err := <-errCh:
					if err != nil {
						mu.Lock()
						errs = append(errs, fmt.Errorf("appkit: %s 关停: %w", label, err))
						mu.Unlock()
						if closeErr := s.server.Close(); closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
							mu.Lock()
							errs = append(errs, fmt.Errorf("appkit: %s 强制关闭: %w", label, closeErr))
							mu.Unlock()
						}
					}
					// 若回滚/关停抢在 Serve(ln) 登记 listener 之前发生，Shutdown 会直接返回 nil
					// 而不关闭 ln；此处显式补关以确保底层监听套接字已同步释放。
					if s.ln != nil {
						_ = s.ln.Close()
					}
				case <-ctx.Done():
					if closeErr := s.server.Close(); closeErr != nil && !errors.Is(closeErr, http.ErrServerClosed) {
						mu.Lock()
						errs = append(errs, fmt.Errorf("appkit: %s 强制关闭: %w", label, closeErr))
						mu.Unlock()
					}
					if s.ln != nil {
						_ = s.ln.Close()
					}
					if err := <-errCh; err != nil {
						mu.Lock()
						errs = append(errs, fmt.Errorf("appkit: %s 关停: %w", label, err))
						mu.Unlock()
					}
				}
			}(srv)
		}
		wg.Wait()
		done <- errors.Join(errs...)
	}()
	return done
}
