# appkit 设计文档

> Go 后端框架，目标：任何业务域拿来即用；用工具链硬约束防止架构漂移；
> 每个业务域独立 repo，由组合 repo（如 psp）装配为完整系统，单二进制与微服务可切换。
>
> 本文档由多轮调研（go-kratos / go-zero / encore.dev / goa / go-kit / ServiceWeaver /
> Grafana Loki / uber-fx / Three Dots Labs DDD 系列 / Stripe 幂等模式等）+ 三个独立设计方案
> 交叉对抗评审后综合而成。

---

## 0. 研究结论（为什么是这个设计）

| 来源 | 吸取 | 拒绝 |
|---|---|---|
| go-kratos | biz/service/data 分层语义、repo 接口倒置 | 约束全靠自觉（官方承认模板不强制） |
| go-zero | 从声明生成装配，`.appkit` 采用类型、服务与操作注解 | 直接加载 `.api` 或再建一条生成链 |
| encore.dev | **逻辑架构与物理部署解耦**、service 边界由编译器强制 | 平台绑定、魔法注解 |
| goa | 生成物与手写代码物理隔离、生成物禁手改 | 又一门 DSL |
| go-kit | 业务逻辑与 transport 严格分离 | 手写样板承载约束（必然被绕过） |
| ServiceWeaver（已归档） | 组件接口 + 部署时决定本地/远程 | **隐藏网络边界**（其失败主因）；全有或全无的侵入性 |
| Grafana Loki | `-target` 模式：同一二进制按配置跑不同模块组合 | — |
| uber-go/fx | Module 化注册、value groups 聚合、lifecycle | 运行时反射 DI 的不透明性（自研轻量版替代） |
| Go 官方 | 极简布局（cmd/ + internal/）、接口放消费方、internal/ 编译器边界 | golang-standards/project-layout 的目录仪式 |

核心洞察：**约束按"不可绕过程度"排序为 编译器 > 代码生成 > 运行时守卫 > lint/CI > 约定**，
每条架构规则都要落在能落的最左层，并诚实标注它落在哪一层（见 §7）。
纪律靠工具和脚手架，不靠 code review 和文档——Uber monorepo 复盘证明统一 lint
挡不住架构漂移，必须有架构级检查；Grab 的答案是代码生成脚手架（Grab-Kit），与 appkit 定位一致。

本仓库群的现状佐证了痛点：ledger 的 `cmd/ledger-api/` 里业务逻辑、handler、metrics
全部堆在 main 包；各 repo 布局互不相同；合约还是手写 markdown。

---

## 1. 仓库拓扑（最重要的决定）

```
github.com/forgeplex/
├── appkit                # 框架：运行时 + CLI + lint 规则集 + CI 模板
├── psp-contracts         # ★ 唯一事实源：contract.yaml + 事件 schema + 错误码
│                         #   发布生成好的 Go module（接口/DTO/wrapper/client/server/事件类型/错误码常量）
├── auth                  # 业务域 repo（appkit new domain 生成）
├── ledger                # 业务域 repo
├── gateway               # 业务域 repo
├── merchant              # 业务域 repo
└── psp                   # 组合 repo：只做 wiring + 配置 + 部署，零业务逻辑
```

**依赖方向（编译器强制，go.mod 可审计）：**

```
        ┌─────────────┐      ┌──────────────────┐
        │   appkit    │      │ psp-contracts/go │   ← 零重依赖的生成 module
        └──────▲──────┘      └────────▲─────────┘
               │                      │
        ┌──────┴──────────────────────┴─────┐
        │   auth / ledger / gateway / merchant   ← 域 repo 之间【禁止互相 require】
        └──────────────────▲────────────────┘
                           │
                      ┌────┴────┐
                      │   psp   │  ← 唯一 import 各域 Module 入口的地方
                      └─────────┘
```

三条铁律（都由编译器/go.mod 层面保证）：

1. **域 repo 之间永不互相 require。** 跨域调用只依赖 `psp-contracts` 里生成的接口类型。
   （这消灭了对抗评审发现的两个致命问题：事件类型放各域导致的 tag 发版死锁 / 循环 require；
   以及"import 对方根包就把对方全部实现和依赖图链进自己二进制"的 MVS 污染。）
2. **契约（接口 + DTO + 事件 + 错误码）只有一个事实源**：psp-contracts。
   Go 类型全部由 contract.yaml / 事件 schema / 错误码注册表生成（`appkit gen`），
   杜绝"Go 接口和契约文档双源真理"漂移——OpenAPI 是从 contract.yaml 派生的
   导出物（文档与消费者验证的输入），不是第二份手写事实。
3. **域 repo 的实现全部在 `internal/`**，对外只暴露一个 `Module()` 入口包，
   且这个入口只被 psp（和本域自己的 cmd/）import。

---

## 2. appkit 框架目录结构

```
appkit/                          # module github.com/forgeplex/appkit
├── go.mod                       # 严格 SemVer；CI 用 apidiff 做向后兼容门禁
├── appkit.go                    # ★ 稳定核心：Module / Registry / App / Provide / Resolve
│                                #   —— 只依赖 stdlib（http.Handler、fs.FS、context），
│                                #   不暴露 gin/pgx 类型，防止框架兼容性被第三方库绑架
├── run.go                       # App.Run：模块装配、-target 过滤、进程 Signal、
│                                #   正序启动/逆序优雅关停；App.Migrate 仅应用迁移
├── host.go                      # App.Start / RunningApp：单次 Host、Wait/Shutdown，
│                                #   ManagedService 生命周期与独立 Run Context
├── security.go                  # HTTP SecurityMode、四类 Mount 路由守卫、
│                                #   identity boundary 与 ServicePrincipal 落点（见 §5.4）
├── worker.go                    # Registry.Worker：长驻后台任务的托管注册
│                                #   （关停等待 + 异常退出上报，见 §8）
├── permission.go                # 权限抽象（★ 根包，零第三方类型）：
│                                #   PermissionDecl 声明收集 / Actor 主体快照 /
│                                #   Require 统一判定（401/403/step-up 矩阵）——见 §5.4
├── bootstrap/                   # ★ 隔离层：域/组合服务 main() 的全部固定装配
│                                #   （配置→遥测→池→总线→模块→运行→反序关停）。
│                                #   用户仓库的 main 只声明"装哪些模块"，
│                                #   装配代码位于 module cache（0444）改不到
├── contract/                    # 跨模块契约绑定：Local/Remote 绑定、进程内拦截器链
│                                #   （ctx 防火墙、超时、错误规范化、span —— 见 §5）
├── callctx/                     # 可穿过 ctx 防火墙的元数据白名单（request/tenant/caller）
│                                #   —— 具名字段而非 map，业务代码无法往里塞东西
├── config/                      # koanf 分层加载 file→env→flag；unmarshal 强类型 +
│                                #   validator 校验，启动 fail-fast；按模块前缀分区
├── health/                      # liveness/readiness 分离注册表；
│                                #   SIGTERM → readyz 返 503 摘流量 → drain → shutdown
├── telemetry/                   # slog + otelslog + OTLP 三信号统一初始化；首启末停
├── httpserver/                  # 根 HTTP 中间件链（RequestID/Recover/AccessLog/OTel）
│                                #   标准库实现，模块接缝只用 http.Handler；
│                                #   模块内部想用 gin 组路由是模块自己的事
├── authn/                       # 验签机制件（OIDC JWKS + 服务 EdDSA JWT）：
│                                #   OIDCVerifier 解析用户 Bearer 令牌 → 注入 appkit.Actor，
│                                #   ServiceVerifier 解析服务间令牌 → 注入 ServicePrincipal。
│                                #   判定不在这，在根包 Require/Mount*
├── apperr/                      # Error{Code, HTTPStatus, Message, Details}
│                                #   RFC 9457 (problem+json) 映射；
│                                #   ★ 错误身份 = 错误码（apperr.Is(err, code)），
│                                #   保证单体/微服务两种模式下错误判定行为一致
├── money/                       # Money(decimal + currency) 领域值对象与共享校验原语
│                                #   （canonical/正/非负 decimal、币种/资产码、精度检查），
│                                #   NUMERIC 持久化走 decimal.Decimal；全系统禁 float 金额
├── refs/                        # 可选的资源引用值与版本化定义：严格 JSON、必填/
│                                #   格式/不可变校验；不含身份、跨域查验或持久化
├── page/                        # 列表端点的分页机制件：?limit 解析校验（畸形 422
│                                #   不静默裁剪）、游标不透明编解码（JSON→base64url）、
│                                #   items+next_cursor 信封、limit+1 多取一行判
│                                #   下一页。机制归框架，排序键/keyset SQL 归域
├── idem/                        # 幂等：Stripe 式 claim 先行（独立事务 INSERT ON CONFLICT
│                                #   占位 in-progress，防双重执行竞态）+ 响应缓存 +
│                                #   同 key 异 payload 422 + recovery point
├── tx/                          # 事务边界的【接口面】：Transactor.Do(ctx, fn)、HasTx(ctx)
│                                #   —— 零驱动依赖，业务包只 import 这个
├── pgtx/                        # tx 的 pgx 实现：tx 藏 ctx、DBTX 取用（有 tx 用 tx 无则 pool）
│                                #   由框架装配注入，业务代码永不 import；
│                                #   租户下沉（NewTenant，事务级 GUC + RLS）也在这——见 §5.5
├── outbox/                      # 同事务 Publish 落表、relay(SKIP LOCKED 轮询)、
│                                #   inbox 消费去重；Bus 接口可插拔：
│                                #   directbus(单库直投 inbox)；NATS/Kafka 驱动在
│                                #   独立仓库 forgeplex/bus（按已发布版本引用）
├── job/                         # 跨副本互斥的周期任务：Postgres advisory lock
│                                #   （不建表、副本崩溃自动放锁），配 Registry.Worker 用
├── audit/                       # 审计钩子：写操作记录 actor/before/after，同事务落库
├── apptest/                     # 契约一致性套件：同一批用例跑过每个绑定（进程内 wrapper /
│                                #   远程 client），比对错误码、返回值、边界语义
│                                #   —— 把"两种部署形态语义一致"从承诺变成可运行断言
├── ruleset/                     # .golangci.yml / .go-arch-lint.yml 模板
│                                #   （由 appkit sync 物化进各 repo，CI 做 drift check）
├── ci/                          # GitHub Actions reusable workflows（域 repo 一行 uses:）
├── cmd/appkit/                  # CLI：
│                                #   new domain <name>   生成域 repo 骨架（-tenant 租户形态，见 §5.5）
│                                #   new system <name>   生成组合 repo 骨架
│                                #   sync                物化/刷新 lint 配置与 CI 引用
│                                #   dev                 go work init/use 全部子 repo
│                                #   check               架构检查（含 SQL 跨 schema 引用扫描）
│                                #   schema              从 db/migrations 派生 schema 文档
│                                #                       与 ER 图（-check 做漂移检查）
└── internal/                    # 框架私有实现（拓扑排序、lifecycle runner、gin 装配等）
    └── metrics/                 # ★ 自动埋点的唯一定义处：指标名与标签集在框架内钉死，
                                 #   业务不参与——指标的成本在基数不在采集（见 §8）

appkit-lint/                     # ★ 独立 module：自研 go/analysis analyzers
                                 #   （独立是为了不把 x/tools 依赖污染进业务依赖图）
                                 #   规则见 §7；经 golangci-lint module plugin 或 vettool 接入
```

## 3. 契约仓库：psp-contracts

```
psp-contracts/
├── ledgerv1/                    # 每个域一个包：yaml 事实源与生成物同目录
│   ├── contract.yaml            # ★ 同步契约事实源：system + methods（path/doc/
│   │                            #   idempotent/request/response）+ 命名 DTO
│   ├── events.yaml              # 事件 schema（topic + payload 字段）
│   ├── codes.yaml               # 错误码注册表（LEDGER_INSUFFICIENT_FUNDS…）
│   ├── service.gen.go           # type Service interface + 传值 DTO
│   ├── wrap.gen.go              # 进程内 wrapper：方法体经 contract.Call（ProvideContract 闭环）
│   ├── client.gen.go            # 远程 client：同一接口 + 幂等方法有界重试（CodeUnavailable）
│   ├── server.gen.go            # HTTP 暴露：与 client 互为镜像的编解码
│   ├── events.gen.go            # 事件类型
│   ├── codes.gen.go             # 错误码常量与 sentinel
│   └── openapi.yaml             # 派生导出：文档 + 消费者验证输入（非事实源，禁手改）
├── authv1/ merchantv1/ gatewayv1/ ...
├── go.mod                       # module github.com/forgeplex/psp-contracts
│                                #   零重依赖（stdlib + appkit 的 contract/apperr/callctx）
└── .github/workflows/           # 生成 drift check + 消费者验证 + tag 发布
```

要点：
- 域 repo 和消费方 require 的是**生成好的 module**（版本锁定），而不是各自本地 codegen——
  杜绝各 repo 生成器版本不同导致的类型漂移。
- **方向是 contract.yaml → OpenAPI，不是反过来。** 初版设想 OpenAPI 手写为源、
  oapi-codegen 消费；落地时反转：契约的核心语义（粗粒度方法形态、幂等声明、
  错误身份 = 错误码）在 OpenAPI 里只能靠扩展字段旁挂，而 contract.yaml 与
  events/errors 同风格、校验报错带行号。openapi.yaml 退为派生导出——
  它用于生成文档和核验调用，契约只在 contract.yaml 中修改。
- 契约变更流程：改 contract.yaml → `appkit gen contract` 重新生成 →
  CI 检查生成物漂移，运行受影响的消费者测试，通过后才能打标签。
- HTTP 形态唯一：全方法 POST + JSON body，错误一律 problem+json。
  契约调用是 RPC 语义而非 REST 资源语义，client/server 编解码因此只有一份约定。
- `version: 1` 永远只表达 Unary；生成 API、调用语义与 OpenAPI 保持兼容。`version: 2`
  显式声明 Unary、Server Stream 或 Bidi Stream，Streaming interface 与 V1 `Service`
  分离，生成至独立 `_v2` 文件。V2 OpenAPI 以 `x-appkit-call-shape` 和
  `x-appkit-stream` 扩展描述方向、cursor 映射和应用终态元数据；V2 Unary 可生成
  HTTP client/server，Server Stream 生成 POST + SSE client/server adapter，Bidi 生成 WSS
  client/server adapter，并复用 `contract.OpenLocal` 的生命周期与有界队列。WebSocket
  Upgrade 前遵守分类路由和认证边界，Upgrade 后不刷新凭证；Host 通过受管 Hub 跟踪
  hijacked socket。Hub/每连接的连接数、应用 data 帧与 payload 速率必须显式有界；
  速率耗尽时使用可取消背压，不静默丢帧。AsyncAPI 不作为首期事实源或输出。
- `contract-check` 仅供手动查看同一 schema version 的差异，不参与发布判定；V2 方法形态、消息字段、
  requiredness、cursor 映射和 terminal event 变化均参与兼容判定。V1 与 V2 之间
  不做隐式迁移；新增方法不能静默扩宽已有生成 interface。

## 4. 业务域 repo（以 ledger 为例，`appkit new domain ledger` 生成）

> **组织原则是 Go 惯用形态，不是 DDD 分层。** 包按"提供什么"命名（`ledger`、`postgres`、
> `http`），不按架构角色命名——`domain/app/adapter/port` 这类包名在 Go 里是反模式
> （包名读不出内容、必然 stutter）。多仓拓扑本身已完成 package-by-feature：
> 一个 repo 就是一个业务域；repo 内部只保留三条**方向性约束**（见下），不叠 DDD 楼阁。
> 参照：Go 官方 modules/layout、Ben Johnson Standard Package Layout。

v2 项目由两份职责分离的输入生成。`.appkit.yml` 决定模块、能力、契约路径和实例。
新域在 `contract/*.appkit` 声明操作和可选的事件入口，宿主在 `http/*.appkit` 选择用户 HTTP 绑定。格式和可运行示例见[受管应用开发](APPLICATIONS.md)。

```text
ledger/
  .appkit.yml                    项目和跨域边界
  contract/ledger.appkit         领域操作
  api/http.gen.md               生成的接口文档
  ledger.go                     生成的模块入口
  cmd/ledgerd/main.go           生成的可执行入口
  internal/module/              生成的依赖绑定、资源装配和注册
  internal/http/                生成的请求绑定与响应投影
  internal/inbox/               按声明生成的事件入口
  internal/ledger/              手写用例、输出与领域接口，生成 Service 定义与输入
  internal/postgres/            手写 Store 和 Writer 的方法，框架生成执行器接线
    sqlc/                       从查询和迁移或快照生成
  internal/remote/provider.go   仅在远程绑定时解析配置及凭据
  db/migrations/                仅追加
  db/queries/                   业务 SQL
  contract/                     可选的独立契约模块
```

无库域没有数据库目录或写入能力。框架不知晓领域实体、业务规则、金额口径或业务幂等键。

三条方向性约束（等价于 DDD 分层想保证的全部东西，但包更少、名字是 Go 的）：

1. `internal/ledger` **零 infra import**——纯业务，单测不需要 mock 泛滥；
2. **pgx/sqlc 只出现在 `internal/postgres`**——"repo 层外无 SQL"；
3. `internal/http`、`internal/inbox` **不得 import `internal/postgres`**——
   transport 必须经 ledger 包的接口走业务逻辑，不能抄近路。

Go 惯例细节：`ledger.Service` 是具体 struct（accept interfaces, return structs），
http 包直接依赖它，不为它预备接口；接口只出现在真正需要第二实现/测试替身的地方
（Store、外部渠道、外域契约）。

文件与子包怎么长（约定级，见 §7）：**按功能，不按层**。文件以功能名词前置成簇
（`account.go` 类型与不变量、单个操作使用 `usecase_getaccount.go` 和 `usecase_getaccount_test.go`），
`ls` 就按功能读得出结构；`service.go` 只留 Service 本体与公共件。域真的大了再把功能
拆成**嵌套在业务包下**的子包（`internal/ledger/account`），父包留共享词汇，每个子包
声明自己的窄 Store 接口、由 `internal/postgres` 一个结构体全部实现。两条禁令：
不按层拆（`internal/ledger/model|service|repo` 是 DDD 楼阁回魂，包名读不出内容、
必然 stutter）；不拆成平级包（`internal/account` 与 `internal/ledger` 平级会逃出
上面三条约束的机检——depguard、go-arch-lint 与 `appkit check` 都按
`internal/ledger/**` 圈定业务包，平级包里 import `net/http` 不会有任何告警）。

## 5. 组合 repo（psp）与组合机制

组合仓在 `.appkit.yml` 选择已发布域与启动资源，按版本在 `go.mod` 引用各域根模块。
应用生成器唯一维护 `cmd/<system>/main.go`。手写范围限于配置、部署、测试和声明启用的远程配置适配点。
业务路由、业务 SQL 和跨域编排归发起域。

### 5.1 根包核心边界（只依赖 stdlib）

`Module` / `Registry` / `Provide` / `Resolve` 是根包稳定核心。此处为完整性展示的
`Headless` 与 Contribution API 按 ADR-0047 §8 仍属实验性，不自动进入 v1.0 稳定面；
`App.Start` 和新 Host Profile API 同样未自动提升为稳定面；
配置、CLI、manifest、生成物及迁移的候选承诺见 [STABILITY.md](STABILITY.md)。

```go
// appkit.go
type Module interface {
    Name() string
    Register(reg *Registry) error
}

// Registry —— 模块向系统贡献能力（fx value groups 思想，手写实现，无反射魔法）
func Provide[T any](reg *Registry, ctor func(*Registry) (T, error)) // 注册契约实现（惰性构造）
func Resolve[T any](reg *Registry) (T, error)                       // 取依赖；启动期缺失 fail-fast、循环依赖报错
type Contribution[T any] struct { Name, Module string; Value T }                    // 实验性，见 ADR-0047 §8
func Contribute[T any](reg *Registry, name string, ctor func(*Registry) (T, error)) // 实验性：注册扩展集合条目
func ResolveContributions[T any](reg *Registry) ([]Contribution[T], error)           // 实验性：Setup 中读确定性快照
func Security(mode SecurityMode) Option                              // HTTP 身份边界模式，Run 必须显式选择
func WithoutHTTP(m Module) Module                                    // 宿主不装配该模块的 HTTP 层，保留契约、事件和生命周期
func Headless() Option                                               // 实验性：不启用业务 HTTP；声明路由或 pprof 时启动拒绝
func DisableMigrations() Option                                       // 未启用迁移 capability 时拒绝有迁移的模块
func (r *Registry) MountPublic(pattern string, h http.Handler)       // 明示公开路由
func (r *Registry) MountAuthenticated(pattern string, h http.Handler)// 需用户主体
func (r *Registry) MountPermission(pattern, code string, h http.Handler) // 需用户权限码
func (r *Registry) MountInternalService(pattern string, h http.Handler) // 需已验服务主体
func (r *Registry) Mount(pattern string, h http.Handler)             // 向后兼容；只在 disabled 模式允许未分类
func (r *Registry) Permissions(decls ...PermissionDecl)             // 声明本模块权限码（仅 Register 阶段，§5.4）
func (r *Registry) Require(code string, h http.Handler) http.Handler // 内部 mux 低层绑码；根路由优先 MountPermission
func (r *Registry) Migrations(schema string, fsys fs.FS)
func (r *Registry) Consumer(topic string, h outbox.Handler)
func (r *Registry) Health(name string, c health.Checker)
func (r *Registry) OnStart(stage int, fn func(context.Context) error) // OnStop 自动逆序
func (r *Registry) ManagedService(name string, policy ServicePolicy, factory ManagedServiceFactory) error
```

`App.Run` 是拥有进程信号的入口；`App.Start` 不拥有 OS Signal，返回 Ready 后的
`RunningApp`，由调用方 `Wait`/`Shutdown`。`Run`、`Start`、`Migrate` 互斥消费同一 App
实例。ManagedService 的 Host 关停顺序是全体反序 Drain、取消 Service Run Context、
等待全体 Run 退出、全体反序 Close；普通 `Worker` 与 `ManagedSubscriber` 保持各自现有
语义，不隐式升级为 ManagedService。

`appkit.host.managed_service.state` 是 ObservableGauge，表示当前进程中每个已解析
ManagedService 实例的生命周期状态数量，按稳定的 module/service 名与固定 state 枚举
聚合，不含 Host/实例 ID。`created` 表示 factory 已解析，`starting` 表示调用 Start，
`running` 表示 Run 已启动，`ready` 表示 Ready 检查通过；启动或运行期失败进入 `failed`
且该状态在清理后仍保留；正常关停依次经过 `draining`（调用 Drain）、`stopping`
（Drain 全部结束、开始取消 Run Context）和 `stopped`（Close 成功）。Host 尚未调用某实例的
Start 就发生回滚时，其状态为 `not_started`。该 gauge 是生命周期状态计数，不是活跃连接数、readiness
判定或健康检查；它只观察 Host 已有的生命周期转换，不参与启动、错误传播和关停决策。

Contribution 使用独立于普通、具名与 Remote binding 的 `(reflect.Type, name)` 集合
命名空间。同类型同名在 Register 阶段失败，不同类型可同名；启动解析先完成普通
binding，再按类型身份和 name 稳定 eager 构造每项一次，并记录来源 Module。
`ResolveContributions[T]` 只在统一解析完成后可用（例如 Setup），返回按 name 排序的新
切片；构造器只依赖普通 Registry binding，不能读取尚未完成的 Contribution 集合。
名称只用于组装，不是租户、权限或隔离边界。

新的 `bootstrap.Core` 把进程资源和工作负载入口与旧完整 Profile 分开：

| 调用 | 含义 | OS Signal 所有权 |
|---|---|---|
| `Core.Start(ctx)` | Embedded；返回 Ready 后的 `RunningProfile` | 调用方，无框架 handler |
| `Runner.Run(ctx)` | 进程 Runner；阻塞至 Host 结束 | Runner 注册一次并桥接到 Host |
| `Core.Execute(ctx, fn)` | One-shot；Ready 后运行一次函数并关停 | 调用方 Context，无框架 handler |

`ProfileOptions.Capabilities.BusinessHTTP`、`PostgreSQL`、`Bus`、`Migrations` 是显式开关；
零值 Headless 不加载/校验业务 HTTP SecurityMode，也不创建数据库或 Bus。Probe-only 是
独立 Listener，只复用 Host 健康注册表的 `/healthz`、`/readyz`；默认绑定 loopback，非
loopback 必须同时提供网络边界确认与认证 middleware。Host `Readiness` 同时提供进程内
查询能力。Core 初始化 Telemetry 后才创建可选基础设施，清理栈按逆序执行，因此
Telemetry 最后关闭；每项清理失败后仍继续，并用 `errors.Join` 保留错误。`Core` 本身不
安装 OS Signal Handler；只应由独立的进程级 `Runner` 注册一次，不能再叠加 `App.Run`。

### 5.2 组装

每个程序只有一个生成的 `entry.Main`。生成器在构建时从模块资源声明选择
`entry.HTTP` 或 `bootstrap.Postgres`。只生成无库模块时不会引入 pgx 或 Outbox。
运行时 `Target` 决定注册哪些模块。显式全量程序保留编译依赖并集。

注册时，生成代码用 `DeclareDependency` 记录必需、可选与具名依赖。服务提供者用
`ProvideContract` 或具名版本，消费方按类型和实例名使用 `s.deps`。命中的本地实现优先，
否则构造已声明的远程客户端。注册结束后先按操作预检，再解析。可静态判定的缺失不触发迁移。
仅迁移不构造服务或执行 Setup。嵌入的 `BuildHandlers` 保留迁移和 Setup，不订阅或监听。
启动在 Setup 后重新验证消费者和路由。完整生命周期见[宿主设计](adr/0047-app-host-and-streaming.md)。

### 5.3 进程内调用 ≠ 裸方法调用（ServiceWeaver 的教训，反向落地）

跨模块契约调用（本地或远程）统一经过 `contract.Call`——**与远程语义对齐的拦截器链**。
拦截器的落点是合约仓库生成的 wrapper/client 的方法体：`appkit gen contract` 从
contract.yaml 生成同一接口的进程内 wrapper 与 HTTP client，方法体内都调
`contract.Call`；`appkit.ProvideContract` 在 Provide 处强制应用 wrapper，使裸实现
进不了 registry。examples/greeter 的 greetapi 就是全生成的最小实例。拦截器链：

1. **ctx 防火墙**：剥离事务（pgtx）与请求作用域值，只保留 trace、deadline、白名单元数据。
   —— 修复对抗评审发现的致命问题："ctx 隐式事务在进程内跨模块调用时静默泄漏，
   单体里跨模块共享事务默默能跑，拆成微服务当场爆炸"。
2. **运行时守卫**：若调用发生时 `pgtx.HasTx(ctx)` 为真 → 直接返回错误（事务内禁跨模块调用；
   静态分析对这条规则只能"提高绕过成本"，运行时守卫才是真正可执行的）。
3. **协作式超时 + 错误规范化**：错误一律折叠为 apperr，错误身份是错误码——
   `apperr.Is(err, ledgerv1.CodeInsufficientFunds)` 在单体（原始错误）和
   微服务（RFC 9457 反序列化重建）两种模式下行为完全一致。发起时 ctx 已取消/
   超时的调用在进 fn 前就失败（`CodeUnavailable`）：跨网络时这种调用本来就发不
   出去，而进程内实现完全可能不看 ctx 照常成功——不挡住，两种形态就此分叉。
   timeout 只通过 deadline 传播给 fn，`Call` 不会用 goroutine+select 强杀同步实现；
   忽略 ctx 的实现可能迟到返回，调用方必须把结果视为成功或未知并依赖幂等键、
   业务查询/对账收敛，不能把本地等待超时误当成没有副作用。
4. **观测**：跨模块调用产生与 RPC 同名的 span/metric，两种模式下监控视图一致。

这四条是**框架的承诺**，而承诺需要被验证：`apptest.Conform` 让同一批用例分别
跑过进程内 wrapper 与远程 client，比对错误码、返回值与上述边界语义。手写 client
漏了 `contract.Call`、两侧 DTO 的 json key 对不上、领域错误在 problem+json 往返后
换了码——这些都只在真正拆分部署的那天才暴露，除非有一条一致性测试提前把它逼出来。

流式调用使用独立的 `contract.Stream` / `contract.ClientStream` 与 `OpenLocal`，
不复用 Unary `Call` 的 5 秒 timeout，也不改变上述 Unary 拦截器链。Stream 配置
必须明确最大时长、Close 等待预算和每方向队列上限；正的 idle timeout 可选。每个
操作 Context 只取消一次 Send/Recv/CloseSend 等待，根 Context、最大时长、idle timeout 或
Close 才决定整条 Stream 的终态。Local Handler 的同步 Open 校验失败表示未建连；
建连后 Handler 错误由 Recv 稳定返回，成功结束为 `io.EOF`，应用终态仍由 DTO 表达。
`contract/streamtest` 的测试套件接收 Adapter 的 Open 函数与测试 Handler，复用值、
顺序、背压、取消、错误、EOF、Firewall 与 Close 断言；本地实现由 `OpenLocal` 运行，
HTTP server adapter `httpserver.NewSSEHandler` 通过 `OpenLocal` 复用这些本地生命周期，
并额外锁定 POST + SSE wire 行为、flush、deadline、慢写背压、断连与 Host drain。
该 Adapter 不扩展当前 V1 contract 生成器，也不声称 SSE 是双向流。按 ADR-0047 §8，
这组新 API 在明确提升前保持实验性。

跨模块一致性只有两条路：**同步契约调用**（视为可失败、须幂等）或 **outbox 事件**。
禁止：跨模块共享事务、跨 schema JOIN、传指针。

### 5.4 HTTP 信任边界、鉴权与权限

HTTP 面先回答「这个进程信任哪种主体」，才能谈权限。`App.Run`
要求通过 `appkit.Security` 显式选择模式；`SecurityUnspecified` 是拒绝
启动的零值，不是匿名默认。`App.Migrate` 不监听 HTTP，故不受此限制。

| 模式 | 信任面 | 允许的根路由分类 |
|---|---|---|
| `disabled` | bootstrap 的 `env=dev`，或直接构造 App 的测试 | 不校验分类，旧 `Mount` 仍可用 |
| `user_facing` | 用户令牌 | Public / Authenticated / Permission |
| `internal_service` | 服务凭证 | Public / InternalService |
| `mixed` | 用户令牌 + 服务凭证 | 四类全部 |

四类根路由分别由 `MountPublic`、`MountAuthenticated`、`MountPermission`、
`MountInternalService` 表达。公开是显式安全决策，而不是「忘了包鉴权」的
剩余状态。Register 和 Setup 都可挂路由；所有 Setup 完成后、构建 mux/监听
之前，Registry 统一检查未分类路由与模式冲突。内建 `/healthz` 和
`/readyz` 是框架自有的隐式 Public 路由。

框架统一把 `identityBoundary` 强制放在用户可配中间件的
最外层。每个入站请求先清空 ctx 里预置的 `Actor` / `ServicePrincipal`、
`callctx` 的 TenantID / Caller，再删除 unsigned `X-Tenant-Id` / `X-Caller` /
`X-Merchant-Id`；只保留不授权的 request id。边界内的验证中间件才能从
签名凭证重建主体与委托范围。`HTTPServer` Option 也不能替换这条根
handler：构建服务器后框架会强制恢复它。

这道边界的信任根仍是组合根代码：配置的 Middleware 在边界内执行，它可以
合法地注入验过的 principal，也可因错误实现而信任 unsigned header 或短路
`next`。Registry 分类是运行时守卫，不是对恶意 wiring 的沙箱；bootstrap 收走
标准装配，是降低这个信任面的主要手段。

bootstrap 从 `security.mode` 读模式，并对部署配置再收紧一层：`disabled`
仅 `env=dev`；`user_facing` 必须配置 `security.oidc` 或注入 `SecurityOptions.UserVerifier`，
然后自动挂 OIDC 用户验签。`internal_service`
需要 `security.service` 或 ServiceVerifier；`mixed` 需要两类配置。
服务 JWT 验证 iss/aud/sub/exp/iat/kid、互斥类型与最长生命周期，委托默认拒绝。
配置缺失或无效仍 fail-closed，不接受「内网就算可信」作为替代。`-migrate`
因不启 HTTP，豁免模式与凭证配置。详细配置与轮换见 [SERVICE_AUTH.md](SERVICE_AUTH.md)。

pprof 也纳入同一矩阵：`user_facing` 与 `Pprof` 同时出现就在启动期
拒绝；`internal_service` / `mixed` 中每个 `/debug/pprof/*` handler 都包上
InternalService guard。`disabled` 下它无 guard，只用于 bootstrap `env=dev` 或
直接 App 测试。启用 internal/mixed 的 pprof 必须同时配置有效服务验证器。

鉴权是每个系统都要、但语义人人不同的一块。框架的切法是**机制与语义分离**：

- **语义归提供方**（如 rbac 域）：角色模型、通配匹配、令牌签发、挑战动作
  （TOTP/MFA）的验证——这些是产品决策，换一家就全换；
- **机制归框架**：声明收集、绑定校验、判定矩阵、证明验签——每个系统长得
  一样，写进 N 个域就是 N 份会漂移的样板。

这层抽象之前有两个结构性洞：端点绑码拼错要到运行时 403 才暴露（绑定字符串
不在任何校验视野里）；权限目录的完整性靠组合根记得手工全量注入，漏了启动
失败——脆弱环节。现在两者都由装配期校验收口。

**声明（仅 Register 阶段）**：`reg.Permissions(decl)` 声明本模块的权限码，
`Challenge: true` 标记高危码。声明只允许 Register 阶段（迟到 panic），因为
汇总在 Setup 期就要被消费——提供方（rbac）的 SyncCatalog 从
`reg.PermissionDecls()` 读**全应用目录**同步落库。目录完整性从「组合根记得
注入」变成「各域自声明」，组合根这个环节退役。

**绑定（Register/Setup 两阶段皆可）**：根路由用
`reg.MountPermission("DELETE /files/{id}", "files:delete", handler)` 一次表达
分类与权限码。`reg.Require` 保留给模块内部 mux 做低层绑码，但 mux
挂到根时仍须选一个 `Mount*` 分类。模块内部 mux 通常在 Setup 期装配，
所以两个阶段都收；全部 Setup 跑完后框架统一校验**绑定 ⊆ 声明**——
拼错的码在监听之前曝光（报错点名模块与码），而不是等到运行时 403。
跨模块绑码合法（gateway 绑别域的码）。

**Actor（主体快照）**：验签中间件注入 ctx 的主体最小形态
`{UserID, TenantID, Perms []string, StepUpAt}`。判定永远是**集合包含**
（`slices.Contains(Perms, code)`）：通配等匹配语义归提供方，在**签发侧**
展开为精确码再进令牌。快照模型的代价是权限变更要等令牌过期才生效；换来
判定零远程调用、零每请求查库，且判定语义不依赖任何提供方——换 rbac 时
框架与全部业务域代码零改动。

**判定矩阵（框架统一，错误身份是错误码）**：

| 请求状态 | 响应 |
|---|---|
| 无 Actor / UserID 空（未认证） | 401 `UNAUTHENTICATED` |
| 已认证、Perms 不含该码 | 403 `PERMISSION_DENIED`（detail `required`=码） |
| 持 Challenge 码、证明缺失或超过 5 分钟 | 403 `STEP_UP_REQUIRED` |
| 其余 | 放行 |

**验签（authn 包，机制件）**：`authn.NewOIDCVerifier(opts)` 解析 OIDC Bearer
访问令牌（多 Realm JWKS 验签与 iss/aud/exp 校验），
全部过验后注入 Actor。无 Authorization 头原样放行（判公开与否是
`Mount*` guard 的职责——只有 Public 是合法匿名状态）；**有头但验不过
必须 401**：坏凭证是攻击不是匿名，静默降级会掩盖问题。内建 `/healthz` /
`/readyz` 是特例：即使夹带坏 Authorization 也旁路验签，探针只表达存活/
就绪状态。依赖方向单向：authn → 根包，组合根经 `security.oidc` 或
`SecurityOptions.UserVerifier` 挂链，根包不 import authn。

需要旧版签名公钥迁移或多 IdP 过渡时，`OIDCVerifier` 支持配置多个 Realm；
物理/平台级数据隔离由独立部署实例承担，框架不在同进程内按分区切 schema。
旧版自签 Ed25519 用户验签入口（`authn.Middleware` / `authn.MultiIssuer`）
已移除，用户面统一走 OIDC。

**claims 布局 = 提供方契约**（照此签发即可写出第二个提供方、平替 rbac）：

```
访问令牌（Authorization: Bearer）：iss · sub（必填）· exp（必填）· tid（可选）· perms []string（精确码）
step-up  （X-Step-Up）           ：iss · sub（须与访问令牌一致）· exp · purpose="step-up" · iat（证明时刻）
```

**step-up 谁验什么**——三段分工：提供方验**挑战动作**（用户真的过了
MFA/TOTP），过了签一枚 step-up 令牌；框架 Authn 验**证明**（签名、iss、
sub 与访问令牌一致、purpose、exp），取 iat 进 `Actor.StepUpAt`；框架
Require 验**策略**（该码是否标了 Challenge、证明是否新鲜）。挑战的**消费方
是客户端**不是模块：Require 在单请求内联返回 403 `STEP_UP_REQUIRED` →
客户端引导用户完成挑战 → 带 `X-Step-Up` 头重试同一请求。无广播、无消费
注册——check 是中间件，不是事件。

拆分部署时每个用户面服务自挂 Authn（Authorization/X-Step-Up 头本来就在线路上，
下游不靠上游「帮忙认证过了」）；Actor 不进 `callctx` 白名单，也不该进。
纯服务面和 mixed 使用独立服务 JWT；生成的 `NewSecureClient` 强制 HTTPS 与
显式凭证 provider，不自动转发用户 Actor 或令牌，不得用 unsigned 传播头替代。

### 5.5 租户隔离：三种形态，机制归框架、语义归域

租户是多租户系统都要做、但不做约束就会每个域长出自己一套的一块——不是
风格漂移问题，是安全问题：漏一条租户 WHERE 是**静默跨租户泄漏**。切法与
鉴权（§5.4）同构——**机制归框架，语义归域**：

- **语义归域与 rbac/identity**：租户模型（扁平/层级）、生命周期（开通/
  冻结/注销）、目录表、配额——产品决策，框架不预设；
- **机制归框架**：租户身份的**来源唯一化**（严格 HTTP 边界先清空
  unsigned 头与 ctx，authn 再从已验令牌 tid 焊入 callctx）与**存储层强制**
  （RLS，漏 WHERE 从泄漏变成查不到行/写入被拒）。

两种形态，`appkit new domain` 一次选定：

| 形态 | 生成 flag | 隔离方式 | 适用 |
|---|---|---|---|
| plain | （默认） | 单域独占 schema，无行级多租户 | 域本身就是独占的 |
| tenant | `-tenant` | 单 schema，行级（RLS） | 租户共享同一份数据模型，量级单库可容 |

如需按运营方/环境物理隔离数据，通过独立部署实例 + 独立数据库（而非同进程内的
SaaS schema partition）承担，域代码保持单 schema 简单模型。

tenant 形态的机制四件（全部在 `pgtx`，DDL 库函数是唯一事实源）：

1. **身份焊接**（信任边界 + authn）：最外层先删除 `X-Tenant-Id`、
   清空 ctx 的 TenantID；验过的令牌 `tid` 再焊入 callctx。无 `tid`
   就是无租户，不能用 unsigned header 补上。未认证公开端点同样看不到
   该头，本就不应读写租户数据。
2. **GUC 下沉**（`pgtx.NewTenant`）：每次 `Do` 开事务后把租户身份落成
   事务级 GUC `app.tenant_id`（`set_config(..., true)`，连接归池即净）；
   无租户则不设——基础设施表（outbox/idem/audit）的 relay、claim 不带
   租户，不能被强租户卡死。策略函数 `appkit_current_tenant()` 在 GUC
   缺失时 RAISE（42501）而不是匹配零行：事务外直查业务表响亮失败，
   「查询成功但什么都看不见」才是危险形态。
3. **RLS 策略**（`pgtx.TenantPolicySQL`）：ENABLE + **FORCE** + 隔离策略
   （USING/WITH CHECK 都比对 tenant_id）+ 读全部策略（见 4）。FORCE 必须有：
   应用角色通常就是表主，不 FORCE 则 RLS 对它是装饰；WITH CHECK 拦住「把
   别家的 tenant_id 写进去」。策略里的函数调用包在标量子查询里
   （`tenant_id = (SELECT f())`）：整条语句只求值一次，而不是在逐行过滤的
   计划里逐行调 plpgsql。输出可重复应用（策略先 DROP IF EXISTS）：升级后
   在新迁移里再调一次即刷新。

   `pgtx.VerifyTenantRLS` 和 `pgtx.VerifyTenantIsolation` 执行同一套严格检查，包括策略、上下文函数定义、覆盖范围和角色。存量手写宿主可为共用表显式声明 `TenantExempt`。v2 租户目标由生成器加入 `TenantTarget`，即使尚无业务表也拒绝特权身份，同时核验登录角色、列和前缀索引。新增租户表仍须应用完整策略。
4. **读全部模式**（`tx.WithReadAllTenants`）：跨租户的管理面读路径——运营看
   全部商户的订单、全局搜索、总览看板——在用例里过了跨租户权限码之后打
   标记再 `Do`，事务落第二个 GUC `app.tenant_scope=all`，策略
   `tenant_isolation_read_all` 只对 SELECT 放开全部行；写入仍走隔离策略，
   永远只能落当前租户（"写全部"不存在——代某租户写要显式 `callctx.With`
   切到目标）。三条边界是刻意的：标记是进程内 ctx 值、不进 callctx（防火墙
   剥掉、事件不带，「读全部」不跨边界传播）；开关走独立 GUC、不走租户值那条
   通道（否则一枚 tid 取特殊值的令牌就是全库可读）；标记须在最外层 Do 之前
   打，嵌套 Do 内切换报错（SET LOCAL 延续到整个事务，savepoint 内切等于
   静默扩权）。无租户 + 读全部是合法形态（系统级跨租户批处理）：策略函数
   此时返回 NULL 而非 RAISE，读靠 read_all 策略放行，写的 WITH CHECK 比对
   NULL 恒不成立。

诚实标注的洞：组合根可配 Middleware 仍是受信代码，若它在边界内重新
信任 unsigned 头，框架不是恶意 wiring 的沙箱；superuser 绕过靠 Setup 期
角色检查兜住（运行时 RLS 挡不了 superuser，这是 Postgres 语义）；schema 文档如实渲染 RLS DDL
（策略被删/FORCE 被摘，漂移检查跟着变红），未 ENABLE 的「装饰态」点名
而非装作没有。

逃生舱不进 API：跨租户批处理逐租户 `callctx.With` + Do；
迁移内跨租户回填在同一文件里先回填后挂 policy（DDL 顺序自控）。

## 6. 普通 JSON 命令的请求路径

| 阶段 | 责任 |
|---|---|
| 宿主 | 清洗身份，按统一顺序执行请求 ID、恢复、日志、追踪、身份验证和路由授权 |
| 生成的适配器 | 限制并解析声明输入。把同一份输入交给当次对象授权和 HTTP 回放逻辑 |
| 具体 Service | 读取用例经本域 Store。写用例由生成方法接收 `Writes`，执行领域函数 |
| 持久化适配器 | 查询经只读 `View`。命令用 `sqlc.New(w.db)`，业务唯一性、Outbox 与审计同事务提交 |
| 响应与重复投递 | 只投影声明字段。回放不能替代业务去重。Inbox 将去重记录与同一写用例置于一个外层事务 |

## 7. 约束落地对照表（诚实分级）

> 原则：能左移就左移；标不到"不可绕过"的，诚实标为"提高绕过成本"。
> 强度记号：★ 绕不过｜▲ 提高绕过成本｜✗ 尚未落地（写在这里是为了不假装它已生效）。

| 规则 | 落点 | 强度 |
|---|---|---|
| System 自有 HTTP | 同一 HTTP 模型解析域操作、本地方法与已发布协议。目标选择模块和监听面，生成器读取唯一的 NewHandler，通过 Module 与 Registry 装配。受管入口禁止直接调用生成的注册函数 | ★ Go 编译器检查构造与方法类型。▲ 生成检查声明、静态路由冲突、访问方式和字段来源，AK002 检查源码注册。运行时按模块启用和配置判定，需回放各目标的实际路由与顺序 |
| [HTTP 响应与 OpenAPI](HTTP_RESPONSES.md) | 类型、字段注释、权限和响应分支共用解析结果。普通信封保留默认语义，显式响应声明约束状态码、响应头和结构 | ▲ 生成与运行时校验。原生处理器须在测试中检查真实响应。文档不证明接口实际启用、事件内容、连接生命周期或消息顺序 |
| 已有域协议的选择 | 用根模块版本和校验和识别生成的公开与签名协议，按整个命名处理器选择。沿用操作监听面和装配前后两次预检 | ▲ 校验模块、模式、监听面和访问参数，保留原处理器。处理器名在生成期核验。用户操作、探针和内部 RPC 不接受协议引用。自定义业务回调的行为仍需测试 |
| 手写注册检查 | `AK002` 与生成物检查按 Go 语法树定位手写注册及方法值。宿主在 `http/*.appkit` 声明处理器和域协议。只读盘点保留包装调用、动态转交及独立 mux 的候选位置和检查建议 | ▲ 静态检查。transport 中同名方法即使原样转交路径与访问参数也会报错，业务装饰应使用 `@middleware`。选择器同名可能误报，无法证明运行期开关、转交行为或全部间接调用 |
| 领域与实例 HTTP 声明 | 领域定义具名输入输出、动作及精确权限，系统按目标声明独立入口集与来源。注册时核对领域声明、权限上限、输入和实时会话策略 | ▲ 生成、启动与请求检查。对象范围依赖领域 Authorize，策略和目标上限须独立评审。实际归属、签发方和业务行为须单独验证 |
| 嵌入部署角色 | 声明校验模块、对端归属和重复绑定，生成类型化的本地模块及远程构造器 | ▲ 生成和编译检查。角色选择、跨进程共享总线与服务委托由组合宿主验证 |
| 服务端流代理 | 生成窄接口与编译断言，HTTPS 拨号复用事务守卫、上下文白名单、预算和错误处理 | ▲ 不承诺双向流、业务终态或自动重放 |
| 停机与工作登记 | drain.Group 在同一把锁内登记工作和关闭入口，等待释放并在超时后取消 | ▲ 只追踪已登记的任务，外部宿主负责进程信号和资源顺序 |
| 受管操作的端口归属 | 默认监听关闭时，宿主通过 `SurfaceOperations` 将整个模块的已开放操作分配到唯一的具名监听面。注册时确定归属，启动和构建处理器时在 Setup 前后过滤额外挂载并复核绑定与权限 | ▲ 未分配、重复分配、未知模块和同时启用默认监听均拒绝。选错合法端口仍需宿主隔离测试。分配模块只保留显式操作与已核对的协议选择，其他模块的手写协议另行验证 |
| 域协议路由 | 生成时每条绑定须有 HTTP 方法和单个路径模式。内部服务也禁止省略方法或挂载子树 | ▲ 仅检查受管声明。路径参数仍可匹配多个值，GET 按 Go 标准库语义也匹配 HEAD |
| 可选筛选项 | 生成时仅允许只读操作的独立 query 标量。HTTP 与 RPC 区分未提供和显式空值，生成用例校验已提供的值 | ▲ 生成与运行时。实际过滤条件由用例实现，不能替代权限检查 |
| 域探针 | 固定公开 GET /<domain>/ping。Liveness 只表示进程存活，Readiness 在 Setup 解析域 Service 并按请求调用 Ping，依赖失败返回 503 | ▲ 生成和运行时检查。具体依赖由域服务检查，不能由 204 推断其他服务的健康状态 |
| 分页消费 | 列表及报表契约生成 Decode…Page，按原请求和契约核对 HTTP 分页元数据、行数、字段和声明的报表汇总结构 | ▲ 生成与运行时。消费者需检查 HTTP 状态、限制读取大小并传入实际请求。统计范围、读取快照及跨页完整性仍需单独核对 |
| 敏感条件检索 | search 固定采用 POST 正文，生成只读用例，拒绝查询串与 Inbox。受保护检索要求权限及敏感字段。显式公开检索要求至少两个必填条件、全部输入为有界敏感标量、单条标量投影、独立上下文及禁止缓存 | ▲ 生成与运行时。领域负责联合匹配条件、结果范围及查询副作用 |
| 单次调用的请求格式 | V1、V2 发布包生成的服务端统一调用 `wire.ReadUnary` 校验正文大小、深度、键名、重复字段、null 和单文档边界。普通操作沿用更严格的 `wire.ReadFields` | ▲ 生成与运行时。仅适用于单次调用请求，流协议和业务必填语义另行检查 |
| 单次调用契约的内部 RPC | 域内完整 V1 或 V2 unary 契约方法显式声明 `internalRPC` 后才挂载精确 POST 路径。生成器解析已包装的无名 Service 或 ServiceV2，租户模式校验委托。独立与嵌入宿主使用同一份生成绑定。嵌入入口清除传入身份后验签。域与系统手写代码引用契约包的 NewHTTPHandler 或 NewHTTPHandlerV2 会报错 | ▲ 生成、运行时与静态检查。签名与委托策略由宿主身份提供方验证。源码规则检查直接 selector，无法证明任意手写代理的行为 |
| 域内发布包 | 每个 `contract/<包名>/contract.yaml` 由 `gen app` 统一生成，包名须与目录一致，操作只能来自根声明。保存的计划绑定契约目录成员和输入字节 | ▲ 生成与静态检查。按路径与摘要防止误覆盖，只核对声明派生的产物，不证明实际消费者通过测试 |
| 域的独立契约模块 | AK003 要求域拥有 `contract/go.mod` 并匹配域模块路径加 `/contract`。系统不强制拆分 | ▲ 静态检查。依赖闭包、发布版本与真实消费者通过独立构建验证 |
| 多入口 System 业务包 | `internal/<system>/` 及子包与 Domain 业务包共用 AK002 源码检查。禁止在业务代码重设身份、直接取系统时间和随机数、读取宿主文件或接入 HTTP。不能将业务目录登记成适配器。装配代码在宿主绑定依赖，按用例传入业务数据。多入口宿主的测试记录可在 `internal/<system>/testsupport/` 下使用 os 写文件，仅允许 _test.go 导入，其他业务约束不变 | ▲ 静态目录、导入与选择器检查。覆盖有无组合契约两种多入口项目，间接调用及目录外业务归属仍需复核 |
| 契约声明盘点 | `appkit viz -lint -category declaration -strict` 复用生成器的项目解析，逐项目区分普通读写、Inbox、协议适配器、生成 RPC 与探活。JSON 逐条列出手写绑定及声明的访问条件。另列源码注册候选 mountCandidates，详见下文。显式请求此类别时拒绝增量、空集合和未找到的项目 | ▲ 静态声明，需另核对工作区分母、生成漂移、实际装配及协议例外 |
| HTTP 准入回调的状态边界 | 目标和操作复用 `Admission`。私有类型键只在放行后注入，回调不能替换请求或可信身份。响应头先校验再写入，按完成状态逆序观察 | ▲ 编译器检查键值类型，运行时拒绝保留头、重复绑定及迟到写入。不能保证业务对象不可变，连接接管和 panic 不产生完成事件 |
| 每副本内存批处理 | job/batch.Drain 由宿主 Worker 同步调用，按首项等待时限或数量刷新，停止生产后在同一关停期限内排空 | ▲ 运行时协作式取消，回调需遵守上下文。内存队列没有崩溃恢复，关键业务效果必须经过持久化路径 |
| [专用 DSL](DSL.md) 与操作级准入 | 常规命令共用原生解析器，旧语法只供显式对比时读取旧侧。生成时核验类型引用、逐包授权和归档摘要，跨仓的 HTTP 输入推导在对照契约时及启动注册时检查，边界比对记录推导开关。分组与操作的 `@middleware` 共用类型化 Admission，绑定在选中操作的权限与会话检查后 | ▲ 生成器拒绝重复声明，编译器检查字段类型，启动时检查回调，运行时短路。不能证明回调语义或保护其他协议入口 |
| PostgreSQL 宿主准入 | `requestGuard` 要求宿主提供覆盖全入口的附加限制。身份校验后逐步准入，失败短路，逆序释放。业务中间件只在 HTTP DSL 声明 | ▲ 编译器校验字段类型，启动时校验缺项和冲突。直接绑定由检查器阻止。不能证明回调语义或替代路由授权、报文验签、对象授权 |
| HTTP 响应观测 | postgres 目标声明 observeResponse，由生成入口在宿主选项后绑定一次，只传上下文、方法、路径和状态码 | ▲ 生成、编译与运行时。仅覆盖到达该层且正常返回的请求，不含连接接管、外层拒绝和异常退出。指标标签由使用方控制 |
| 嵌入式 HTTP 请求守卫 | embedded 目标声明 requestGuard 后生成 newHTTPApp，固定在基础链之后执行一次。拒绝时守卫写响应并返回 nil，不能调用下一处理器 | ▲ 生成、编译与运行时。检查目标包直接引用的 appkit.New，不能证明经其他装配包间接构造的入口 |
| 外部 SDK 与依赖所有权 | AK005 检查生产代码的 SDK 导入。业务包可用 net/url、net/netip、net/mail 解析值，网络收发仍走适配器。边界评审同时记录 libraries 对应的模块版本 | ▲ 本地声明不能证明独立批准，平台审批由 #199 验证 |
| 受管 System 的 internal 包 | 组合业务放在 internal/<system> 下，沿用业务包依赖限制。AK004 与审批摘要共用 Go 适配器目录匹配，禁止公共包及按层拆包 | ▲ 精确到目录，子包不继承，SQL 目录不授权 Go 实现。声明远端绑定时单独放行 internal/remote/provider.go 和同目录测试文件。独立审批另见 #199 |
| 生成操作的服务授权 | 接收方验签与精确委托权限，服务入口独立构造 Actor 并执行 Require。写操作按服务签发方、主体、租户与商户隔离重放 | ▲ 运行时。动态权限由受信任的接收方提供，服务凭证不授予用户路由权限 |
| 主程序按启动预设开放 HTTP | `exposurePresets` 复用指定子程序的操作子集，只允许更换策略提供模块，映射纳入独立差异检查 | ★ 声明与生成。▲ 运行时继续检查所选模块与策略归属，宿主负责选择模块和总线，实际身份校验由提供方执行 |
| 带 permission 的协议入口 | ★ 生成器要求每个协议名只绑定一条路径。▲ MountUserProtocol 复用目标的 exposure、权限与会话检查，未选中时不注册，非 user 绑定在 Setup 前拒绝 | 外部会话策略由宿主声明，二进制内容和对象授权仍由领域验证 |
| 普通操作 HTTP 开放 | 宿主 exposure、生成 MountOperation、启动预检和独立差异检查 | ▲ 默认不挂载，身份提供方与平台审批仍需外部验证（#199） |
| 普通操作字符串输入 | HTTP 正文、Inbox、受管 RPC 共用 contract/wire，SDK 和生成用例入口按契约验证输入输出，命令提交前验证输出 | ▲ 生成代码与运行时，必填字符串、受限数组、固定对象和按 UTF-8 字节总量限制的字符串字典，包内直接调用未导出实现不经过入口 |
| 普通操作独立实现和测试 | AK015 从已解析操作核对专属文件、实现函数、同名测试与失败断言 | ▲ 语法检查无法证明断言有意义，仍须编译并运行用例 |
| 架构检查的诊断与解释共用编号 | internal/archcheck/rules.go 提供 appkit rules 与 check -json 的规则索引，登记执行机制、证据测试和限制。TestRulesIndex 核对测试声明是否存在 | ▲ 编号覆盖检查类别，平台审批须独立验证 |
| 协议路由、权限与服务绑定 | `gen app` 先编译全部 HTTP 模式。受管文件注册路由和访问策略，用声明生成服务包装和精确依赖查找。`Setup` 校验有效处理器并复制到路由槽 | ▲ 生成代码与编译器约束签名，运行时拒绝绑定缺失和空值。源码扫描限制常见旁路，不能证明业务授权或处理器内部行为 |
| 选中目标的运行前提 | `RequireRuntime` 记录缺少的资源。启动和构建处理器在注册后、服务构造和迁移前消费，迁移命令独立校验迁移集 | ▲ 仅限已声明的前提。注册函数本身必须无外部副作用，依赖数据库目录及远程可用性的检查仍在连接后执行 |
| 启动配置适配器 | 生成入口调用固定位置的 `settings.Load`。装配包引用限定在字段、签名及结构体字面量的类型位置，编译器核对返回类型 | ▲ 源码检查会拒绝导入域根包和直接引用装配构造函数。它无法证明配置读取过程没有副作用 |
| 同步取得持久任务结果 | `awaitJob` 复用已声明的任务，不依赖特殊协议。提交后按键加载，首次发送前保存 Checking，仅同键 Complete 返回结果 | ▲ 生成与运行时。写入器提交语义、任务归属、修订号原子比较、远端幂等与恢复由真实存储及业务验收证明 |
| 写命令必须已完成装配 | 生成的 Service 在读取命令快照、开启事务前检查写入执行器是否已绑定。未绑定返回 `UNAVAILABLE`，输出为空。单独执行 `Migrate` 只迁移数据库，不能用其注册表执行业务。需要装配但不监听时使用 `BuildHandlers` | ▲ 运行时守卫，绑定仍需通过宿主 Setup |
| SQL 执行器和批处理 | 已生成的 Store 只读回调和 Writer 字段、受管适配器的 `executor` 与 `readView` 绑定 sqlc。显式声明 `tenantBatch` 的适配器通过 `scheduledTenantBatch` 在调度回调中开启独立维护事务，拒绝已有租户和外层事务。跨租户读取用于枚举目标，每次写入通过 `withinTenant` 核验目标并暂停父作用域 | ▲ 源码检查跟踪直接调用及常见别名，运行时校验事务身份与作用域。授权规则由域负责，数据库仍需最小权限与 RLS |
| 工作区权限与租户表预检 | `appkit viz -lint` 从 AppKit 权限声明提取可解析的非空码，按 schema 和表名依迁移顺序识别直接的行级安全语句，以及固定表名数组中无条件执行的 `FOREACH` 和 `format` 语句。 | ▲ 静态提示。不会执行 SQL 或核对实际注册。动态表达式、条件分支、运行时角色和策略内容仍需在一次性 PostgreSQL 回放后验证。 |
| 租户表归属 | `sharedTables`、`sharedRows`、`tenantChildren` 与策略生成共用解析结果。目录检查校验父键和分区实际边界 | ▲ 声明约束与 PostgreSQL 目录检查不能代替业务权限或同进程隔离 |
| 受管公开操作的客户端地址 | 宿主用 `PublicClientProxies` 指定代理网段，入口只从直接对端或可信链右侧首个非代理地址写入 `callctx.ClientIP` | ★ 运行时覆盖上游地址。无法识别时返回无效地址，依赖地址的用例必须拒绝。地址不参与身份认证 |
| 受保护的租户业务入口使用可信范围 | 由项目声明生成 HTTP、Inbox 检查。HTTP 角色与传播租户一致，投递租户须存在且匹配已记录范围。受管 POST 先验键，再按当前授权回放 | ★ 生成路径运行时拒绝。公开入口和基础设施事务保留现有语义。对象归属与外部结果由领域判断 |
| 消费仓升级对照使用固定提交 | [框架验收](FRAMEWORK_ACCEPTANCE.md)在独立副本按发布版本测试根模块和契约，候选替换另列，`-verify` 复验输入 | ▲ 维护者实测，受检源码和测试范围有限，实际环境及业务效果需另验 |
| SSE 不暴露双向能力 | `contract.ServerStream[T]` 仅含 `Recv/Close`，生成式 SSE dial 返回该接口；`ClientStream` 保留双向方法 | ★ 类型/代码生成级；Local/SSE/WSS 的共同接收语义由 `streamtest.VerifyServer` 验证，双向另由 `Verify` 验证 |
| 出站调用中断信号 | 等待响应时使用 `apperr.CallInterrupted` 识别本地错误链中的取消、超时、EOF 和网络错误。结果未知先查证，框架不据此自动重试 | ▲ API 与测试级。正常流结束也可能是 EOF，远端错误码不携带本地 cause。返回值不能证明是否已提交 |
| 出站自动观测不削弱服务认证与传输策略 | 生成 Unary 与 `NewSecureHTTPClient` 共用 `outbound.InstrumentTransport`；SSE/WSS 复用 secure client，101 body 保留升级接口；HTTPConfig 只提供连接预算 | ▲ 生成装配 + 运行时守卫 + TLS/collector 测试；手写 transport 仍可绕过观测，配置不能证明下游运行时启用 |
| Stream 不继承 Unary 调用期限与值边界 | `contract.OpenLocal` 显式校验事务、应用 `Firewall`、根最大时长/idle policy 与有界双向队列；`contract/streamtest` 锁定 Local 行为；SSE 与 WSS adapter 分别锁定 framing、per-frame deadline、背压、取消、终态、凭证过期及 Host drain | ▲ 运行时 + 本地/HTTP 集成测试；含 Local、SSE 与 WSS 传输测试，不代表 required CI、下游运行、发布或业务验收 |
| WebSocket 连接准入与应用消息速率有有限边界 | `NewWebSocketHubWithLimits` 要求显式 `MaxConnections` 与双向帧/字节速率及 burst；Hub 在 Upgrade 前原子计算 pending+active；每连接只对应用 `data` 帧 paced backpressure；旧无界 Hub 无法 Start/接纳 Upgrade | ▲ Hub/连接运行时守卫 + 并发/速率/取消本地测试；仅单 Hub 与单连接预算，不是跨副本全局配额 |
| 本模块声明提供 `<module>/contract/api.Service` | 生成器直接将每个契约方法的字段映射到同一个应用 Service，具名与默认绑定都经 `ProvideContract` 系列包装。业务装配不再提供该接口的工厂。只导入类型时不注册服务 | 编译器验证方法和字段，生成器固定调用链，运行时执行契约边界。此声明不开放 HTTP 路由，具名绑定共用本模块的应用实例 |
| 同契约的多个实例不误回退到无名绑定 | `ProvideContractNamed` / `ResolveNamed` 精确匹配 `(Go 类型, 实例名)`，共享启动期重复/缺失/循环检查 | ▲ 运行时装配级；名字不是租户隔离或消费方 binding manifest |
| 多实现扩展集合不污染 binding 命名空间 | `Contribute` 使用独立 `(reflect.Type, name)` map；target 过滤后仅对已注册条目 eager 构造一次，保留 Module 并稳定排序；`ResolveContributions` 只读缓存快照 | ▲ Register/启动解析守卫 + 本地测试；不提供授权或租户隔离语义 |
| Agent 不用旧生成结果覆盖已修改的目标 | plan 绑定输入及全部输出的选定文件快照，`apply` 在协作锁内复核；schema 另绑定迁移/产出目录成员 | ▲ 工具运行时级；非整个仓库摘要，外部编辑器不受锁约束 |
| 多文件生成失败可恢复 | 同文件系统暂存、备份、持久日志、回滚与 exact-plan replay | ▲ 工具运行时级；非外部读者的全局原子可见性，非授权/签名证明 |
| v2 唯一入口和普通协议 | `internal/assembly` 从同一声明生成域与 System 的主程序、路由、权限、输入、事件入口和文档。`gen app -check` 逐文件核对，扫描额外源码 | ▲ 生成与检查级。重新生成时校验摘要防误覆盖。静态源码规则无法证明任意 Go 程序的运行行为 |
| 组合仓的前端依赖 | 本地生成检查只接受应用目录内的包链接，不遍历链接目标。`appkit check` 同时检查生产和测试代码对本模块 `node_modules` 路径的导入 | ▲ 静态检查。独立边界检查仍拒绝检出中的链接，不运行前端安装脚本 |
| 协议装配中的存活探针 | `Liveness` 只接受本域公开的 GET /&lt;domain&gt;/ping。生成器直接挂载空响应 204，未提供手写处理器槽 | ★ 生成检查与编译约束，启动测试覆盖 Headless 关闭。只证明进程能处理请求，依赖就绪需另行验证 |
| 可选命令输入 | 命令正文可省略独立标量。敏感性只在顶层声明。普通数组和敏感数组内的对象都支持可选标量，敏感数组不能投影到响应。HTTP、RPC 与 Inbox 保留缺失状态，显式空值和 null 校验失败 | ▲ 生成与运行时。HTTP 重放指纹区分缺失与提供，领域决定省略时的业务效果 |
| 命令正文的顶层可选对象和数组 | 生成 Go 结构体指针或带 `omitzero` 的切片，HTTP、RPC 与 Inbox 区分缺失与显式空数组 | ★ 生成检查禁止将这些输入字段同时用于输出、查询或嵌套字段。▲ 传输层拒绝 null 和非法元素，业务决定缺失与清空的效果 |
| 可选输出 | 标量字段和操作或分页行的顶层固定对象允许 `optional`。生成器使用指针和省略规则，OpenAPI 同步必填清单 | ▲ 生成检查约束声明，运行时校验已提供的值。HTTP 与 RPC 省略缺失字段，拒绝显式 null。领域负责判断何时应有值 |
| 存储适配器的本地写入编码器 | `writeCodec` 由模块在注册时装配，只有生成的 Writer 接收编码器，SQL 仍绑定同一受管事务 | ★ 编译器固定类型，生成器限定适用域。▲ PostgreSQL 运行预检拒绝缺失绑定，独立迁移除外。嵌入模式不绑定数据库写端口。编码器的纯计算和并发安全由适配器验证 |
| 租户命令写共享表 | `sharedWhen` 绑定必填二选一查询字段和本域额外权限。生成 HTTP 重放前检查与 Service 事务前检查，按请求值选择受管事务，保留审计身份 | ★ 生成器限制声明和绑定。▲ 运行时核对权限、调用者和租户。数据库角色与行策略仍须实测，声明无法证明任意 SQL 的目标表 |
| 租户域的平台操作 | `scope: platform` 固定为平台主体。HTTP 在读请求体与幂等占键前、Service 在执行业务前核对主体、权限及空租户。无目标时写入共享表，声明 `tenantFrom` 时只在指定租户写入，始终要求额外代办权限 | ★ 生成器禁止公开、混用共享选择器及未声明共享表的无目标写入。▲ 运行时拒绝继承事务和跨租户读标记。平台代办可在授权后以原身份加载标量快照，业务负责在目标写事务中验证条件仍成立。跨租户流转审计校验当前写入器、原身份、请求和双权限。AK002 禁止手写绑定和生产代码导入 apptest。内存替身仅验证业务逻辑，不能证明持久化。身份提供方负责准确绑定租户，仍需低权限角色与数据库策略验证 |
| 平台按对象归属代办 | `tenantFrom.lookup` 由对象授权返回目标主键，重放指纹包含该主键。执行前复核，写事务沿用单租户代办 | ★ 生成器要求平台命令、两项权限和对象 id。▲ 运行时核对身份和归属变化。授权查询的业务正确性、锁定后的归属核对与数据库隔离由消费方验证 |
| 公开表单收件 | `intake` 明确公开，正文有界，回执为 UUID，使用独立共享表事务 | ★ 生成器限定输入和回执，普通公开写入仍被拒绝。▲ 生成服务拒绝继承身份、租户及事务，归一化函数只能接收表单，事务内调用单个存储方法并检查回执。实际 SQL 权限、去重窗口、过载保护和数据保留由使用方验证 |
| 公开令牌读取 | `inspect` 限定单个敏感正文字段、显式公开绑定及独立上下文 | ★ 生成器拒绝其他输入、令牌投影和普通写入选项。▲ 生成入口禁止缓存、拒绝已有用户身份和事务。令牌真实性、有效期、撤销及对象权限由用例验证 |
| 服务间单次能力 | V2 服务复用固定名称的 Go DTO，生成服务端、客户端和本地包装 | ★ 仅单次服务调用，拒绝自动重试和重复声明。▲ 远程入口限制请求大小、深度及 JSON 字段。结构体字段语义、对象权限和输出投影由业务验证 |
| 公开凭证兑换 | 受管 POST，强制逐次解析凭证与声明业务尝试编号 | ★ 生成器固定敏感输入、解析函数和结果脱敏。▲ 拒绝继承身份和事务，无 HTTP 响应重放。凭证语义、原子占用、撤销与业务恢复由域及集成测试保证 |
| 外部能力调用 | 租户域的 `invoke` 复用本域 V2 请求和响应，生成固定 POST 路径和权限 | ★ 声明排斥普通写入选项，编译器核对 DTO 类型。▲ HTTP 限制请求大小并检查 JSON 结构，Service 校验授权和租户，拒绝继承事务。用例的业务语义、响应字段适宜性及上游执行次数需独立验收 |
| 用户认证挑战 | ★ `action: handshake` 固定 POST 和挑战或确认编号投影，不生成数据库写入器。▲ 绑定实时用户会话并核对操作、主体、租户，每次请求只准进入一次。 | ◆ 认证方负责挑战时效、操作绑定、凭证校验与跨请求防重。不能代替命令确认。 |
| 外部服务持有结果的变更 | ★ `action: dispatch` 要求逐笔确认、用户身份和正文字段，生成 Service 不提供写入器。敏感回执要求必填 UUID 命令编号和有界字符串，生成类型整体脱敏。▲ 检查范围、对象授权、确认、事务和回放键，拒绝缓存或自动重试。 | ◆ 确认器原子消费、外部服务执行时的权限与唯一性、敏感回执按命令编号只交付一次、结果未知后的查询和对账须独立验证。 |
| 外部权威服务与即时平台控制 | ★ 统一使用 `dispatch`，先校验身份、范围和目标权限，再逐笔确认。平台控制的单一 `receipt` 限制由输出推导。无本地写入器和缓存回执，拒绝继承事务、查询参数和重放键 | ◆ 权威服务负责结果核实。需独立演练主库不可用、响应丢失及恢复查询 |
| 普通资源路径归生成器 | ▲ 契约检查按路径结构拒绝协议适配器占用版本化资源集合和任意子路径，覆盖手写占位符改名 | ◆ 不能根据其他路径、实现名称或载荷推断第三方协议真实性，仍须独立审查 |
| 多租户原子命令 | 项目声明 `tenantBatch: true` 并在操作中声明单独的批处理权限。生成的 `BatchScope` 只向批处理命令提供。同一事务内逐个切换作用域，回调绑定独立写入器 | ★ 生成器排斥 tenantFrom、sharedWhen、公开、Inbox、challenge 和本地缓存失效。▲ HTTP 重放前与 Service 执行前核对身份和双权限。默认要求租户身份，显式 scope: platform 仅接受无租户身份。无敏感输出时可按发起身份逐笔确认，重试仍须重新核验。错用写入器或切换失败将回滚。业务须校验锁定对象的归属并限制外层 SQL，数据库授权与行隔离须实测 |
| 指定租户代办 | 普通命令可直接通过 `tenantFrom.field` 绑定必填的 uuid 或 tenant_key 主键和额外代办权限。重放和开事务前检查原身份。授权后按需用原身份读取标量快照，事务与缓存失效使用目标租户 | ★ 生成器限制命令和字段。▲ 运行时拒绝租户冲突、嵌套事务和越权代办。具体对象授权由用例提供，数据库行隔离须实测 |
| 提交后本地缓存失效 | `invalidateLocal` 只在独立提交成功后传入目标租户和结果 ID。平台共享写入仅传结果 ID。拒绝继承事务 | ★ 编译器固定方法签名。▲ 运行时保证顺序，无法证明方法内部只操作缓存，也不保证进程退出后执行 |
| 用户令牌交换 | OIDC 验签器默认不保留用户凭证。仅配置同一 SubjectExchange 的身份适配器可在原请求内为当前用户向受信签发方交换令牌。拒绝已取消或过期的请求、身份变化、服务主体、跨租户读取和已有事务 | ★ 运行时守卫。实例隔离、签发方及请求范围配置、授权与日志保护需宿主验收，同进程无法隔离不受信代码 |
| 用户实时会话检查 | 用户绑定的 policy 按名称解析唯一的宿主检查函数。用户权限通过后、字段解码前检查，含回放请求 | ★ 声明校验区分用户策略、API 方案和服务授权。▲ 运行预检验证所选策略存在。OIDC 校验提供的签发时间，缺失时返回零值。会话撤销、状态读取和失败判定由宿主负责 |
| 敏感命令输出 | 独立的有界字符串输出声明 `sensitive` 后强制逐笔确认、必填 UUID 命令标识和整份响应单次交付。生成结构格式化脱敏，HTTP 幂等存储仅标记执行结果 | ★ 生成与运行时。业务去重、业务回执及事件内容由领域验收 |
| 用户会话检查的请求信息 | 提供方法、路径、连接对端和两组代理头的独立副本。权限校验后每次执行 | ★ 类型限制可见字段。▲ 运行时隔离请求头切片，宿主负责验证代理链 |
| 签名 API 和会话策略的模块归属 | `exposure.provider` 指定认证模块，显式子集未选中它时不挂载对应操作。全量或已选中时必须由该模块注册对应的认证方案和策略或会话检查 | ★ 声明和生成。▲ 运行预检查验模块归属，认证内容由该模块验证 |
| 逐笔确认 | `confirmation` 命令按租户用户、平台用户（共享表或正文明确指定单个目标租户）或 API 入口选择独立核验器，API 还绑定认证方案、路由策略和凭据，校验和对象授权后、幂等回放前调用唯一核验器。生成 Service 消费与操作、用户、租户绑定的一次性标记 | ★ 生成器限制组合。▲ 运行预检核对绑定，执行时检查当前身份和确认标记。宿主负责确认内容、凭据有效性和持久化单次消费。同进程代码仍在信任边界内 |
| 写命令对象授权 | HTTP、Inbox 在占键或重放前调用 `Authorize<Name>`。生成的 Service 在快照、切换租户和调用写执行器前独立调用同一方法，每次使用单独的输入副本 | ★ 编译器检查签名。▲ 运行时保证调用顺序。领域实现负责校验当前身份和资源权限，必须允许重复检查且不产生业务副作用。Inbox 在事务前通过 Service 校验并绑定独立的命令副本，投递事务内不再授权 |
| 写入期间保持外部授权锁 | 需要在提交前防止外部授权状态变化时，显式目标租户的逐笔确认平台命令可声明 `guarded: true`。生成器将唯一写事务封装在同步回调内。守卫只收到原平台上下文、输入副本和无参数回调 | ★ 编译器固定守卫签名，不能与快照或本地缓存失效组合。▲ 未调用回调时拒绝成功，重复调用或守卫返回后调用不会再次写入。守卫需同步持锁到回调返回，实际互斥和锁释放由域验证。回调成功后守卫报错不代表事务回滚，须以业务命令回执消除重试歧义 |
| 命令按租户读取外部进度 | 声明 `snapshot` 时生成私有标量结构与带类型的读取方法。校验后拒绝已有事务，授权和读取使用各自的输入副本，最后传值给受管写入。拒绝查询和 Inbox 声明快照 | ★ 生成器和编译器限制字段、参数和调用顺序。HTTP、Inbox 的授权副本隔离可选指针和嵌套数组。▲ 运行时拒绝继承事务。读取实现无副作用、外部值的新鲜度仍需业务验证 |
| 普通 JSON 只分派给具体 Service | 生成适配器声明方法表达式的准确类型，构造器接收 `*domain.Service`。响应仅允许明确选择的原生标量 | ★ 生成代码中的接收者、参数、返回类型由编译器保证。修改生成器或手改文件还要由独立来源与漂移检查约束 |
| 嵌入式域按运行模式装配普通接口 | `embedded: true` 的域在 `Headless` 下不挂载普通 HTTP，本地存储模式下不挂载普通 POST。显式设置本模块的 DisableWorkers 时不登记生成的 Inbox。仅关闭 HTTP 不改变订阅。启用的 Inbox 需要数据库，启动时需要总线 | ★ 生成代码固化路由条件，编译器检查选项字段。▲ 实际模式与依赖由运行时预检，专有协议另按声明挂载 |
| 租户 RPC 的业务授权 | V1 和 V2 单次调用声明本域 permission。生成的接收端 wrapper 经 contract.Call 后仅绑定该权限，未转发原始身份或二次验证证明。拒绝跨租户、无权限及过期的委托 | ★ 生成器拒绝非 tenant 路由和跨域权限。▲ 运行时依赖宿主验签、权限映射和正确装配。未声明权限的 RPC 不产生 Actor |
| 写入重放与事件重投 | 授权先于 HTTP 回放与 Inbox 占位。写事务和身份范围由运行时验证 | ▲ 框架测试覆盖错误上下文、回滚、重试和响应丢失。业务唯一标识、对象授权、事件是否齐全与 RPC 重试语义由领域验证 |
| v2 查询生成物 | `make gen` 的查询步骤在隔离目录重建。上次生成记录、文件内容与路径吻合时才回收旧查询文件。移除最后一个查询文件后，预期输出为空，同时回收受管的 sqlc 公共文件。输入、输出与目录成员在同一查询计划中核对 | ▲ 代码生成和冲突检查。校验记录用于防止误覆盖。`appkit check` 另用固定 sqlc 重建完整文件集合并逐字节比较，初始空骨架跳过。独立审批不执行生成器，仍需常规检查通过 |
| 受管 Go 模块范围 | 从 `module` 与 `managedPrefix` 计算完整路径段。域及系统共用源码和模块检查，域的 depguard 由同一列表生成。生产和测试逐包匹配，独立能力包只可直接绑定同名装配子包 | ▲ 静态检查。权限范围和独立能力代码的变化进入审批摘要，传递依赖用实际二进制另验 |
| 当前身份投影 | `current` 只接受带权限的空输入。HTTP 和生成的 Service 共用 `PermissionDecl.Authorize` | ▲ 生成和运行时检查。依赖已验证的身份快照，具体对象授权由用例执行 |
| 多程序组合查询 | `postgres` 与启用 `requestGuard` 的 `embedded` 目标按 `exposure` 引入 System 组合模块，最小模式和独立命令不加载。仅挂载声明开放的操作 | ▲ 生成和装配检查。选中任一组合查询即需要该模块的全部依赖 |
| 程序的入口和任务 | 声明只解析一次。生成器复用模块与 Registry。运行时只允许选择已声明的 HTTP 子集，核对显式任务引用和启动时的路由冲突 | ▲ 生成、启动检查。离线检查不证明启用的模块、运行时的监听地址或请求结果，须按实际角色回放 |
| 多程序宿主 | `applications` 为每个程序生成 `entry.Main`，编译器约束绑定签名。扫描额外入口和直接调用，禁止 `transport` 与 `storage` 同包，边界摘要包含命令、授权包及 SQL 文件的内容 | ▲ 编译、生成和检查级。不能证明任意委托、动态 SQL 或宿主嵌入的业务行为。摘要需由独立受保护作业核对 |
| 域间写权限 | 普通组合入口不向业务层或 System 注入连接池。多程序宿主的专用装配及存储包可以持有其连接。独立低权限登录验证对象、列、继承和 PUBLIC 有效授权 | ▲ 数据库只能按连接角色分隔。共享登录同进程仍需源代码边界，不能证明生产环境实际授权 |
| 受管项目禁止手写缓存装配 | 扫描业务包直接构造 L1、导入共享适配器或 go-redis。无缓存目标检查实际生成程序依赖 | ▲ 静态检查与编译测试。不能识别任意第三方包装或自建缓存，数据属主决定陈旧容忍度 |
| 缓存失效与回填 | 租户键拒绝缺失身份或保留分隔符。提交后按键失效阻止旧读取回填。共享端精确比较版本 | ▲ 运行时与竞态测试。原始键、失效时机和标记保留由调用方负责。前缀扫描不覆盖首次无索引加载。控制项直读及性能须另验，见 [支持政策](STABILITY.md) |
| 无库域发布内部单次调用 | 从契约生成服务注册、鉴权路由和仅含日志的运行选项。拒绝持久化命令及手写协议声明，检查生产源码直接导入的 pgx、pgtx、Outbox、idem 和 job | ▲ 生成与源码检查，认证在运行时执行。独立样例检查实际依赖，第三方传递依赖仍需按目标验证 |
| 生成入口按编译目标裁剪驱动 | 同一 `entry.Main` 使用公共启动流程，只有数据库目标引入 PostgreSQL 适配器。无库程序拒绝 `-migrate` | ▲ 编译与进程实测。`internal/assembly` 编译两个独立程序并发请求，覆盖驱动依赖和关停。含数据库模块的组合程序仍编译所选能力的并集 |
| 受管原子写 | `Do` 和 `Atomic` 绑定 `*pgtx.Writer`，SQL 执行前校验有效事务、池、角色、租户和保存点。`outbox.Publish`、`audit.Record` 只接受该类型。`Bound` 缺少有效作用域时拒绝执行，独立读取用 `View` | ▲ 类型、运行时与真实 PostgreSQL 反例。每次作用域校验有额外往返，原生驱动调用仍需静态边界约束 |
| v2 包授权 | `internal/manifest` 解析同一声明，`appkit check` 按完整 import 路径检查生产、测试、嵌套模块，`sync` 给域生成 depguard 精确允许项。新域的 `make lint` 与共享 CI 进入 `contract` 子模块，使用根配置单独检查依赖方向 | ▲ 静态检查与真实 lint。模块许可不授予包，包许可不装配服务。v1 和未声明版本的项目直接拒绝，声明变更需独立审查 |
| 启动预检 | 注册期 `DeclareDependency[T]` 区分可选及具名服务，按 target 查找本地优先的精确实例，校验已声明的模块环、路由、迁移和启动所需的总线能力。总线检查失败时同时返回已登记的首个运行依赖错误。Setup 后重验，所有路由构建成功后才订阅 | ▲ 注册与运行时。仅迁移不解析业务，嵌入不订阅。手写 Setup 才暴露的动态依赖仍可能晚于迁移，不能验证远端可用性 |
| 独立核对边界变化 | [boundary](BOUNDARY.md) 从完整检出定位唯一应用或受保护清单中全部并列应用，核对仓库级工作流、规则及具体例外。新增专有协议路由与启停条件变更绑定到该仓库、应用目录、工具、基线与差异摘要 | ▲ 本地差异检查。声明缺失、额外、嵌套或移位时拒绝。只有在仓外可信源安装必需检查并独立维护批准时才约束合并，候选自报无效 |
| 正式依赖与本仓候选可区分 | [域仓共享 CI](../.github/workflows/domain-ci.yml) 关闭工作区，根模块和嵌套契约分别用只读模式验证，拒绝实际使用的本地目录替换。契约变更或缺少比较基线时，在临时工作区单列候选结果 | ▲ CI 级。新骨架的 `make verify` 忽略联调工作区。候选通过不能抵消正式失败，发布前仍须核对实际版本和消费仓采用的工作流 |
| V2 单次能力的字段归属 | `invokeMiB` 由同名 V2 方法统一约束用户入口和内部 RPC，契约 `types` 同时生成 Go 和 OpenAPI，缺少请求或响应、循环引用和自动重试均拒绝生成 | ★ 生成级。请求体上限、重复键、未知字段、null 及带引号的数字由 HTTP 解码器检查。字段语义由领域校验 |
| 契约生成检查不改工作区 | `gen contract -check` 复用内存 renderer；V1 比对五份产物，V2 比对四份服务产物及按需生成的独立事件文件 | ▲ 本地/CI 级；不等于跨版本语义兼容检查 |
| 复用模块升级不靠肉眼猜测 | `internal/acceptance` 的四个独立 Go module 验证两消费者共享实现、兼容升级与指定编译拒绝；含本地/HTTP 边界断言 | ▲ 测试/CI 级；只证明夹具及断言范围，不是任意业务语义证明 |
| 契约升级的结构性破坏可提前发现 | `contract-check` 比较 V1 方法/字段/路径/重试语义；V2 另比较调用形态、方向字段、cursor 与终态元数据 | ▲ 本地工具，历史比较仅供手动查询，不替代通用 OpenAPI、滚动版本或消费方测试 |
| Agent 初始化/单文件生成共享同一事实源 | events/errors/wrap 使用捕获字节的纯 renderer；new 的直接生成和计划复用内置模板及 DDL 库函数 | ▲ 工具运行时级；new 只 create，wrap 显式选接口源文件 |
| Schema 计划不漏掉新增迁移或误清手写文件 | 捕获迁移内容为不可变 fs.FS；v1alpha2 绑定迁移及输出目录成员；只为带生成头的旧文档规划删除 | ▲ 工具运行时级；SQL 在授权的临时库执行而非沙箱，apply 是离线文件变更 |
| 域间实现依赖 | Go 约束 `internal/`，其余由模块声明、import 与规则校验 | ★ Go 内部包可见性。▲ 其他依赖约束由检查器与 CI 执行 |
| 跨域契约 | 精确包路径、实例声明和生成的契约绑定 | ▲ 编译期接口一致性与静态检查。直接导入未批准包由检查器拒绝 |
| 契约、事件与错误码 | 由对应声明生成，验证已接入的生成目标 | ▲ 生成物比对覆盖已声明产物，手写语义由测试和评审核实 |
| 手写业务错误与领域目录 | `AK021` 核对直接调用 `apperr.New` 时可确定的码和状态。域可用 `errorCodes` 阻断确定差异或基线之外的新增次数 | ▲ 默认建议，显式启用后由静态检查阻断。目录缺失、动态值及未解析的引用均为未核验，不改变 HTTP 或 RPC 行为。基线变更须独立审阅 |
| [消费方法](CONSUMER_METHODS.md) | 可选 `methods` 从固定契约生成接口和适配器。独立边界报告比较实例、范围与已选签名 | ▲ 生成与编译约束业务依赖。离线证据缺失时拒绝生成受限接口，未选择时仍注入原服务。服务端授权独立执行 |
| [事件清单](EVENT_INVENTORY.md)与[消费要求](EVENT_POLICY.md) | `viz -events` 按宿主目标列出生产、订阅和证据。显式指定 `-event-policy` 时核对必需订阅、固定版本和解码方向 | ▲ 受信输入上的静态检查。缺失或不确定的必需证据阻断检查。运行时注册、真实投递、外部凭据有效性和业务效果须另验 |
| 受管文件与当前声明 | `gen app -check -report json` 复用生成与归属检查 | ▲ 检查失败或有差异时返回非零。摘要不能证明修改者身份，检查未完成时不能推断其余文件一致 |
| 升级依赖与规则 | [升级已发布的 AppKit](AGENT_WORKFLOW.md#升级已发布的-appkit) 通过现有 `plan` 和 `apply` 写入，断言所选模块、受管文件及命中的手工项 | ▲ 显式选择范围内的文件前置检查。不能证明清单完整、任意脚本没有固定版本或真实调用兼容 |
| 实际模块版本来源 | `doctor -modules` 在隔离副本中离线核对独立模块和工作区 | ▲ 默认诊断，指定 `-target` 时未知、替换或选版不符会失败。仅代表本机可解析的模块图，不证明正式分发或 CI 构建通过 |
| 迁移前的目标入口 | [迁移盘点](MIGRATION_INSPECTION.md) 比对域与宿主的声明、选用和未核验入口 | ▲ 可选静态检查。无写入权限，不能代替迁移审批或运行时验证 |
| 目标操作装配 | [InspectOperations](OPERATION_PREFLIGHT.md) 在同一次注册中检查实际挂载、确认器和声明依赖 | ▲ 启动前诊断。调用方须核对期望集合，另验构造、授权和监听 |
| 双向 RPC | [contract-check -directions](CONTRACT_COMPATIBILITY.md) 分方向报告静态风险，apptest.CheckRPCMatrix 运行指定客户端和服务端 | ▲ 可选静态报告和测试。实际验证限于传入的版本与样本 |
| 多模块升级 | [viz -upgrade](UPGRADE_PLAN.md) 从显式输入推导依赖顺序，核对锁定归档和候选契约包，`-strict-new` 比对指定基线的新增问题和证据丢失 | ▲ 只读源码比较。未核验实际 MVS、线上报文及范围外调用方 |
| 目标依赖声明 | `InspectDependencies` 汇总所选目标在 Register 声明的依赖、闭环和运行条件缺口 | ▲ 启动前诊断。构造、回调内解析、资源可用性仍由运行时检查 |
| http 包不写 SQL、业务包零 infra import、通用正确性与安全基线 | depguard + go-arch-lint + golangci-lint 后端基线（`bidichk`/`bodyclose`/`contextcheck`/`durationcheck`/`errchkjson`/`errorlint`/`exhaustive`/`fatcontext`/`gosec`/`modernize`/`nilerr`/`nilnil`/`noctx`/`rowserrcheck`/`sloglint`/`sqlclosecheck` + `forbidigo` 禁 `fmt.Print*`、`time.NewTicker/Tick`、`http.Error`、全局 `http.Get/Post/DefaultClient`、`os.Exit`、`log.Fatal*/Panic*`、`http.ListenAndServe*`、`signal.Notify*`）：配置由 `appkit sync` 物化，CI 先验未漂移**再按它跑这两个检查器**，版本与域仓库 `make lint` 同源（`ruleset.GolangciLintVersion` / `ArchLintVersion`） | ▲ CI 级，nolint 需写理由 |
| 公开内置适配器的依赖方向 | 域在 `.appkit.yml` 声明 `builtinPackages: true` 后，`appkit sync` 将 `builtin/` 及其子目录归入 `builtin-adapters` 组件。域名仍可取 `builtin`，其业务包位于 `internal/builtin/`，属于 `domain` 组件。适配器可使用同组件、合约、领域代码和模块根公开 API，不能直接依赖 PostgreSQL 或 HTTP 适配器。 | CI 检查 |
| Go 层禁止的写法（金额、事务、身份、JSON、错误、后台任务等） | [appkit-lint 检查器清单](../lint/README.md#检查器) 是唯一清单；其中业务包默认拒绝直接构造普通错误和直接读系统时钟；域 `internal/postgres` 的可识别 pgx 调用拒绝内联动态 SQL 拼接 | ▲ 本地 `make lint` 与 CI 同版本；静态规则不证明所有返回错误都有错误码，也不追踪 SQL 变量或跨函数数据流；存量可用 `.appkit-lint-baseline.json` 冻结（analyzer+文件+消息+次数，不含行号），新债仍红——基线是偿还清单，不是免检名单
| 事务不泄漏到业务代码 | pgtx 回调式 API，业务只见 ctx | ★ API 设计级 |
| 事务内禁跨模块调用 | contract.Call 运行时守卫（HasTx 检查）；前提是调用经生成 wrapper（ProvideContract 强制包裹；生成物由 `appkit gen contract` 产出） | ▲ 运行时级，测试即暴露 |
| 忘发事件不可能 | outbox.Publish 是事务 API 的一等公民 | ★ API 设计级 |
| 基础设施数据保留 | [ADR-0010](adr/0010-retention.md) 由 v2 域声明驱动生成、追加迁移和宿主任务。数据库按类串行控制批准、暂停和限速。审计先归档再核验 | ★ 已批准摘要、截止条件和已提交归档回读。▲ 运维确认窗口、权限划分和异地恢复。无法覆盖数据库所有者或同库灾损 |
| 生成物禁手改 | CI 重新生成后 `git diff --exit-code` | ▲ CI 级 |
| appkit/contracts API 变更审查 | 0.x 阶段 `ci.yml` 的 `apidiff` 输出非阻断变更报告供发版审查，契约变更验证当前生成物及消费者 | ▲ CI 级 |
| CI 本身不可绕过 | reusable workflow 从 appkit module provenance 解析并固定完整 commit SHA、第三方 Action 固定 commit SHA、默认 `contents: read`；main/release tag protection + required checks | 组织级（仓库 ruleset 必须另行配置，见 `docs/CI_SECURITY.md`） |
| 唯一服务入口 | `appkit gen app` 生成 `entry.Main`，声明按 v2 严格解析。删除四个旧启动函数及 `RunOptions` | ▲ 编译器阻止旧调用。`check` 验证受管文件并检查额外入口，离开检查器不能保证下游遵守 |
| HTTP 安全模式不能遗漏 | 仅在启用业务 HTTP 时 `App.Run` 与 Bootstrap Profile 才校验 `SecurityMode`；bootstrap 还要求 `security.mode`，并把 `disabled` 限于 `env=dev`；Headless 无业务 HTTP，Probe-only 走独立的 loopback/认证策略；`App.Migrate` 显式豁免 | ▲ 运行时 + 装配级：业务 Listener 零值不能启动；调用方仍可显式选 `SecurityDisabled`（测试/开发逃生口），自建 Listener 不在该边界内 |
| 宿主只接入指定用户操作 | 组合根用 `UserOperationsOnly(m)`，只接入 exposure 选中的普通用户读写及用户协议（如文件下载）。两者均须有权限和会话策略。拒绝非用户绑定，不挂载内部 RPC 和其他路由。保留逐笔确认预检。数据库权限、后台任务和进程内契约另行约束。 | ▲ 运行时守卫 |
| 宿主只接入指定用户查询 | 组合根用 `UserQueriesOnly(m)`，由原 exposure 选择带用户会话策略和权限的 GET 操作。拒绝选中的协议、写方法、公开或无会话绑定，不挂载该模块的其他 HTTP 路由（含内部 RPC）。保留本地契约、迁移和 Worker，不能证明处理器内部无写入，数据库角色仍需单独约束。 | ▲ 运行时守卫 |
| 宿主逐模块选择是否接入 HTTP | 组合根 `WithoutHTTP(m)` 显式排除该模块的路由、Surface 中间件和 HTTP 认证方案，覆盖 Register、构造函数及 Setup。权限目录、契约、订阅、迁移与 Worker 仍按原规则校验。不能阻止手写代码私开监听 | ▲ 运行时守卫 |
| Headless 不静默丢弃 HTTP 行为 | `appkit.Headless()` 在 route/pprof 校验处拒绝已声明业务路由；Bootstrap 把关闭的 Bus/Migrations capability 覆盖性写入 App，并在声明 Consumer/Migration 时 fail-fast | ▲ 运行时守卫 + 测试级；只覆盖 Registry 声明面，模块自行开启的网络 Listener 仍须由调用方治理 |
| Probe Listener 默认不暴露公网 | `ProbeOptions` 默认 `127.0.0.1:8081`；非 loopback 需显式确认网络边界并提供认证 middleware；处理器只匹配两个精确路径 | ▲ Bootstrap 装配级：不可信 middleware 的认证强度无法静态证明，网络策略仍须独立验证 |
| OS Signal 不被多个层重复拥有 | 生成的 `entry.Main` 调用框架宿主；`App.Start` / `Core.Start` / `Core.Execute` 不注册框架 Signal Handler | ▲ API 路径 + 子进程测试级；应用仍可自行安装 handler，必须避免与框架入口叠加 |
| Core 资源按依赖逆序关闭 | `Core` LIFO cleanup stack：可选资源先关、Telemetry 最后 flush；一项失败不跳过后续 hook，错误通过 `errors.Join` 保留 | ▲ 运行时 + 测试级；只保证注册入 Core 栈的资源，外部资源要显式纳入生命周期 |
| 严格模式没有未分类根路由 | 裸 `(*Registry).Mount` 已移除，只提供 `MountPublic`/`MountAuthenticated`/`MountPermission`/`MountInternalService`，全部 Setup 后、listen 前校验模式矩阵并包上用户/权限/服务 guard | ★ 编译器级（无未分类挂点）+ ▲ 运行时守卫（模式矩阵） |
| 网络身份输入不继承为可信 ctx | 所有安全模式统一将 `identityBoundary` 强制在可配 Middleware 最外层，清 Actor/ServicePrincipal/tenant/caller 及三个 unsigned 头；`HTTPServer` Option 之后统一强制恢复根 handler | ▲ 运行时信任边界：中间件顺序和 Handler Option 不能把边界挪掉，但边界内的受信 Middleware 若重新信头仍可自伤 |
| 服务身份验证 | `authn.ServiceVerifier` 验证固定类型的短期服务 JWT，静态 iss+kid+sub、单一 aud、exp/iat；非空委托默认拒绝；bootstrap 先验配置 | ▲ 运行时 + 装配级：策略/公钥配置属于受信组合根；不提供任意 wiring 沙箱 |
| 安全远程契约 | 仅生成 `NewSecureClient` / `NewSecureClientV2`（旧未认证 `NewClient` 已移除），强制凭证 provider 与 HTTPS、绑定 origin、禁止重定向/弱 TLS、清除上游凭证 | ★ 编译器/生成级 + ▲ 出站守卫 |
| 普通 JSON 契约响应有界 | V1 与 V2 的生成客户端共用 `contract.DecodeUnaryResponse`。读取成功和错误响应时最多取 4 MiB 加一个探测字节，超限不重试 | ★ 生成级 + ▲ 运行时。只约束重新生成后的 HTTP 单次响应。进程内返回值、专用媒体、SSE 和 WebSocket 不经过此解码器 |
| pprof 不暴露在用户面 | `user_facing + Pprof` 启动拒绝；internal/mixed 的每个 pprof handler 包 InternalService guard；disabled 仅作 bootstrap `env=dev` / 直接 App 测试 | ▲ 运行时：内部模式还须配置有效服务验签器 |
| 规则集不被改松 | `appkit check` 内联 `ruleset.Check`（配置缺失同样算漂移），不再只靠 CI 那一步 | ▲ 本地+CI 级 |
| 已应用的迁移不可变 | 历史表存内容 sha256，启动期逐个比对，不符即 `MIGRATION_DRIFT` 拒绝启动；`.gitattributes` 钉 `*.sql eol=lf` 消除跨平台误报 | ★ 运行时级，启动即暴露 |
| 租户域跨租户泄漏 | RLS（ENABLE+FORCE+隔离策略+读全部策略，`pgtx.TenantPolicySQL`）+ 事务级 GUC（`pgtx.NewTenant` 的 Do）；Setup 期 `pgtx.VerifyTenantRLS` 即严格校验（与 `pgtx.VerifyTenantIsolation` 等价，两个名字同一校验）：逐表要么带 tenant_id 挂全两条策略、要么是基础设施表、要么经 `pgtx.TenantExempt` 显式豁免；策略与上下文函数的定义必须是 `TenantPolicySQL`/`TenantScopeSQL` 的输出；租户表上不得再有额外的 PERMISSIVE 策略；连接角色不得是 superuser/BYPASSRLS。缺件、被改松、多挂宽策略、漏声明无租户表都启动即拒并点名表 | ★ 存储级 + ★ 装配期启动守卫：漏写 WHERE 只会查不到行/写入被拒；启动期把「同名策略改成恒真、另挂 PERMISSIVE、新增无 tenant_id 表」三件都拒掉。只在启动期看一眼，启动之后再改策略要到下次启动才发现；视图不在校验视野内。存量域升级后若有未豁免的无租户业务表须用 `pgtx.TenantExempt` 声明（`appkit tenant-exempts` 生成候选清单）；脚手架生成物调用 `VerifyTenantRLS`，新域天然走严格校验 |
| 跨租户读只能是显式、只读、不传播 | `tx.WithReadAllTenants` 是进程内 ctx 标记（不进 callctx：防火墙剥掉、事件不带）；落成第二个 GUC `app.tenant_scope`，与租户值那条通道（令牌 tid）分离；策略只对 SELECT 放开，写入的 WITH CHECK 不变；标记须在最外层 Do 之前打，嵌套内切换报错 | ★ 存储级：写全部模式不存在；「谁能打标记」归 `reg.Require` 跨租户码 + 用例纪律（约定级） |
| 仅进程内的 V1 方法可要求本域权限 | 生成器拒绝跨域权限和 internalRPC，WrapService 在上下文隔离后只传递当前方法所需权限 | 生成期检查和运行时守卫，限声明 permission 且经包装调用的方法。没有网络绑定 |
| 租户身份只能来自已验证凭证 | 严格 HTTP 边界先清除 ctx tenant 与 unsigned 头；OIDCVerifier 从已验令牌重建 Actor/Tenant，ServiceVerifier 从授权后的签名委托重建范围 | ▲ 中间件级：标准 bootstrap 可执行；自写受信 Middleware 仍可错误地授予权限 |
| 嵌套事务不改变外层隔离范围 | `pgtx.Do` 绑定 tenant 模式、tenant ID、read-all、实际 schema 与具体事务句柄，内层重绑或无法验证的 raw pgx.Tx 在 savepoint 前拒绝 | ★ 运行时守卫：同范围嵌套保留，错误可由外层处理；不是阻止受信代码直接执行 SET LOCAL 的 SQL 沙箱 |
| 没人跑迁移不可能 | 登记了迁移却既无 `Migrator` 又无 `SkipMigrations()` → 启动报错；`-migrate` 无 `database.url` 亦报错 | ★ 装配级 fail-fast |
| sqlc 只使用迁移目录 | `appkit gen sqlc` 和 `appkit check` 共用受管配置，拒绝其他结构输入及残留快照。生成入口拒绝残留的独立快照工具。 | ▲ 生成与 CI 级。检查会重建并核对 sqlc 输出，不能证明 SQL 在实际数据库中的业务含义。 |
| PostgreSQL 迁移可回放 | `appkit schema -check` 在随机临时库执行生产迁移流程。无库域跳过。 | ▲ CI 级。数据库域要求可信测试服务器与建库权限。空库回放不涵盖存量数据、运行角色授权或在线变更。 |
| 表结构文档与迁移一致 | 同一次回放从 `pg_catalog` 读取 schema，检查已提交文档、RLS 及过期文件。文档渲染不支持的对象会报错。 | ▲ CI 级。只有 `db/SCHEMA.md` 和 `db/schema/` 均不存在时略过文档比对。迁移回放仍执行。 |
| 独立维护连接的租户校验 | 带协议适配器的租户域由生成器将 Setup 与 `opts.verifyTenant(ctx)` 绑定到同一检查，复用登录角色与表范围。 | ★ 调用时缺少连接或实库不符合声明会报错。▲ 离线入口须在首次访问前调用并检查结果，受管 Store 使用同一池由集成测试验证。 |
| v2 租户表结构 | 生成的 `TenantTarget` 核对实际登录身份、非空 text 租户列、完整 B-tree 前缀索引和同 schema 分区。迁移检查覆盖常规列、主键和索引 | ★ 启动期拒绝。▲ 离线检查无法执行动态 SQL 或判断实际分区继承，提示验库 |
| service-role 权限声明与实库核验 | `db/access.yaml` 只写一次。[db-access](GUIDE.md#核验实际权限) 离线校验、生成、对比追加迁移，显式 verify 用真实登录只读比对角色、继承、PUBLIC、列权限和 RLS 策略 | ▲ 独立验收只覆盖声明范围。实际读写由一次性数据库另验。共享账号只能约束权限并集，业务对象归属由领域判断 |
| 表有说明（`COMMENT ON TABLE`） | 缺的表在 `db/SCHEMA.md` 表清单里标 ⚠ 缺说明并给出该补的那一句；`appkit schema -check` 在 CI 里逐表打 `::warning` 注解 | ▲ 软约束：不阻断 CI（刻意的，存量仓库不会突然红），且 `db/SCHEMA.md` 带 `linguist-generated` 在 PR diff 里默认折叠——⚠ 没人主动打开就看不见，::warning 注解是让它浮出水面的那一半 |
| 长驻任务死了必被发现 | `Registry.Worker` 托管：异常退出上报主循环并触发关停；需要资源生命周期的组件用 `ManagedService`（Critical/Optional、Ready、反序 Drain/Close） | ★ API 设计级 |
| ctx 只能传白名单元数据 | `callctx.Meta` 是具名字段的 struct 而非 map，防火墙剥值后只放回它 | ★ 编译器级：塞不进去 |
| 周期任务多副本不重跑、后台协程托管 | `job.Every` 用 Postgres 会话级 advisory lock，抢锁结果不明或无法确认释放时丢弃连接。锁随连接断开释放，业务仍需处理重复执行；`forbidigo` 禁裸 `time.NewTicker/Tick`，`appkit-lint:nogoroutine` 禁生产代码裸 `go` 语句（有界并发可 `//appkit:ignore nogoroutine -- <理由>`） | ▲ API 设计级 + CI 级：绕过需显式带理由豁免 |
| 指标基数不失控 | 标签值只能是稳定契约名或 `internal/metrics` 收敛过的枚举；Stream transport/direction/outcome 固定，错误码过框架白名单，未知塌缩为 `other`；SQL 动词同样过白名单 | ▲ API 设计级：业务传不进框架指标，但自建 meter 仍可自伤 |
| 已死的 ctx 不落到实现上 | `contract.Call` 在进 fn 前查 `ctx.Err()`——跨网络时这种调用本来就发不出去 | ★ 运行时级：两种形态由构造一致 |
| 两种部署形态语义一致 | `apptest.Conform` / `apptest.ConformWithMeta` 让同一批用例跑过每个绑定，比对错误码/返回值/边界语义。`appkit check` 对注册契约的域检查是否存在调用任一入口的 Go 测试 | ▲ 机检只覆盖存在第二种部署形态的契约（`contract.yaml` 有非 `inprocess` 声明或无法判定时）；`mode: inprocess` 的契约没有 remote 形态，不要求也不许用相同绑定凑数；实际覆盖仍由测试证明 |
| 契约超时不制造伪取消 | `contract.Call` 只传播 deadline，已启动的同步 fn 必须自行协作取消；忽略 ctx 的迟到返回按结果/未知结果处理，不用 goroutine+select 强杀 | ★ 语义明确级：不能强制停止任意 Go 函数；业务须用幂等与查询/对账收敛 |
| 脚手架的 sqlc NUMERIC override 真能过 pgx | override 只指向 decimal.Decimal（pgx 经 Valuer/Scanner 原生编解码）；`internal/scaffold` 的 `TestDomainNumericOverrideRoundTrips` 把渲染后声明的类型真库读写一遍（27 位小数 + NULL）。编译测试对"扫描不了 OID 1700"结构性失明——money.Money 那次教训就是编译全绿、运行即炸 | ▲ 测试级：需 `TEST_DATABASE_URL`（`make test-db`），无 DB 时 skip |
| 出站 HTTP 也带上 `callctx` 白名单 | `callctx.Transport` 装进 `http.Client` 一次即可（不必逐调用点写 `Inject`）；`apptest.Conform` 填了 `Binding.SeenMeta` 就当场验请求头 | ▲ API 设计级 + 测试级：漏点从「每个调用点」收敛到「一处装配」，且验得到。但两者都得自己接——不填 `SeenMeta` 就仍是口头承诺 |
| 端点权限绑定 ⊆ 已声明码 | Registry 收集绑定（Register/Setup 期都可能产生，模块内部 mux 在 Setup 装配），全部 Setup 之后、监听之前统一校验，拼错的码点名（模块、码）报错 | ★ 装配期硬失败 |
| 权限判定语义统一（集合包含 + step-up 新鲜度） | `MountPermission` / `reg.Require` 共用唯一判定实现，401/403/STEP_UP 矩阵在框架；业务域不再各写一份会漂移的判定 | ★ API 设计级 |
| 验签只在 authn 一处、模块不自解凭证 | 组合根挂链 + `appkit-lint:authheader` 拦截生产代码直接从 `http.Header` 读取 `Authorization`/`X-Step-Up`/`X-Tenant-Id`/`X-Caller`/`X-Actor-*` 常量头名 | ▲ CI 级 + 装配级：常量头名读取静态拦住，动态拼头名仍可绕过（非沙箱） |
| 列表端点分页形态统一（limit 解析/游标编码/响应信封） | `page` 包：`Parse` 值域校验（畸形 422，不静默裁剪）+ 游标不透明编解码（JSON→base64url）+ `List` 信封 + `Trim` 的 limit+1 多取一行技巧；机制归框架，排序键与 keyset SQL 归域 | ▲ `appkit check` 对查询文件中顶层 SELECT 的 OFFSET 给建议，不阻断；不证明分页端点统一使用 `page` |
| 可选资源引用有统一值格式与结构规则 | `refs.Values` 私有 map + 防御性复制 + 严格平面 JSON；`refs.Schema` 校验声明键、格式、必填与完整快照更新；契约生成器 opt-in `refs` 类型输出 Values 与 OpenAPI 对象 | ▲ API/生成级：采用 Values 的 JSON 入口强制值格式；资源 Schema 必须由业务显式调用，绕过校验的原生存储写入不受保护。不强加 BaseModel 或业务列 |
| 引用不等于身份，不隐含跨域归属与并发保证 | refs 不进 callctx/claims；Target 只是类型语义；归属与授权经业务契约验证，持久化须版本检查或等效原子约束 | ▲ 边界设计级 + 用例纪律：框架不自动证明目标存在、父子关系、跨域一致性或 Schema 版本兼容；见 [REFS.md](REFS.md) |
| 后台状态转换的审计归属 | `job.Every` 获锁后为无调用方身份的回调绑定任务名和单次运行编号。受管写入仍需提供请求编号和目标租户。审计记录 `job:<任务名>` 与 `meta.job_run`，不创建 Actor，不授予权限。仅设置 Caller 或直接调用 `WithLock` 无效。同步本地 `contract.Call` 的第一跳可记录同一运行编号，调用前须提供请求编号。接收方更换租户或请求编号、继续跨域、调用结束均失效。该标记不写入 HTTP 头，远端仍需独立核验身份 | 运行时 + PostgreSQL 测试。回调结束后失效，业务归属和写权限仍由领域与数据库核验 |
| 消费者状态转换的审计归属 | 应用订阅回调按注册模块、消费组、主题与事件编号记录来源。只在无调用方凭据、租户和请求编号一致时生效。缺请求编号时使用事件编号。一次本地同步契约调用可以记录来源，回调或调用返回后失效。不会创建身份、授予权限、注入 HTTP 头或通过通用 Firewall 传播。远程接收端仍须独立认证和授权，未验证远程事件归属 | 运行时 |
| 任务调度 | jobs 校验后生成注册与方法绑定。生成任务遵守宿主关闭设置，运行前检查选定的锁池容量。无法静态证明不同副本使用同一个锁库。拒绝领域直接起 goroutine 和定时器。派发前写入查证状态。领域仍须提供持久化版本比较和业务判定 | 生成器 + 运行时 + CI 源码检查 |
| 任务推进与恢复 | `Policy.Inspect` 与实际推进共用阶段和到期判定。按认领、外部调用与保存分别计数。重启后依据已保存的 Checking 优先查证 | 运行时 + 独立进程与 PostgreSQL 测试。只读判定不保证快照仍有效，查证结论由领域提供 |
| 投递确认与事务提交 | Relay 按事件记录总线返回及持有租约时收尾的行数。重投由消费者在业务事务内用 Inbox 去重 | 运行时 + 独立进程与 PostgreSQL 测试。计数可能因进程退出而丢失，不能证明外部业务已完成 |
| 离线存储和工作区 | 声明的 System 存储包绑定嵌入驱动，按方言核对历史校验和。普通业务包检查直接文件导入。工作区按路径计划、协作锁和重复提交恢复，主库和文件各自提交 | CI 源码检查 + 运行时守卫，无法证明跨资源原子性 |
| PostgreSQL 聚合转换 | 生成 Writer 方法，匹配租户、ID、旧状态和版本，单条语句更新并记录审计。禁止手写代码直接引用 audit.Advance。检查 db/queries 中对保留列的 SET 赋值及有状态包直接改写。动态 SQL、间接指针及每个命令是否实际调用仍待验证 | 生成器 + 数据库条件更新 + ▲ CI 级 |
| 聚合状态图 | 检查完整组合的可达性、编码、终态与动作歧义，生成守卫调用与整体赋值。限制 Guard 为只读取事实的表达式，未排除同包绕过或证明持久化一致性 | 生成器 + Go 编译器（调用类型） |
| 聚合构造 | aggregate 子包隐藏实现，检查构造签名与私有字段。无法证明每个命令都使用聚合，亦不证明业务不变量 | 编译器（私有类型）+ ▲ CI 级（源码结构） |
| 业务时间和随机源 | 生成 Service.inputs，检查业务包直接引用 time.Now/Since/Until、标准随机包和 runtimeinput.Fixture。无法追踪第三方封装 | ▲ CI 级 |
| 业务包 / transport 文件按功能成簇、子包只嵌套在业务包下 | `appkit check`（`CheckLayout`）白名单校验 `internal/` 顶层目录（堵住平级包逃出 `internal/<domain>/**` 机检的洞），并禁止在 `internal/<domain>/` 下建 `model/service/repo/dto` 等按层子包；普通操作文件由 AK015 检查，其他文件命名与拆分粒度由 AGENTS.md「文件怎么分」约定 | ▲ CI 级（目录拓扑）+ 非阻断建议（业务/HTTP 生产文件超过 400 行）；命名仍按可读性 review |
| 要求幂等键的业务写端点 fail closed | `idem.ProtectWrite` 强制启用 `WithRequired`；把保护后的 handler 挂到相应 Registry 安全分类下，权限校验仍在回放之外 | ▲ 运行时守卫（显式采用后）；POST 也可用于登录/只读 RPC，框架不按方法推断业务语义 |
| 框架 DDL 与指南引用不漂移 | 框架仓测试从基础设施 `MigrationSQL` 派生表名，拒绝模板和 docs 中的建表副本；检查 GUIDE 的常见 `make` / `appkit` 引用及 lint README 与注册表一致 | ▲ 测试级；不执行指南 shell、不证明示例的外部环境可用 |
| 迁移 DDL 与查询/配置静态风险拦截 | `appkit check`（`CheckMigrationDDL` / `CheckQueries` / `CheckConfigs`）静态拦截事务内 `CREATE INDEX CONCURRENTLY`、缺 `DEFAULT` 的 `ADD COLUMN NOT NULL`、`ALTER COLUMN TYPE`、浮点列类型（`REAL`/`DOUBLE PRECISION`/`FLOAT`）、无确认的 `DROP TABLE`/`TRUNCATE`（已发布迁移中的单表 `DROP TABLE` 可用绑定原文件哈希和语句位置的独立审查记录，不改运行时校验）、`db/queries/*.sql` 中的 `SELECT *` 与无 `WHERE` 写查询、非 dev `config/*.yaml` 里的 `disabled`/明文私钥/明文 HTTP OIDC；`domain-ci.yml` 在 PR 期禁止修改/删除已合并迁移并执行 `govulncheck`；AppKit 自身 CI 跑同一个门禁（版本同源 `ruleset.GovulncheckVersion`，测试守住），避免框架把可达漏洞经 MVS 发给下游而自查不到 | ▲ CI 级：正则/语句切分与 YAML 静态检查，不替代真实数据库回放或大表锁评估 |

逃生舱（防止约束被政治性推翻）：带理由的 `//nolint`（nolintlint 强制）、
go-arch-lint 的存量违规"技术债合法化"清单、跨域报表/对账走**事件驱动读模型**
（官方模式，而不是放开跨 schema JOIN）。

### 源码注册候选

执行 `appkit viz -lint -category declaration -strict`，逐项目对照契约绑定与
`mount-candidates`。JSON 的 `mountCandidates` 给出文件、行列、调用名和可识别的
HTTP 方法。每个位置只计一次。相同路由在多个目标里注册会有多个位置。
动态路径与非 HTTP 的同名调用需要人工分类。候选本身不改变检查结论。

扫描覆盖 Domain 与 System 下非测试 Go 文件中的直接选择器调用
`MountPublic`、`MountAuthenticated`、`MountPermission`、`MountAuthScheme`、
`MountInternalService`、`MountOperation`、`MountUserProtocol`、`Mount`、`Handle` 与 `HandleFunc`。
跳过隐藏目录、vendor、node_modules、testdata 及与当前应用生成结果逐字节一致的文件。
构建标签和生成注释本身均不能排除文件。

额外的 `call: wrapper` 标记可能通过函数或闭包间接注册的位置。对至少有两个实参的调用，
检查首个实参是否以 `"GET /..."` 等方法和路径的字面量开头，包括拼接表达式。
函数名以 `mount` 或 `register` 开头时（忽略大小写），还检查首个实参中的字面量路径前缀，
以及前两个实参中的独立方法。独立方法后面至少需要两个实参。
方法可以是字符串字面量或本文件从 `net/http` 导入的 `MethodGet` 等常量，支持包别名。
直接注册和上述两类封装也识别方法加空格后拼接动态路径的写法。
扫描只按语法和文件导入名推断，不解析同名局部变量或其他包的常量。
已识别的直接选择器优先，只记录一次。报告不输出包装函数名、路径、实参或处理器内容。
该扫描会解析范围内的所有候选源文件，解析出错时拒绝提供局部清单。

这些线索可能包含发起请求的代码，也会漏掉参数完全动态的间接调用。
一个循环位置可以注册多个路由，同一条路由也可能经过多层函数。
迁移时按目标在隔离装配测试里核对实际注册的方法和路径，并按启用条件去重。

受管 Domain 的手写应用 Go 源码保留上述选择器名。无论是否声明特殊协议，检查器都拒绝直接使用及取方法值。
这项静态检查按名字匹配，业务字段或方法与注册名重名也会被拒绝。独立契约包另有检查。
多目标 System 仍按声明的 transport 边界检查，包内注册需要人工分类。包装函数的调用次数、方法值间接调用及
运行时挂载情况需要结合源码和宿主测试核验。候选数量不可直接当作业务入口数量。

## 8. 数据与运维约定

- **跨域引用是可选资源契约，不是全局 metadata**：同一通用域可在不同项目显式
  注入不同的版本化 `refs.Spec`，但同一资源身份/版本的生产者与消费者必须共享
  同一份定义，不能在各组合根静默改写语义。Schema 不访问其他域，不自动解析
  merchant → account → channel 等层级。`ValidateFilter` 只验证部分等值筛选条件，
  不生成 SQL、不保证索引或访问权限。需要 JSONB 时，迁移、参数化查询、热点
  原生列/表达式索引仍由资源自己的存储适配器维护；本轮没有 Scanner/Valuer、
  自动 DDL 或查询编译器。完整用法和边界见 [REFS.md](REFS.md)。
- **每域一个 Postgres schema**（单体单库多 schema；拆分后可平移为多库），独立迁移历史表；
  连接池按数据库共享而非按模块独占（防连接数爆炸）。每域恰好一个 schema
  （schema 名 = 域名），域代码、迁移与查询统一使用固定 schema 前缀。
- **租户域（`appkit new domain <name> -tenant`）**：单 schema 行级隔离，机制与边界见
  §5.5。选型对照：租户共享同一份数据模型、量级单库可容 → `-tenant`；域本身独占 → 默认；
  需要按运营方/平台做物理隔离 → 独立部署实例与独立数据库。形态一次选定。
- **迁移的施加时机是部署决策**：默认随进程启动（多副本经 advisory lock 串行，安全但
  N 个副本同时改 schema）；规模上来后改为 initContainer/Job 里跑 `<svc> -migrate`
  （只应用迁移即退出，不监听端口），服务副本再以 `appkit.SkipMigrations()` 起来。
  两条路径用的是同一份模块声明，不存在"迁移清单和服务清单不是同一份"的漂移。
  已应用的迁移内容不可变（sha256 守卫），改结构一律新增文件。
- **outbox/inbox/幂等/审计表每 schema 一套**，由脚手架的首个 migration 生成。
  已应用迁移不可改；若后续有框架结构变更，须在域仓库另起新的版本迁移文件。
- **relay 投递语义**：claim/lease 两段式（短事务租约后释放连接再投递，杜绝
  hold-and-wait 连接池死锁）；每次 claim 带 `claim_token` fencing，成功/失败/释放
  收尾都必须匹配当前 token，旧 owner 接管后不能污染新 owner；至少一次投递 + inbox 按 (consumer, event_id) 去重；
  失败指数退避、超过重试上限进死信（failed_at），毒消息不阻塞后续事件；
  批内保序尽力而为，跨批/退避后不保证全局序。
  死信有恢复通道：`outbox.DeadLetters`（`appkit outbox` 子命令即其运维面）
  列出失败原因、修好后按事件 ID 放回——attempts 归零、立即到期、按完整
  重试预算重走；放回只动死信态的行，未死或已发布的事件不受影响。
- **幂等 claim 带 fencing token**：TTL 接管后旧持有者的 Complete/Release/MarkExecuted
  必然失败，不存在旧 owner 覆盖新 owner 的窗口；TTL 必须大于 handler 最长执行时间。
  响应超过缓存上限或底层写出失败时转为 `executed` 终态（`IDEMPOTENCY_RESULT_UNAVAILABLE`），
  不释放 claim、不再次执行业务；同 key 后续请求只返回稳定的 409。业务提交后进程
  可能在 Complete/MarkExecuted 前崩溃，TTL 接管仍可能再次执行——框架不宣称 exactly-once，
  资金/写操作必须用业务唯一键、结果查询或对账收敛。
- **幂等指纹与键作用域可注入**（`idem.WithCanonicalizer` / `idem.WithKeyScope`，
  纯新增选项，默认行为不变）：默认指纹绑定原始字节，金额 "80" 与 "80.00"
  的重试会被判异 payload 而 422——入站 DTO 走 `money.ParseCanonical` 的域把
  同款口径接进中间件后，等值形态重试即回放，中间件层与业务层两套指纹不再
  各算各的。多租户/多账本用作用域键隔离键空间：存储键 = scope + 0x1f + key，
  键与作用域先过控制字节校验，跨作用域碰撞不可拼造（手拼 `{tenant}:` 前缀
  做不到这点）。换规范化口径是单向门：存量 payload_hash 全部失配而 completed
  记录不过期，旧键持续 422 到客户端换键为止。
- **Bus 可插拔**：单体单库用 directbus（relay 直投各域 inbox，无 broker）；
  拆分部署切 NATS/Kafka——同一 Bus 接口，部署形态切换不改业务代码；驱动在独立
  仓库 `github.com/forgeplex/bus`（`bus/natsbus`，Kafka 同级加入），按已发布版本
  引用。驱动不进主模块：它会经 MVS 给全部域仓库定依赖下限，只需要 DirectBus 的
  仓库不该被拖上 broker 客户端（根 go.mod 由 `TestRootModuleExcludesBrokerDrivers`
  守住）。DirectBus
  对无订阅 topic 返回 `ErrNoSubscriber`，relay 不会把空投递标记成功；bootstrap
  默认拒绝 `target != all` 继续隐式使用 DirectBus，特殊场景必须明确 opt-in。
  模块经 `reg.Consumer(topic, handler)` 声明消费（handler 用
  `outbox.InboxWithTransactor(pool, txr, schema, consumer, handler)` 去重，
  固定 schema 内的消费标记和业务写入共用事务），
  App 以 `appkit.Bus(...)` 装配；声明了消费者却未配 Bus 属启动错误（fail-fast）。
  持久化 Broker 可额外实现 `appkit.ManagedSubscriber`：`Connect` 在监听前完成，
  `Run` 作为受管 Worker 传播消费循环错误，`Ready` 接入 readiness；关停按
  `Drain → 等待 Run → Close` 执行。其 `Publish` 只有拿到 durable ack 才能返回成功。
- **业务层发事件不碰 infra 类型**：wiring 期构造 `outbox.NewPublisher(pool, schema)`，
  业务包按"接口放消费方"依赖单方法接口 `Publish(ctx, evt) error`。
- **长驻任务一律经 `reg.Worker(name, run)`**：框架起 goroutine、关停等它退出、异常退出
  上报主循环并触发关停。自己起 goroutine 的三种典型写错（关停不等、关停预算耗尽不放手、
  崩了没人管）都收在这一处。周期任务再套 `job.Every(pool, job.Task{...})` 拿跨副本互斥。
- **可观测性自动就位，业务不写埋点**：契约调用、Local Stream、outbox 投递与死信、周期任务、数据库查询
  五条路径由框架产出 RED 指标（HTTP 入站由 otelhttp 出，不重复埋）；Local Stream 另记活动数、首消息延迟、消息数、终态和满队列等待；SSE/WSS 另记传输帧数与应用载荷字节，WSS 记录协议错误和 Hub drain 强制关闭；outbox 积压深度与
  最老待投递年龄以 gauge 观测（告警看年龄而不是条数）。传输字节按 SSE ResponseWriter 实际接受量或 WebSocket JSON envelope payload 计算，不含 HTTP/RFC6455 framing、TLS、控制帧或代理封装；协议错误只表示被拒绝的应用帧，强制关闭按 Hub 管理连接去重。标签集在 `internal/metrics` 钉死，
  业务无法追加维度——指标事故几乎都源于"顺手加一个标签"。
- **跨边界元数据走 `callctx` 白名单**：契约 ctx 防火墙剥掉一切值，
  只有 request/tenant/caller 三个具名字段被放回；事件 meta 也由 outbox/relay
  快照与还原。但 HTTP 根入站是另一道信任边界：严格模式只保留 request id，
  unsigned 身份头会被清空；用户 tenant 由 authn 从已验 tid 重建，服务 caller
  来自已验 sub，租户/分区委托须通过显式策略。生成的 `NewSecureClient` 使用
  HTTPS 和每跳新服务凭证，不转发用户令牌；旧 `NewClient` 的 `callctx.Transport`
  仅传播候选元数据，不是身份证明。`apptest.ConformWithMeta` 可使用合法业务
  租户/分区对拍；真实严格 App + TLS 集成另验证完整身份链。
- **本地开发。** 普通业务改动在本仓运行 `make verify`。主动联调未发布代码时才运行 `appkit dev` 生成临时工作区，`go.work` 不提交。
  发版联动用 Renovate 自动升 require。私有库配 `GOPRIVATE=github.com/forgeplex/*`。
- **提交中断和外部结果确认**由领域使用稳定业务标识、查询和核对语义处理。框架提供受管事务、幂等回放、审计及 Outbox，详见[隔离恢复演练](RECOVERY.md)。外部状态不明时保留待确认记录，租约接管不授予再次执行外部操作的权利。

## 9. 风险与代价（诚实评估）

1. **appkit 是全系统单点**。MVS 在一个构建中选取统一版本。破坏性 minor 必须协调契约、域、组合仓的正式版本，逐层独立验收。根包只依赖标准库，模块契约与具体驱动解耦。
2. **多 repo 税是结构性的**：改一个跨域功能 = contracts、域 repo、psp 三处 PR + tag。
   go.work 只救本地不救发版。appkit 能减摩（dev/sync/Renovate/reusable CI），不能消除。
3. **双模式语义漂移压不死**：接口一致 ≠ 语义一致。ctx 防火墙、运行时守卫、拦截器对齐
   能压制大头，但"依赖低延迟的细碎调用"要靠 CI 定期以拆分模式跑集成测试 + review 文化。
4. **约束维护税**：analyzer 误报、golangci-lint 大版本升级、生成器上游演进都由 appkit
   吸收。前 6 个月需要高频修规则，否则团队对约束体系的信任会流失。
5. **仪式成本**：简单 CRUD 也要走三层 + 两套 codegen。这是刻意选择——脚手架把仪式的
   编写成本压到接近零，换取五年后代码仍然长在同一个形状上。

## 10. 落地顺序与状态

1. ✅ **appkit M0**（2026-08 已实现）：appkit.go（Module/Registry/Provide/Resolve）+ run.go +
   config + httpserver + apperr + telemetry + health + contract 边界。
2. ✅ **数据面**（2026-08 已实现）：tx/pgtx + money(+pgxmoney) + pgmigrate + outbox + idem。
   示例见 examples/greeter（双模式组合演示）。
3. ✅ **契约生成（2026-09 补全 client/server/openapi）**：`appkit gen contract`
   （contract.yaml → service.gen.go 接口与 DTO + wrap.gen.go + client.gen.go
   远程 client 含幂等有界重试 + server.gen.go + openapi.yaml 派生导出）、
   `appkit gen events|errors`（yaml → 事件类型/错误码常量）+ `ProvideContract` 闭环。
   生成物过 apptest.Conform 双绑定的证明常住于 internal/gen/genfixture；
   examples/greeter/greetapi 是全生成契约包的最小实例。剩余部分属于
   psp-contracts 仓库自身（建仓、搬入各域合约、oasdiff 门禁、tag 发布）。
4. ✅ **CLI + ruleset + lint**（2026-08 已实现）：
   - `appkit new domain|system`（域骨架 24 文件，基础迁移由 outbox/idem/audit.MigrationSQL
     运行期拼装——库函数是 DDL 唯一事实源；生成仓库可离线完整编译且通过自身 check/sync）
   - `appkit dev`（go.work 联调）、`appkit sync [--check]`（物化 golangci-lint v2 /
     go-arch-lint v3 配置 + CI 引用，带生成头与漂移检测）
   - `appkit check`（go.mod 域间依赖铁律、import 方向矩阵、SQL 跨 schema 扫描、迁移编号、
     规则集漂移）
   - `appkit schema [-check]`（迁移 → 一次性临时库 → `pg_catalog` → `db/SCHEMA.md` +
     `db/schema/`：表清单、按外键连通分量分簇的 Mermaid ER 图、每表 DDL/表格/一跳邻域图。
     `appkit check` 保持纯静态不碰 DB，所以这是独立命令 + 独立 CI 步骤）
   - `audit` 包（同事务审计）、`ruleset` 包、`.github/workflows/domain-ci.yml`（reusable）
   - `lint/` 嵌套 module：`moneyfloat`（金额禁浮点，-scope 圈定业务包、-skip 排除指标/基准包）、`ctxstruct`
     两个 go/analysis analyzer + `appkit-lint` multichecker
5. ✅ **隔离与运维面**（2026-08 已实现）：把"每个仓库一字不差、却最容易被改坏"的部分
   全部收进框架，用户仓库只留声明：
   - `bootstrap`（main() 的全部装配，位于只读 module cache）、`Registry.Worker`
     （长驻任务托管）、`App.Migrate` + `-migrate` + `SkipMigrations`
   - `pgmigrate` 迁移内容 sha256 不可变守卫（配 `.gitattributes` 的 `*.sql eol=lf`）
   - `callctx`（穿越契约 ctx 防火墙的元数据白名单，事件 meta 也可快照/还原；
     HTTP 根入站另受身份信任边界约束）
   - `job`（advisory lock 跨副本互斥的周期任务）
   - `internal/metrics`（五条路径的 RED 指标 + Local Stream 生命周期/消息/backpressure 指标 + SSE/WSS 传输帧/字节、WSS 协议错误/强制关闭 + outbox 积压 gauge + ManagedService 状态 gauge，标签集框架内钉死）
   - `apptest.Conform`（契约一致性套件：同一批用例过每个绑定，比对错误码/返回值/
     边界语义）+ `contract.Call` 在进 fn 前拦掉已死的 ctx——**§5.3 的四件套至此
     既是承诺也是可运行的断言**
6. **HTTP 安全边界（Issue #3）**：已落地显式 `SecurityMode`、
   四类 `Mount*` 与启动矩阵、最外层身份清洗、user-facing Ed25519
   配置收口、pprof 分类与 migrate-only 豁免；新增短期服务 JWT 的
   iss/aud/sub/exp/iat/kid 验证、显式委托及安全 HTTPS 契约客户端。
   internal/mixed 仍在配置缺失/无效时 fail-closed；机制与限制见 SERVICE_AUTH.md。
7. ✅ **ledger 等四项目代码试点**：完成接入代码修复及源码副本上的编译、隔离
   PostgreSQL race 验收；保留原业务模型与历史 SQL。详细范围及工程门禁见
   FRAMEWORK_ACCEPTANCE.md；此状态不表示业务已上线或迁移了现有数据。
8. ⬜ **psp 组合 repo（后续业务项目，非本轮框架发布前置）**：可先 `-target=all`
   单体上线，拆分是之后的部署决策而非架构决策；本轮不执行部署。
