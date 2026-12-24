package appkit

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"reflect"
	"sort"
	"strings"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/health"
)

// ErrNotProvided 表示请求的依赖既没有本地 Provide 绑定，也没有 Remote 兜底绑定。
var ErrNotProvided = errors.New("appkit: 依赖未注册")

// Registry 收集模块对系统的全部贡献。Register 阶段只声明，装配阶段统一解析。
//
// 并发契约：Registry 不是并发安全的。全部写入（Provide/Mount/Setup/Consumer 等）
// 只发生在装配期（Register → 依赖解析 → Setup）；装配完成（全部 Setup 与校验
// 之后、HTTP 监听之前）框架将其冻结为只读：此后的写入 panic、对尚未实例化绑定
// 的惰性解析返回错误，而不是静默构造。冻结后的读取（Resolve 已实例化的绑定）
// 安全，可在运行期并发调用。
type Registry struct {
	applicationTasks  map[applicationTask]bool
	httpServices      map[string]*httpService
	protocolEntries   map[string]bool
	protocols         map[string]map[string][]selectedProtocol
	operationSurfaces map[string]string

	userSessions    map[string]sessionPolicy
	confirmers      []confirmer
	operations      map[string]OperationBinding
	contractRoutes  map[string]contractRoute
	publicPeers     publicProxyConfig
	boundOperations map[string]bool
	operationErr    error
	runtimeErr      error
	inspectRuntime  map[string]int // non-nil during declaration-only inspection
	inspectOps      *operationInspection
	needs           []requirement
	settingUp       bool
	bindings        map[bindingKey]*binding
	remotes         map[bindingKey]*binding
	// contributions 使用独立于 binding 的 (type, name) 集合命名空间。
	contributions         map[bindingKey]*binding
	contributionsResolved bool

	// 按当前模块归属筛选，覆盖 Register、构造函数和 Setup 三个声明时机。
	httpRestrictions   map[string]httpRestriction
	mounts             []mountReg
	surfaceMiddlewares map[string][]surfaceMiddlewareReg
	setups             []namedHook
	migrations         []MigrationSet
	consumers          []ConsumerReg
	health             *health.Registry
	starts             []startHook
	stops              []stopHook

	// 权限码声明与端点绑定：声明只在 Register 阶段收集（registered 置位
	// 后拒绝迟到声明），绑定在 Register/Setup 阶段都可能产生（模块内部
	// mux 通常在 Setup 装配），统一在全部 Setup 之后校验 ⊆ 关系。
	permDecls    map[string]permDeclReg
	permBindings []permBinding
	authSchemes  map[string]*authSchemeReg
	authPolicies map[authPolicyKey]authPolicyReg
	registered   bool
	// frozen 表示装配已完成：框架在全部 Setup 与校验之后、监听之前置位，
	// 此后 Registry 只读（见类型注释的并发契约）。
	frozen bool
	// registeringModule 仅在 Module.Register 回调执行期间为 true。
	registeringModule bool
	// startStages 记录每个模块最近一次 OnStart 的 stage，供 OnStop 定序。
	startStages map[string]int
	runtime     *registryRuntime

	// current 是正在 Register/Setup 的模块名，用于归属与报错。
	current string
	// resolving 是解析栈，用于循环依赖检测与报错路径。
	resolving []bindingKey
}

// 空 name 保留给原有的按类型绑定；具名绑定与其完全隔离。
type bindingKey struct {
	typ  reflect.Type
	name string
}

func (k bindingKey) String() string {
	if k.name == "" {
		return k.typ.String()
	}
	return fmt.Sprintf("%s[%q]", k.typ, k.name)
}

type binding struct {
	ctor     func(*Registry) (any, error)
	module   string
	resolved bool
	inflight bool
	value    any
}

type mountReg struct {
	registration int // position during Register, zero when mounted later
	operation    bool
	protocol     bool // selected protocol already projected during preflight
	surface      string
	pattern      string
	handler      http.Handler
	module       string
	security     routeSecurity
	permission   string
	authProvider string
	authScheme   string
	authPolicy   string
}

type namedHook struct {
	httpSlot int // one-based insertion point in the Register phase, zero for an ordinary Setup
	fn       HookFunc
	module   string
}

type startHook struct {
	stage  int
	seq    int
	fn     HookFunc
	module string
}

type stopHook struct {
	stage  int
	seq    int
	fn     HookFunc
	module string
}

type serviceReg struct {
	name    string
	module  string
	policy  ServicePolicy
	factory ManagedServiceFactory
}

type registryRuntime struct {
	workerErr chan error
	services  []serviceReg
}

// MigrationSet 是一个模块声明的数据库迁移：fsys 中的 *.sql 按文件名序应用，
// 且只允许操作 schema 名下的对象（appkit check 校验）。
type MigrationSet struct {
	Schema string
	FS     fs.FS
	Module string
}

// ConsumerReg 是一个模块声明的事件消费者。
type ConsumerReg struct {
	Name    string
	Topic   string
	Handler EventHandler
	Options ConsumerOptions
	Module  string
}

func newRegistry() *Registry {
	return &Registry{
		bindings:           make(map[bindingKey]*binding),
		remotes:            make(map[bindingKey]*binding),
		contributions:      make(map[bindingKey]*binding),
		health:             health.NewRegistry(),
		startStages:        make(map[string]int),
		runtime:            &registryRuntime{workerErr: make(chan error, 1)},
		permDecls:          make(map[string]permDeclReg),
		authSchemes:        make(map[string]*authSchemeReg),
		authPolicies:       make(map[authPolicyKey]authPolicyReg),
		surfaceMiddlewares: make(map[string][]surfaceMiddlewareReg),
	}
}

// guardWritable 拒绝装配完成后的写入。「装配期才写」从注释约定升级为
// 运行时守卫：第一次违反就暴露，而不是等待一次偶发的 data race。
func (r *Registry) guardWritable(op string) {
	if r.frozen {
		panic(fmt.Sprintf("appkit: 装配已完成，禁止 %s（Registry 只读）——"+
			"贡献必须在 Module.Register 或 Setup 阶段声明", op))
	}
}

// IsNilHTTPHandler reports both a nil interface and a typed nil. Generated
// adapters check native fields before any middleware can hide a missing value.
func IsNilHTTPHandler(h http.Handler) bool { return nilValue(h) }

func (r *Registry) mount(pattern string, h http.Handler, security routeSecurity, permission string) {
	r.mountOn("", pattern, h, security, permission)
}

func (r *Registry) mountOn(surface, pattern string, h http.Handler, security routeSecurity, permission string) {
	r.guardWritable(fmt.Sprintf("挂载路由 %q", pattern))
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	if r.httpRestrictions[r.current] != "" {
		return
	}
	r.appendMount(surface, pattern, h, security, permission)
}

func (r *Registry) appendMount(surface, pattern string, h http.Handler, security routeSecurity, permission string) {
	r.mounts = append(r.mounts, mountReg{
		surface: surface, pattern: pattern, handler: h, module: r.current,
		security: security, permission: permission,
	})
}

// Setup 注册一个装配回调：在全部模块 Register 完、依赖图解析通过之后、
// OnStart 之前按注册顺序执行。需要 Resolve 依赖的初始化放这里。执行时不能再追加 Setup。
func (r *Registry) Setup(fn HookFunc) {
	r.guardWritable("注册 Setup")
	if r.settingUp {
		panic("appkit: Setup 阶段不能追加 Setup")
	}
	r.setups = append(r.setups, namedHook{fn: fn, module: r.current})
}

// Migrations 只在 Register 阶段声明本模块的 schema 迁移。
func (r *Registry) Migrations(schema string, fsys fs.FS) {
	r.guardWritable(fmt.Sprintf("声明迁移 %q", schema))
	if r.registered {
		panic("appkit: 只能在 Register 阶段声明迁移")
	}
	r.migrations = append(r.migrations, MigrationSet{Schema: schema, FS: fsys, Module: r.current})
}

// Consumer 声明本模块消费某个 topic 的事件。投递语义见 EventHandler。
// Register 与 Setup 阶段都可登记——框架在全部 Setup 之后统一订阅到 Bus。
func (r *Registry) Consumer(topic string, h EventHandler) {
	r.guardWritable(fmt.Sprintf("声明消费者 %q", topic))
	if !r.allowTask(topic) {
		return
	}
	r.consumers = append(r.consumers, ConsumerReg{Topic: topic, Handler: h, Module: r.current})
}

// NamedConsumer 声明一个独立命名消费组的事件消费者。
// 同一进程内不同 name 的消费者拥有独立的消费进度、并发池与失败隔离
// （NATS 映射为独立 Durable，Kafka 映射为独立 ConsumerGroup）。
func (r *Registry) NamedConsumer(name, topic string, h EventHandler, opts ...ConsumerOptions) {
	r.guardWritable(fmt.Sprintf("声明命名消费者 %q", name))
	name = strings.TrimSpace(name)
	topic = strings.TrimSpace(topic)
	if name == "" {
		panic("appkit: NamedConsumer 的 name 不能为空")
	}
	if topic == "" {
		panic(fmt.Sprintf("appkit: NamedConsumer(%q) 的 topic 不能为空", name))
	}
	if h == nil {
		panic(fmt.Sprintf("appkit: NamedConsumer(%q, %q) 的 handler 不能为 nil", name, topic))
	}
	if !r.allowTask(name) {
		return
	}
	var merged ConsumerOptions
	for _, o := range opts {
		if o.Concurrency > 0 {
			merged.Concurrency = o.Concurrency
		}
		if o.MaxRetries > 0 {
			merged.MaxRetries = o.MaxRetries
		}
		if o.AckTimeout > 0 {
			merged.AckTimeout = o.AckTimeout
		}
	}
	r.consumers = append(r.consumers, ConsumerReg{
		Name:    name,
		Topic:   topic,
		Handler: h,
		Options: merged,
		Module:  r.current,
	})
}

// Health 注册一个就绪检查：任一检查失败时 /readyz 返回 503。
func (r *Registry) Health(name string, c health.Checker) {
	r.guardWritable(fmt.Sprintf("注册健康检查 %q", name))
	r.health.Add(fmt.Sprintf("%s/%s", r.current, name), c)
}

// OnStart 注册启动钩子，stage 见 StageInfra 等常量。
func (r *Registry) OnStart(stage int, fn HookFunc) {
	r.guardWritable("注册 OnStart")
	r.starts = append(r.starts, startHook{stage: stage, seq: len(r.starts), fn: fn, module: r.current})
	r.startStages[r.current] = stage
}

// OnStop 注册关停钩子。执行顺序镜像启动：stage 降序、同 stage 注册逆序。
// stage 取本模块最近一次 OnStart 的 stage（尚无 OnStart 则默认 StageWorker）。
func (r *Registry) OnStop(fn HookFunc) {
	r.guardWritable("注册 OnStop")
	stage, ok := r.startStages[r.current]
	if !ok {
		stage = StageWorker
	}
	r.stops = append(r.stops, stopHook{stage: stage, seq: len(r.stops), fn: fn, module: r.current})
}

// ManagedService 声明一个由 Host 托管的服务。factory 在常规依赖解析与 Setup
// 后调用；ServiceCritical 是默认策略，提前退出会令 Host 关停。仅可在 Register
// 阶段声明；name 在同一模块内必须唯一。
func (r *Registry) ManagedService(name string, policy ServicePolicy, factory ManagedServiceFactory) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return apperr.InvalidArgument("ManagedService name 不能为空")
	}
	if factory == nil {
		return apperr.InvalidArgument("ManagedService %q factory 不能为空", name)
	}
	if policy != ServiceCritical && policy != ServiceOptional {
		return apperr.InvalidArgument("ManagedService %q policy 无效: %d", name, policy)
	}
	if r.registered {
		return apperr.Conflict("ManagedService %q 只能在 Register 阶段声明", name)
	}
	for _, existing := range r.runtime.services {
		if existing.module == r.current && existing.name == name {
			return apperr.Conflict("模块 %q 重复声明 ManagedService %q", r.current, name)
		}
	}
	r.runtime.services = append(r.runtime.services, serviceReg{
		name: name, module: r.current, policy: policy, factory: factory,
	})
	return nil
}

// HealthRegistry 暴露给框架内部（httpserver 装配）使用。
func (r *Registry) HealthRegistry() *health.Registry { return r.health }

// MigrationSets 返回全部已声明迁移（供框架迁移 runner 与 appkit check 使用）。
func (r *Registry) MigrationSets() []MigrationSet {
	return append([]MigrationSet(nil), r.migrations...)
}

// Consumers 返回全部已声明消费者（供 Bus 装配使用）。
func (r *Registry) Consumers() []ConsumerReg { return append([]ConsumerReg(nil), r.consumers...) }

// Provide 注册 T 的本地实现（惰性构造，装配阶段统一实例化并缓存）。
// 同一类型重复 Provide 在启动期报错——契约实现必须唯一。
func Provide[T any](reg *Registry, ctor func(*Registry) (T, error)) {
	reg.guardWritable(fmt.Sprintf("Provide[%s]", typeOf[T]()))
	key := bindingKey{typ: typeOf[T]()}
	if prev, ok := reg.bindings[key]; ok {
		panic(fmt.Sprintf("appkit: %s 已由模块 %q 提供，模块 %q 重复 Provide", key, prev.module, reg.current))
	}
	reg.bindings[key] = &binding{
		module: reg.current,
		ctor:   func(r *Registry) (any, error) { return ctor(r) },
	}
}

// ProvideValue 注册一个现成的值。
func ProvideValue[T any](reg *Registry, v T) {
	Provide(reg, func(*Registry) (T, error) { return v, nil })
}

// ProvideContract 注册契约 T 的本地实现，并在 Provide 处强制应用 wrap——
// wrap 是合约仓库生成的拦截 wrapper（每个方法体内经 contract.Call 获得
// 事务守卫、ctx 防火墙、超时与错误规范化）。经此注册后，Resolve 拿到的
// 永远是已包裹的实现，裸实现进不了 registry（DESIGN §5.3）。
// 非契约类型（模块内部依赖）用 Provide/ProvideValue。
func ProvideContract[T any](reg *Registry, ctor func(*Registry) (T, error), wrap func(T) T) {
	if wrap == nil {
		panic(fmt.Sprintf("appkit: ProvideContract[%s] 的 wrap 不能为 nil（非契约实现请用 Provide）", typeOf[T]()))
	}
	Provide(reg, func(r *Registry) (T, error) {
		v, err := ctor(r)
		if err != nil {
			return v, err
		}
		if nilValue(v) {
			return v, fmt.Errorf("appkit: 契约 %s 构造结果为空", typeOf[T]())
		}
		return wrap(v), nil
	})
}

// Resolve 取 T 的实现：先找本地 Provide，找不到再落到 Remote 绑定；
// 都没有则返回包装 ErrNotProvided 的错误并列出需要它的模块。循环依赖在这里被检测并报出完整路径。
func Resolve[T any](reg *Registry) (T, error) {
	var zero T
	v, err := reg.resolve(bindingKey{typ: typeOf[T]()})
	if err != nil {
		return zero, err
	}
	return v.(T), nil
}

// ResolveOptional 尝试解析可选依赖 T：若 T 未注册（既无本地 Provide 也无 Remote 绑定），
// 返回 (zero, false, nil)；若已注册，则构造并返回 (v, true, nil)，或原样透传构造/传递依赖/循环错误。
func ResolveOptional[T any](reg *Registry) (T, bool, error) {
	var zero T
	v, ok, err := reg.resolveOptional(bindingKey{typ: typeOf[T]()})
	if err != nil || !ok {
		return zero, false, err
	}
	return v.(T), true, nil
}

// MustResolve 是 Resolve 的 panic 版本，供 Setup 回调内使用
// （Setup 里的 panic 会被装配阶段捕获为启动错误）。
func MustResolve[T any](reg *Registry) T {
	v, err := Resolve[T](reg)
	if err != nil {
		panic(err)
	}
	return v
}

func (r *Registry) lookup(key bindingKey) (*binding, bool) {
	b, ok := r.bindings[key]
	if !ok {
		b, ok = r.remotes[key]
	}
	return b, ok
}

func (r *Registry) resolveOptional(key bindingKey) (any, bool, error) {
	if _, ok := r.lookup(key); !ok {
		return nil, false, nil
	}
	v, err := r.resolve(key)
	if err != nil {
		return nil, false, err
	}
	return v, true, nil
}

// 构造函数声明的贡献归提供者所有。嵌套 Resolve 返回后恢复调用方，避免
// 被依赖模块的路由丢失归属，或继承调用方的 HTTP 装配选择。
func (r *Registry) construct(key bindingKey, b *binding) (any, error) {
	if r.inspectRuntime != nil {
		panic("appkit: 依赖检查期间禁止构造服务")
	}
	previous := r.current
	r.current = b.module
	b.inflight = true
	r.resolving = append(r.resolving, key)
	defer func() {
		r.resolving = r.resolving[:len(r.resolving)-1]
		b.inflight = false
		r.current = previous
	}()
	return b.ctor(r)
}

func (r *Registry) resolve(key bindingKey) (any, error) {
	b, ok := r.lookup(key)
	if !ok {
		if key.name != "" {
			return nil, fmt.Errorf("%w: 没有 %s 的实现（模块 %q 需要它）：未注册匹配的 ProvideNamed 或 RemoteNamed 绑定（不会回退到无名绑定）", ErrNotProvided, key, r.current)
		}
		return nil, fmt.Errorf("%w: 没有 %s 的实现（模块 %q 需要它）：目标模块不在 -target 集内且未注册 Remote 绑定", ErrNotProvided, key, r.current)
	}
	if b.resolved {
		return b.value, nil
	}
	if r.frozen {
		return nil, fmt.Errorf("appkit: %s 尚未实例化，且装配已完成、Registry 只读："+
			"依赖构造必须发生在装配期（Setup 回调或构造函数内调用 Resolve）", key)
	}
	if b.inflight {
		return nil, fmt.Errorf("appkit: 依赖循环：%s", r.cyclePath(key))
	}
	v, err := r.construct(key, b)
	if err != nil {
		return nil, fmt.Errorf("appkit: 构造 %s（模块 %q）失败: %w", key, b.module, err)
	}
	if nilValue(v) {
		return nil, fmt.Errorf("appkit: 构造 %s（模块 %q）结果为空", key, b.module)
	}
	b.value = v
	b.resolved = true
	return v, nil
}

func (r *Registry) cyclePath(key bindingKey) string {
	var b strings.Builder
	for _, s := range r.resolving {
		b.WriteString(s.String())
		b.WriteString(" → ")
	}
	b.WriteString(key.String())
	return b.String()
}

// resolveAll 强制实例化全部本地绑定：缺依赖、循环依赖、构造失败都在启动期暴露。
func (r *Registry) resolveAll() (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("appkit: 依赖构造 %v panic: %v", r.resolving, p)
		}
	}()
	for _, key := range sortedBindingKeys(r.bindings) {
		if _, err := r.resolve(key); err != nil {
			return err
		}
	}
	for _, key := range sortedBindingKeys(r.contributions) {
		if err := r.resolveContribution(key); err != nil {
			return err
		}
	}
	r.contributionsResolved = true
	return r.resolveDeclared()
}

func sortedBindingKeys(bindings map[bindingKey]*binding) []bindingKey {
	keys := make([]bindingKey, 0, len(bindings))
	for key := range bindings {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := keys[i].typ.String(), keys[j].typ.String(); a != b {
			return a < b
		}
		if a, b := keys[i].typ.PkgPath(), keys[j].typ.PkgPath(); a != b {
			return a < b
		}
		return keys[i].name < keys[j].name
	})
	return keys
}

func (r *Registry) resolveContribution(key bindingKey) error {
	b, ok := r.contributions[key]
	if !ok {
		return fmt.Errorf("appkit: Contribution %s 未注册", key)
	}
	if b.resolved {
		return nil
	}
	if r.frozen {
		return fmt.Errorf("appkit: Contribution %s 尚未构造，且装配已完成、Registry 只读", key)
	}
	if b.inflight {
		return fmt.Errorf("appkit: Contribution 依赖循环：%s", r.cyclePath(key))
	}
	v, err := r.construct(key, b)
	if err != nil {
		return fmt.Errorf("appkit: 构造 Contribution %s（模块 %q）失败: %w", key, b.module, err)
	}
	b.value = v
	b.resolved = true
	return nil
}

func (r *Registry) runSetups(ctx context.Context) (err error) {
	r.settingUp = true
	defer func() { r.settingUp = false; r.current = "" }()
	// Merge the deferred HTTP groups in one pass. Preserve the relative
	// order of both earlier and later Register calls and ordinary Setups.
	var ordered []mountReg
	next := 0
	for _, s := range r.setups {
		before := len(r.mounts)
		if e := r.runSetup(ctx, s); e != nil {
			return e
		}
		if s.httpSlot > 0 && len(r.mounts) > before {
			// Use ordinals, not indices. Protocol and surface selection can
			// remove arbitrary entries from the middle of the original list.
			start := next
			for next < before && r.mounts[next].registration > 0 && r.mounts[next].registration < s.httpSlot {
				next++
			}
			ordered = append(ordered, r.mounts[start:next]...)
			ordered = append(ordered, r.mounts[before:]...)
			r.mounts = r.mounts[:before]
		}
	}
	if ordered != nil {
		r.mounts = append(ordered, r.mounts[next:]...)
	}
	return r.checkTasks()
}

func (r *Registry) runSetup(ctx context.Context, s namedHook) (err error) {
	r.current = s.module
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("appkit: 模块 %q 的 Setup panic: %v", s.module, p)
		}
	}()
	if err := s.fn(ctx); err != nil {
		return fmt.Errorf("appkit: 模块 %q 的 Setup 失败: %w", s.module, err)
	}
	return nil
}

func typeOf[T any]() reflect.Type {
	return reflect.TypeFor[T]()
}
