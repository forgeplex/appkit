// Package appkit 是 forgeplex 后端服务的运行时框架。
//
// 设计文档见 docs/DESIGN.md。本包是全框架的稳定面：模块接缝上只出现
// 标准库类型（http.Handler、fs.FS、context.Context）与本仓库内零驱动依赖的
// 小包（health、tx、apperr）。gin、pgx、otel 等第三方类型不得出现在本包 API 中。
package appkit

import (
	"context"
	"fmt"
	"time"
)

// Module 是业务域接入框架的唯一契约。
//
// Register 只做「声明」：Provide 契约实现、Mount 路由、登记迁移/消费者/健康检查/
// 生命周期钩子。任何需要解析依赖的构造必须放进 Provide 的构造函数或 Setup 回调，
// 由装配阶段统一执行——因此模块的注册顺序不影响结果。
type Module interface {
	Name() string
	Register(reg *Registry) error
}

// HookFunc 是生命周期钩子。ctx 在框架关停时被取消。
type HookFunc func(ctx context.Context) error

// 启动阶段：OnStart 钩子按 stage 升序执行，同 stage 按注册顺序。
// 关停时 OnStop 钩子按启动逆序执行：stage 降序、同 stage 注册逆序。
const (
	// StageInfra 用于基础设施（连接池、schema 迁移等）。
	StageInfra = 10
	// StageWorker 用于后台工作者（outbox relay、消费者等）。
	StageWorker = 20
	// StageServer 是框架启动 HTTP 服务器的阶段；模块钩子一般不用。
	StageServer = 30
)

// Event 是跨模块事件的传输形态（经 outbox 发布、经 inbox 去重消费）。
// Payload 是合约仓库定义的事件 schema 的 JSON 序列化。
type Event struct {
	// OmitTenant prevents forwarding the transaction tenant as event routing
	// metadata for a platform-wide event. It never changes SQL authority.
	OmitTenant bool `json:"-"`
	ID         string
	Topic      string
	Payload    []byte
	Meta       map[string]string
}

// EventHandler 处理一条事件。返回错误则投递会被重试，实现必须幂等
// （框架的 inbox 去重只保证「至少一次投递、至多一次生效」协作成立）。
type EventHandler func(ctx context.Context, evt Event) error

// ModuleFunc 把函数适配为 Module，便于在组合根内联轻量模块
// （探针旁路、静态路由、无数据库的最小模式等）。业务域仍应实现完整 Module。
func ModuleFunc(name string, register func(reg *Registry) error) Module {
	return funcModule{name: name, register: register}
}

// BindModuleHTTP 供 System 目标生成器使用，按原有模块顺序附加 HTTP 装配。
// 模块筛选仍由 App 完成。未提供、未启用或限制隐式 HTTP 的模块不会构造
// Handler。attach 回调只登记 Setup，运行时沿用同一 Registry 和生命周期。
func BindModuleHTTP(modules []Module, attach map[string]func(*Registry)) []Module {
	out := append([]Module(nil), modules...)
	for i, owner := range out {
		if nilValue(owner) { // Leave invalid modules for enabledModules.
			continue
		}
		name := owner.Name()
		bind, ok := attach[name]
		if !ok {
			continue
		}
		out[i] = ModuleFunc(name, func(reg *Registry) error {
			if err := owner.Register(reg); err != nil {
				return err
			}
			if reg.httpRestrictions[name] == "" && !reg.selectsHTTP(name) {
				// Reserve this module's registration position. The HTTP dependencies
				// themselves may only be available in its Setup.
				first, at := len(reg.setups), len(reg.mounts)
				bind(reg)
				for j := first; j < len(reg.setups); j++ {
					reg.setups[j].httpSlot = at + 1
				}
			}
			return nil
		})
	}
	return out
}

// WithoutHTTP 供组合根嵌入只通过契约或事件访问的模块。保留原模块名、
// 契约边界、权限目录、迁移、订阅和生命周期，不接入该模块的默认或具名
// HTTP 路由、Surface 中间件及 HTTP 认证方案。不会改变其他模块或监听配置。
// 无默认 HTTP 监听时仍须显式使用 Headless。
func WithoutHTTP(m Module) Module { return restrictHTTP(m, noHTTP) }

// UserQueriesOnly embeds a module whose only HTTP surface is its selected,
// permission-protected GET operations with an explicit user session policy.
// This limits HTTP exposure. It does not constrain SQL, workers or local contracts.
func UserQueriesOnly(m Module) Module { return restrictHTTP(m, userQueries) }

// UserOperationsOnly exposes only selected user operations and explicitly
// selected user protocols. Both require a permission and a session policy.
// Internal RPC and other HTTP mounts stay off this host. Workers,
// local contracts and database privileges are independent of this restriction.
func UserOperationsOnly(m Module) Module { return restrictHTTP(m, userOperations) }

type httpRestriction string

const (
	noHTTP         httpRestriction = "WithoutHTTP"
	userQueries    httpRestriction = "UserQueriesOnly"
	userOperations httpRestriction = "UserOperationsOnly"
)

func restrictHTTP(m Module, mode httpRestriction) Module {
	if nilValue(m) {
		return nil
	}
	name := m.Name()
	return ModuleFunc(name, func(r *Registry) error {
		if !r.registeringModule || r.current != name {
			return fmt.Errorf("appkit: %s(%q) 只能作为独立模块注册", mode, name)
		}
		// Remote 和总线生命周期使用内部归属名，不能被单个宿主模块屏蔽。
		if name == "remote" || name == "appkit-bus" {
			return fmt.Errorf("appkit: %s 不接受保留模块名 %q", mode, name)
		}
		if r.httpRestrictions == nil {
			r.httpRestrictions = make(map[string]httpRestriction)
		}
		if previous := r.httpRestrictions[name]; previous != "" && (mode != noHTTP || previous != noHTTP) {
			return fmt.Errorf("appkit: conflicting HTTP restrictions for %q", name)
		}
		r.httpRestrictions[name] = mode
		return m.Register(r)
	})
}

type funcModule struct {
	name     string
	register func(reg *Registry) error
}

func (m funcModule) Name() string                 { return m.name }
func (m funcModule) Register(reg *Registry) error { return m.register(reg) }

// Subscriber 是事件总线的订阅端最小接口（outbox.DirectBus 实现了它）。
// 通过 Bus 选项注入后，框架在装配阶段把 Registry.Consumer 登记的消费者
// 逐条 Subscribe；有消费者却未注入 Bus 会在启动期报错。
type Subscriber interface {
	Subscribe(topic string, h EventHandler)
}

// ConsumerOptions 配置独立命名消费者的隔离并发与重试预算。
// 仅表达与具体消息中间件无关的语义（NATS JetStream、Kafka、DirectBus 各自映射到对应机制）。
type ConsumerOptions struct {
	// Concurrency 为该消费组的最大并发处理数；<= 0 时沿用总线默认值。
	Concurrency int
	// MaxRetries 为单条消息的最大投递次数（含首次）；<= 0 时沿用总线默认值。
	MaxRetries int
	// AckTimeout 为单条消息的处理确认超时；<= 0 时沿用总线默认值。
	AckTimeout time.Duration
}

// NamedSubscriber 是支持按消费组名称隔离订阅的接口。
// 同一进程内不同 name 的消费者拥有独立的消费进度、并发池与失败重试隔离
// （NATS 映射为独立 Durable，Kafka 映射为独立 ConsumerGroup）。
// 通过 Registry.NamedConsumer 注册了命名消费者时，注入的 Bus 必须实现该接口，
// 否则启动期直接失败（不静默回退到普通 Subscribe）。
type NamedSubscriber interface {
	Subscriber
	SubscribeNamed(name, topic string, h EventHandler, opts ConsumerOptions)
}

// ManagedSubscriber 是需要由 App 托管生命周期的持久化消息总线可选接口。
// 普通 Subscriber（例如 outbox.DirectBus）无需实现。实现后 App 会：启动前
// Connect、以 Worker 运行消费循环、把 Ready 接入 /readyz，并在关停时依次
// Drain 在途消费、等待 Run 退出、最后 Close 连接。
//
// 关停时 Run 的 ctx 会在 Drain 返回后取消；Run 必须随后尽快退出。Drain 必须
// 停止接收新消息并在 ctx 预算内等待在途 handler 完成，不能等待 Run 自身退出。
// Close 应可安全清理 Connect 部分初始化后返回错误的状态。Run 返回非
// context.Canceled 错误会触发应用关停。
type ManagedSubscriber interface {
	Subscriber
	Connect(ctx context.Context) error
	Run(ctx context.Context) error
	Ready(ctx context.Context) error
	Drain(ctx context.Context) error
	Close(ctx context.Context) error
}

// ManagedService 是由 Host 托管的长驻服务。Start 建立资源，Run 在 runCtx
// 下持续工作，Ready 是启动门和运行期就绪检查，必须响应 ctx；Drain 停止接收
// 新工作并等待在途工作。Host 反序 Drain 全部服务后才取消 Run Context，等待
// 全部 Run 退出，再反序调用 Close。Start 一旦被调用，即使返回错误也会调用
// 一次 Close 清理部分初始化资源。
type ManagedService interface {
	Start(ctx context.Context) error
	Run(ctx context.Context) error
	Ready(ctx context.Context) error
	Drain(ctx context.Context) error
	Close(ctx context.Context) error
}

// ServicePolicy 控制 ManagedService 在 Host Ready 后提前退出时的处理。
type ServicePolicy uint8

const (
	// ServiceCritical（零值）表示提前退出会触发 Host 关停。
	ServiceCritical ServicePolicy = iota
	// ServiceOptional 表示记录提前退出，但不自动重启，也不触发 Host 关停。
	ServiceOptional
)

// ManagedServiceFactory 在模块依赖完成解析和 Setup 后调用；可用 Resolve 取得
// 已装配依赖，但不应在构造阶段启动外部资源。
type ManagedServiceFactory func(*Registry) (ManagedService, error)
