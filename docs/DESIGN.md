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
| go-zero | "生成即约束"：结构由工具决定，手写空间小 | 私有 `.api` DSL（已有 OpenAPI，不再发明语言） |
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
   导出物（文档与 oasdiff 门禁的输入），不是第二份手写事实。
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
│   └── openapi.yaml             # 派生导出：文档 + oasdiff 门禁输入（非事实源，禁手改）
├── authv1/ merchantv1/ gatewayv1/ ...
├── go.mod                       # module github.com/forgeplex/psp-contracts
│                                #   零重依赖（stdlib + appkit 的 contract/apperr/callctx）
└── .github/workflows/           # 生成 drift check + oasdiff 门禁 + tag 发布
```

要点：
- 域 repo 和消费方 require 的是**生成好的 module**（版本锁定），而不是各自本地 codegen——
  杜绝各 repo 生成器版本不同导致的类型漂移。
- **方向是 contract.yaml → OpenAPI，不是反过来。** 初版设想 OpenAPI 手写为源、
  oapi-codegen 消费；落地时反转：契约的核心语义（粗粒度方法形态、幂等声明、
  错误身份 = 错误码）在 OpenAPI 里只能靠扩展字段旁挂，而 contract.yaml 与
  events/errors 同风格、校验报错带行号。openapi.yaml 退为派生导出——
  文档与 oasdiff 破坏性变更门禁消费它，但改契约永远从 contract.yaml 入手。
- 契约变更流程：改 contract.yaml → `appkit gen contract` 重新生成 →
  CI 跑 oasdiff（对 openapi.yaml 判破坏性）与 drift check（生成物未手改）→ tag。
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
- `contract-check` 对相同 schema version 做保守比较；V2 方法形态、消息字段、
  requiredness、cursor 映射和 terminal event 变化均参与兼容判定。V1 与 V2 之间
  不做隐式迁移；新增方法不能静默扩宽已有生成 interface。

## 4. 业务域 repo（以 ledger 为例，`appkit new domain ledger` 生成）

> **组织原则是 Go 惯用形态，不是 DDD 分层。** 包按"提供什么"命名（`ledger`、`postgres`、
> `http`），不按架构角色命名——`domain/app/adapter/port` 这类包名在 Go 里是反模式
> （包名读不出内容、必然 stutter）。多仓拓扑本身已完成 package-by-feature：
> 一个 repo 就是一个业务域；repo 内部只保留三条**方向性约束**（见下），不叠 DDD 楼阁。
> 参照：Go 官方 modules/layout、Ben Johnson Standard Package Layout。

```
ledger/                          # module github.com/forgeplex/ledger
├── go.mod                       # require: appkit、psp-contracts/go。
│                                # ★ CI 检查：require 里出现其他域 module 即失败
├── ledger.go                    # 唯一导出面：func Module() appkit.Module
│                                # （只被 psp 和本域 cmd/ import，别的域看不到也不需要看）
├── cmd/ledgerd/                 # 独立微服务部署入口：只装本模块，
│                                #   外域契约一律绑 Remote client（见 §5）
├── internal/
│   ├── ledger/                  # ★ 业务包：领域类型 + 不变量 + 业务逻辑/编排 + 所需接口
│   │   ├── account.go           #   按功能分【文件】，功能名前置成簇：account.go 放类型与
│   │   ├── account_service.go   #   不变量，account_service.go 放该功能的用例（同一个 *Service）
│   │   ├── posting.go  hold.go  #   域真的大了再按功能拆子包——嵌套在业务包下
│   │   ├── service.go           #   （internal/ledger/account、internal/ledger/posting），
│   │   ├── store.go             #   不按层拆、不拆成平级包（见下）
│   │   └── errors.go            #   service.go 只留 Service 本体与公共件；store.go 接口放消费方
│   │                            #   （Store 接口 + 外域窄接口）；errors.go = apperr + contracts 错误码
│   │                            # 允许 import：stdlib、appkit 无驱动包（tx/money/apperr/outbox
│   │                            #   接口面）、contracts 类型。禁止 pgx/gin/net/http（机检）
│   ├── postgres/                # ★ 全 repo 唯一允许 import pgx/sqlc 的包；实现 ledger 包的接口
│   │   ├── store.go             #   按表分文件，文件名 = 表名（复数）= db/queries 文件名
│   │   └── sqlc/                #   sqlc 生成物，禁手改，CI drift check
│   ├── http/                    # 对外 HTTP handler；契约端点直接挂 contracts 生成的
│   │                            #   NewHTTPHandler(包 WrapService 的实现)；业务路由只做
│   │                            #   DTO↔ledger 类型映射；禁业务规则/SQL（机检）
│   │                            #   每个资源一个文件（account.go / posting.go），handler.go 只留装配与公共件
│   ├── inbox/                   # 事件消费者：去重后调 ledger 业务包（处理外域事件）
│   └── module/                  # Module 实现：Register 里装配路由/迁移/consumer/health
├── db/
│   ├── migrations/              # ★ 只允许操作 "ledger" schema；
│   │                            #   每域独占 Postgres schema + 独立迁移历史表
│   ├── queries/                 # sqlc .sql 源；appkit check 扫描跨 schema 表引用
│   ├── SCHEMA.md                # 表清单 + 按外键分簇的 Mermaid ER 图（人的入口）
│   └── schema/                  # 每表一份 .sql（DDL，给 agent/grep）+ .md（给 review）；
│                                #   _appkit/ 下隔离框架表。全部由 appkit schema 从
│                                #   migrations 派生，禁手改，CI drift check（见 §7）
├── .golangci.yml                # appkit sync 物化（带 appkit 版本头），CI 校验未漂移
├── .go-arch-lint.yml            # 方向性约束矩阵
└── .github/workflows/ci.yml     # 一行 uses: forgeplex/appkit/ci
```

三条方向性约束（等价于 DDD 分层想保证的全部东西，但包更少、名字是 Go 的）：

1. `internal/ledger` **零 infra import**——纯业务，单测不需要 mock 泛滥；
2. **pgx/sqlc 只出现在 `internal/postgres`**——"repo 层外无 SQL"；
3. `internal/http`、`internal/inbox` **不得 import `internal/postgres`**——
   transport 必须经 ledger 包的接口走业务逻辑，不能抄近路。

Go 惯例细节：`ledger.Service` 是具体 struct（accept interfaces, return structs），
http 包直接依赖它，不为它预备接口；接口只出现在真正需要第二实现/测试替身的地方
（Store、外部渠道、外域契约）。

文件与子包怎么长（约定级，见 §7）：**按功能，不按层**。文件以功能名词前置成簇
（`account.go` 类型与不变量、`account_service.go` 用例、`account_test.go`），
`ls` 就按功能读得出结构；`service.go` 只留 Service 本体与公共件。域真的大了再把功能
拆成**嵌套在业务包下**的子包（`internal/ledger/account`），父包留共享词汇，每个子包
声明自己的窄 Store 接口、由 `internal/postgres` 一个结构体全部实现。两条禁令：
不按层拆（`internal/ledger/model|service|repo` 是 DDD 楼阁回魂，包名读不出内容、
必然 stutter）；不拆成平级包（`internal/account` 与 `internal/ledger` 平级会逃出
上面三条约束的机检——depguard、go-arch-lint 与 `appkit check` 都按
`internal/ledger/**` 圈定业务包，平级包里 import `net/http` 不会有任何告警）。

## 5. 组合 repo（psp）与组合机制

```
psp/                             # module github.com/forgeplex/psp
├── go.mod                       # require appkit + psp-contracts/go + auth/ledger/gateway/merchant
├── cmd/psp/main.go              # ★ 唯一 composition root（见下）
├── config/                      # dev/staging/prod.yaml，按模块前缀分区
├── deploy/                      # K8s：同一镜像，不同 Deployment 传不同 -target
│   ├── monolith/                #   -target=all
│   └── services/                #   -target=gateway / -target=ledger / -target=relay …
├── Makefile                     # make dev → appkit dev（生成 go.work，进 .gitignore 不提交）
└── .github/workflows/           # 集成 CI：拉各域 tag 编译 + 双模式集成测试
```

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

### 5.2 组装（psp/cmd/psp/main.go）

```go
modules := []appkit.Module{
    auth.Module(), merchant.Module(),
    ledger.Module(), gateway.Module(),
}
app := appkit.New(modules,
    appkit.Security(appkit.SecurityUserFacing),       // 必须显式；零值拒绝 Run
    appkit.Middleware(authn.Middleware(pub, issuer)), // user_facing 的主体重建器
    appkit.Target(cfg.Target),                       // "all" | "gateway" | "ledger,relay" …
    // target 之外的契约自动落到 Remote 绑定（contracts 生成的 HTTP client，实现同一接口）：
    appkit.Remote[ledgerv1.Service](func(*appkit.Registry) (ledgerv1.Service, error) {
        return ledgerv1.NewSecureClient(cfg.LedgerHTTPS, ledgerCredentials)
    }),
    // 其他远程绑定同样使用 NewSecureClient；credentials 的 Audience 与接收端一致。
)
app.Run(ctx)
```

机制（Loki 式 target）：
- 在 target 集内的模块本地实例化并 `Provide` 自己的契约实现；
- 被 `Resolve` 但不在 target 集内的契约，appkit 自动用 `Remote` 构造器满足；
- 同一镜像在 K8s 里以不同 `-target` 部署，即得 modular monolith ↔ 微服务切换；
- 模块内部通过 `Resolve[merchantv1.Service](reg)` 取依赖——类型是公开的 contracts 类型，
  解析发生在模块自己的代码里，psp 只做 Provide/Remote/target 配置。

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

   启动期校验分两档。`pgtx.VerifyTenantRLS` 按名点检：有 tenant_id 列的表
   必须四件齐，且连接角色不得 superuser/BYPASSRLS（否则 RLS 静默不生效），
   缺一样拒绝启动、点名表并附修复 SQL。`pgtx.VerifyTenantIsolation` 是严格
   形态，另外校验按名点检看不见的三件事：策略与上下文函数的**定义**必须是
   库函数的输出（同名策略或函数被改成恒真，点名拒绝）；租户表上不得另挂
   PERMISSIVE 策略（同类策略取并集，多一条就是放宽）；没有 tenant_id 列的
   表必须经 `pgtx.TenantExempt` 显式豁免——「故意不隔离」与「忘了加列」
   不再长得一样，与 `MountPublic` 是同一个道理。两种策略写法（裸调用 /
   子查询包裹）严格校验都认，存量域切过去不需要补迁移。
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

## 6. 请求完整路径（以"记一笔账"POST 为例）

| # | 层 | 做什么 | 禁止什么（执行手段） |
|---|---|---|---|
| 1 | HTTP 根链 | 最外层 identity boundary 清洗 unsigned 身份 → httpserver Base（request id / recover / OTel / access log）→ authn 验用户令牌重建 Actor/tenant → `Mount*` 路由守卫 → **idem claim**（独立短事务 `INSERT…ON CONFLICT` 占位：completed→回放缓存响应；executed→409 且禁止重执行；进行中→409；同 key 异 payload→422） | 绕过根路由分类（启动守卫）；业务逻辑写进标准中间件 |
| 2 | internal/http | 实现 contracts 生成的 server 接口；解码、结构校验、DTO↔ledger 类型映射 | SQL、pgx、import internal/postgres、业务规则（depguard + arch-lint） |
| 3 | internal/ledger（service.go 编排） | `tx.Do(ctx, fn)` 开事务；调不变量；经 Store 接口读写；经消费方接口发事件（wiring 注入 outbox.Publisher，同事务落表）；recovery point；审计 | import gin/pgx（depguard）；事务内跨模块调用（**运行时守卫**） |
| 4 | internal/ledger（类型与不变量） | 纯函数/实体方法：借贷平衡、币种一致、Money 精度 | 一切 I/O、float64（arch-lint + analyzer） |
| 5 | internal/postgres | Store 实现；sqlc Querier 从 ctx 取 DBTX（有 tx 用 tx 无则 pool）；业务表 UNIQUE 约束兜底幂等 | 业务决策；跨 schema 表引用（appkit check 扫 .sql） |
| 6 | 提交后 | 业务表 + outbox + 幂等结果 + 审计同事务 commit → relay（`-target=relay` 或同进程 worker）SKIP LOCKED 拉取 → Bus（directbus/NATS/Kafka）→ 消费方 inbox 去重 → usecase | — |

## 7. 约束落地对照表（诚实分级）

> 原则：能左移就左移；标不到"不可绕过"的，诚实标为"提高绕过成本"。
> 强度记号：★ 绕不过｜▲ 提高绕过成本｜✗ 尚未落地（写在这里是为了不假装它已生效）。

| 规则 | 落点 | 强度 |
|---|---|---|
| SSE 不暴露双向能力 | `contract.ServerStream[T]` 仅含 `Recv/Close`，生成式 SSE dial 返回该接口；`ClientStream` 保留双向方法 | ★ 类型/代码生成级；Local/SSE/WSS 的共同接收语义由 `streamtest.VerifyServer` 验证，双向另由 `Verify` 验证 |
| 出站自动观测不削弱服务认证与传输策略 | 生成 Unary 与 `NewSecureHTTPClient` 共用 `outbound.InstrumentTransport`；SSE/WSS 复用 secure client，101 body 保留升级接口；HTTPConfig 只提供连接预算 | ▲ 生成装配 + 运行时守卫 + TLS/collector 测试；手写 transport 仍可绕过观测，配置不能证明下游运行时启用 |
| Stream 不继承 Unary 调用期限与值边界 | `contract.OpenLocal` 显式校验事务、应用 `Firewall`、根最大时长/idle policy 与有界双向队列；`contract/streamtest` 锁定 Local 行为；SSE 与 WSS adapter 分别锁定 framing、per-frame deadline、背压、取消、终态、凭证过期及 Host drain | ▲ 运行时 + 本地/HTTP 集成测试；含 Local、SSE 与 WSS 传输测试，不代表 required CI、下游运行、发布或业务验收 |
| WebSocket 连接准入与应用消息速率有有限边界 | `NewWebSocketHubWithLimits` 要求显式 `MaxConnections` 与双向帧/字节速率及 burst；Hub 在 Upgrade 前原子计算 pending+active；每连接只对应用 `data` 帧 paced backpressure；旧无界 Hub 无法 Start/接纳 Upgrade | ▲ Hub/连接运行时守卫 + 并发/速率/取消本地测试；仅单 Hub 与单连接预算，不是跨副本全局配额 |
| 同契约的多个实例不误回退到无名绑定 | `ProvideContractNamed` / `ResolveNamed` 精确匹配 `(Go 类型, 实例名)`，共享启动期重复/缺失/循环检查 | ▲ 运行时装配级；名字不是租户隔离或消费方 binding manifest |
| 多实现扩展集合不污染 binding 命名空间 | `Contribute` 使用独立 `(reflect.Type, name)` map；target 过滤后仅对已注册条目 eager 构造一次，保留 Module 并稳定排序；`ResolveContributions` 只读缓存快照 | ▲ Register/启动解析守卫 + 本地测试；不提供授权或租户隔离语义 |
| Agent 不用旧生成结果覆盖已修改的目标 | plan 绑定输入及全部输出的选定文件快照，`apply` 在协作锁内复核；schema 另绑定迁移/产出目录成员 | ▲ 工具运行时级；非整个仓库摘要，外部编辑器不受锁约束 |
| 多文件生成失败可恢复 | 同文件系统暂存、备份、持久日志、回滚与 exact-plan replay | ▲ 工具运行时级；非外部读者的全局原子可见性，非授权/签名证明 |
| 生成入口按编译目标裁剪驱动 | 同一 `entry.Main` 使用公共启动流程，只有数据库目标引入 PostgreSQL 适配器。无库程序拒绝 `-migrate` | ▲ 编译与进程实测。`internal/assembly` 编译两个独立程序并发请求，覆盖驱动依赖和关停。含数据库模块的组合程序仍编译所选能力的并集 |
| 受管原子写 | `(*pgtx.Transactor).Atomic` 提供限回调使用的 `*pgtx.Writer`，每次发出 SQL 前检查事务、池、登录和执行角色、租户及保存点。在 `Atomic` 内，`audit.Record` 与 `outbox.Publish` 只接受同一受管执行器，已有 `Recorder` 和 `Publisher` 也通过 `From` 使用它。`View` 独立使用只读事务 | ▲ 类型、运行时与真实 PostgreSQL。角色取池配置的登录用户，每次检查有额外往返。旧 `Do` 和 `From` 保留原接口，无法替未迁移的代码证明原子性。写入能力与 pgx 事务一样仅限顺序使用 |
| v2 包授权 | `internal/manifest` 解析同一声明，`appkit check` 按完整 import 路径检查生产、测试、嵌套模块，`sync` 给域生成 depguard 精确允许项。新域的 `make lint` 与共享 CI 进入 `contract` 子模块，使用根配置单独检查依赖方向 | ▲ 静态检查与真实 lint。模块许可不授予包，包许可不装配服务。v1 继续按旧语义解析，声明变更需独立审查 |
| 启动预检 | 注册期 `DeclareDependency[T]` 区分可选及具名服务，按 target 查找本地优先的精确实例，校验已声明的模块环、路由、迁移和启动所需的总线能力。Setup 后重验，所有路由构建成功后才订阅 | ▲ 注册与运行时。仅迁移不解析业务，嵌入不订阅。手写 Setup 才暴露的动态依赖仍可能晚于迁移，不能验证远端可用性 |
| 独立核对边界变化 | [boundary](BOUNDARY.md) 从受保护工具、基线读取候选声明、规则、工作流及具体例外，绑定到该仓库与差异摘要 | ▲ 本地差异检查。只有在仓外可信源安装必需检查并独立维护批准时才约束合并，候选自报无效 |
| 正式依赖与本仓候选可区分 | [域仓共享 CI](../.github/workflows/domain-ci.yml) 关闭工作区，根模块和嵌套契约分别用只读模式验证，拒绝实际使用的本地目录替换。契约变更或缺少比较基线时，在临时工作区单列候选结果 | ▲ CI 级。新骨架的 `make verify` 忽略联调工作区。候选通过不能抵消正式失败，发布前仍须核对实际版本和消费仓采用的工作流 |
| 契约生成检查不改工作区 | `gen contract -check` 复用内存 renderer；V1 比对五份产物，V2 比对独立的四份 `_v2` 产物 | ▲ 本地/CI 级；不等于跨版本语义兼容检查 |
| 复用模块升级不靠肉眼猜测 | `internal/acceptance` 的四个独立 Go module 验证两消费者共享实现、兼容升级与指定编译拒绝；含本地/HTTP 边界断言 | ▲ 测试/CI 级；只证明夹具及断言范围，不是任意业务语义证明 |
| 契约升级的结构性破坏可提前发现 | `contract-check` 比较 V1 方法/字段/路径/重试语义；V2 另比较调用形态、方向字段、cursor 与终态元数据 | ▲ 本地/CI 级；保守模型门禁，不替代通用 OpenAPI、滚动版本或消费方测试 |
| Agent 初始化/单文件生成共享同一事实源 | events/errors/wrap 使用捕获字节的纯 renderer；new 的直接生成和计划复用内置模板及 DDL 库函数 | ▲ 工具运行时级；new 只 create，wrap 显式选接口源文件 |
| Schema 计划不漏掉新增迁移或误清手写文件 | 捕获迁移内容为不可变 fs.FS；v1alpha2 绑定迁移及输出目录成员；只为带生成头的旧文档规划删除 | ▲ 工具运行时级；SQL 在授权的临时库执行而非沙箱，apply 是离线文件变更 |
| 域 repo 互不依赖、看不到彼此实现 | 独立 module + internal/ + CI 检查 go.mod require 清单 | ★ 编译器级，不可绕过 |
| 跨域只经契约类型 | 唯一可见类型就是 contracts 生成接口 | ★ 编译器级 |
| 契约/事件/错误码单一事实源 | 只有生成物，无手写类型 | ★ 生成级 + drift check |
| http 包不写 SQL、业务包零 infra import、通用正确性与安全基线 | depguard + go-arch-lint + golangci-lint 后端基线（`bidichk`/`bodyclose`/`contextcheck`/`durationcheck`/`errchkjson`/`errorlint`/`exhaustive`/`fatcontext`/`gosec`/`modernize`/`nilerr`/`nilnil`/`noctx`/`rowserrcheck`/`sloglint`/`sqlclosecheck` + `forbidigo` 禁 `fmt.Print*`、`time.NewTicker/Tick`、`http.Error`、全局 `http.Get/Post/DefaultClient`、`os.Exit`、`log.Fatal*/Panic*`、`http.ListenAndServe*`、`signal.Notify*`）：配置由 `appkit sync` 物化，CI 先验未漂移**再按它跑这两个检查器**，版本与域仓库 `make lint` 同源（`ruleset.GolangciLintVersion` / `ArchLintVersion`） | ▲ CI 级，nolint 需写理由 |
| 公开内置适配器的依赖方向 | 域在 `.appkit.yml` 声明 `builtinPackages: true` 后，`appkit sync` 将 `builtin/` 及其子目录归入 `builtin-adapters` 组件。域名仍可取 `builtin`，其业务包位于 `internal/builtin/`，属于 `domain` 组件。适配器可使用同组件、合约、领域代码和模块根公开 API，不能直接依赖 PostgreSQL 或 HTTP 适配器。 | CI 检查 |
| Go 层禁止的写法（金额、事务、身份、JSON、错误、后台任务等） | [appkit-lint 检查器清单](../lint/README.md#检查器) 是唯一清单；其中业务包默认拒绝直接构造普通错误和直接读系统时钟；域 `internal/postgres` 的可识别 pgx 调用拒绝内联动态 SQL 拼接 | ▲ 本地 `make lint` 与 CI 同版本；静态规则不证明所有返回错误都有错误码，也不追踪 SQL 变量或跨函数数据流；存量可用 `.appkit-lint-baseline.json` 冻结（analyzer+文件+消息+次数，不含行号），新债仍红——基线是偿还清单，不是免检名单
| 事务不泄漏到业务代码 | pgtx 回调式 API，业务只见 ctx | ★ API 设计级 |
| 事务内禁跨模块调用 | contract.Call 运行时守卫（HasTx 检查）；前提是调用经生成 wrapper（ProvideContract 强制包裹；生成物由 `appkit gen contract` 产出） | ▲ 运行时级，测试即暴露 |
| 忘发事件不可能 | outbox.Publish 是事务 API 的一等公民 | ★ API 设计级 |
| 生成物禁手改 | CI 重新生成后 `git diff --exit-code` | ▲ CI 级 |
| appkit/contracts API 变更审查 | 0.x 阶段 `ci.yml` 的 `apidiff` 输出非阻断变更报告供发版审查，合同变更用 `contract-check` / `oasdiff` 门禁 | ▲ CI 级 |
| CI 本身不可绕过 | reusable workflow 从 appkit module provenance 解析并固定完整 commit SHA、第三方 Action 固定 commit SHA、默认 `contents: read`；main/release tag protection + required checks | 组织级（仓库 ruleset 必须另行配置，见 `docs/CI_SECURITY.md`） |
| 启动装配改不坏 | `bootstrap.Main` 收走 main() 的固定装配，代码在 module cache（0444 只读）；用户仓库的 main 只声明模块清单 | ▲ 物理级：改不动，但可绕开自己写 main（骨架默认不绕） |
| HTTP 安全模式不能遗漏 | 仅在启用业务 HTTP 时 `App.Run` 与 Bootstrap Profile 才校验 `SecurityMode`；bootstrap 还要求 `security.mode`，并把 `disabled` 限于 `env=dev`；Headless 无业务 HTTP，Probe-only 走独立的 loopback/认证策略；`App.Migrate` 显式豁免 | ▲ 运行时 + 装配级：业务 Listener 零值不能启动；调用方仍可显式选 `SecurityDisabled`（测试/开发逃生口），自建 Listener 不在该边界内 |
| Headless 不静默丢弃 HTTP 行为 | `appkit.Headless()` 在 route/pprof 校验处拒绝已声明业务路由；Bootstrap 把关闭的 Bus/Migrations capability 覆盖性写入 App，并在声明 Consumer/Migration 时 fail-fast | ▲ 运行时守卫 + 测试级；只覆盖 Registry 声明面，模块自行开启的网络 Listener 仍须由调用方治理 |
| Probe Listener 默认不暴露公网 | `ProbeOptions` 默认 `127.0.0.1:8081`；非 loopback 需显式确认网络边界并提供认证 middleware；处理器只匹配两个精确路径 | ▲ Bootstrap 装配级：不可信 middleware 的认证强度无法静态证明，网络策略仍须独立验证 |
| OS Signal 不被多个层重复拥有 | `App.Run` 与 `bootstrap.Runner.Run` 是进程入口；`App.Start` / `Core.Start` / `Core.Execute` 不注册框架 Signal Handler | ▲ API 路径 + 子进程测试级；应用仍可自行安装 handler，必须避免与框架入口叠加 |
| Core 资源按依赖逆序关闭 | `Core` LIFO cleanup stack：可选资源先关、Telemetry 最后 flush；一项失败不跳过后续 hook，错误通过 `errors.Join` 保留 | ▲ 运行时 + 测试级；只保证注册入 Core 栈的资源，外部资源要显式纳入生命周期 |
| 严格模式没有未分类根路由 | 裸 `(*Registry).Mount` 已移除，只提供 `MountPublic`/`MountAuthenticated`/`MountPermission`/`MountInternalService`，全部 Setup 后、listen 前校验模式矩阵并包上用户/权限/服务 guard | ★ 编译器级（无未分类挂点）+ ▲ 运行时守卫（模式矩阵） |
| 网络身份输入不继承为可信 ctx | 所有安全模式统一将 `identityBoundary` 强制在可配 Middleware 最外层，清 Actor/ServicePrincipal/tenant/caller 及三个 unsigned 头；`HTTPServer` Option 之后统一强制恢复根 handler | ▲ 运行时信任边界：中间件顺序和 Handler Option 不能把边界挪掉，但边界内的受信 Middleware 若重新信头仍可自伤 |
| 服务身份验证 | `authn.ServiceVerifier` 验证固定类型的短期服务 JWT，静态 iss+kid+sub、单一 aud、exp/iat；非空委托默认拒绝；bootstrap 先验配置 | ▲ 运行时 + 装配级：策略/公钥配置属于受信组合根；不提供任意 wiring 沙箱 |
| 安全远程契约 | 仅生成 `NewSecureClient` / `NewSecureClientV2`（旧未认证 `NewClient` 已移除），强制凭证 provider 与 HTTPS、绑定 origin、禁止重定向/弱 TLS、清除上游凭证 | ★ 编译器/生成级 + ▲ 出站守卫 |
| pprof 不暴露在用户面 | `user_facing + Pprof` 启动拒绝；internal/mixed 的每个 pprof handler 包 InternalService guard；disabled 仅作 bootstrap `env=dev` / 直接 App 测试 | ▲ 运行时：内部模式还须配置有效服务验签器 |
| 规则集不被改松 | `appkit check` 内联 `ruleset.Check`（配置缺失同样算漂移），不再只靠 CI 那一步 | ▲ 本地+CI 级 |
| 已应用的迁移不可变 | 历史表存内容 sha256，启动期逐个比对，不符即 `MIGRATION_DRIFT` 拒绝启动；`.gitattributes` 钉 `*.sql eol=lf` 消除跨平台误报 | ★ 运行时级，启动即暴露 |
| 租户域跨租户泄漏 | RLS（ENABLE+FORCE+隔离策略+读全部策略，`pgtx.TenantPolicySQL`）+ 事务级 GUC（`pgtx.NewTenant` 的 Do）；Setup 期 `pgtx.VerifyTenantRLS` 即严格校验（与 `pgtx.VerifyTenantIsolation` 等价，两个名字同一校验）：逐表要么带 tenant_id 挂全两条策略、要么是基础设施表、要么经 `pgtx.TenantExempt` 显式豁免；策略与上下文函数的定义必须是 `TenantPolicySQL`/`TenantScopeSQL` 的输出；租户表上不得再有额外的 PERMISSIVE 策略；连接角色不得是 superuser/BYPASSRLS。缺件、被改松、多挂宽策略、漏声明无租户表都启动即拒并点名表 | ★ 存储级 + ★ 装配期启动守卫：漏写 WHERE 只会查不到行/写入被拒；启动期把「同名策略改成恒真、另挂 PERMISSIVE、新增无 tenant_id 表」三件都拒掉。只在启动期看一眼，启动之后再改策略要到下次启动才发现；视图不在校验视野内。存量域升级后若有未豁免的无租户业务表须用 `pgtx.TenantExempt` 声明（`appkit tenant-exempts` 生成候选清单）；脚手架生成物调用 `VerifyTenantRLS`，新域天然走严格校验 |
| 跨租户读只能是显式、只读、不传播 | `tx.WithReadAllTenants` 是进程内 ctx 标记（不进 callctx：防火墙剥掉、事件不带）；落成第二个 GUC `app.tenant_scope`，与租户值那条通道（令牌 tid）分离；策略只对 SELECT 放开，写入的 WITH CHECK 不变；标记须在最外层 Do 之前打，嵌套内切换报错 | ★ 存储级：写全部模式不存在；「谁能打标记」归 `reg.Require` 跨租户码 + 用例纪律（约定级） |
| 租户身份只能来自已验证凭证 | 严格 HTTP 边界先清除 ctx tenant 与 unsigned 头；OIDCVerifier 从已验令牌重建 Actor/Tenant，ServiceVerifier 从授权后的签名委托重建范围 | ▲ 中间件级：标准 bootstrap 可执行；自写受信 Middleware 仍可错误地授予权限 |
| 嵌套事务不改变外层隔离范围 | `pgtx.Do` 绑定 tenant 模式、tenant ID、read-all、实际 schema 与具体事务句柄，内层重绑或无法验证的 raw pgx.Tx 在 savepoint 前拒绝 | ★ 运行时守卫：同范围嵌套保留，错误可由外层处理；不是阻止受信代码直接执行 SET LOCAL 的 SQL 沙箱 |
| 没人跑迁移不可能 | 登记了迁移却既无 `Migrator` 又无 `SkipMigrations()` → 启动报错；`-migrate` 无 `database.url` 亦报错 | ★ 装配级 fail-fast |
| 独立 sqlc 快照不与迁移脱节 | 脚手架分发独立 schema 工具，在随机临时库回放迁移并读取 catalog，生成 `db/schema.sql` 与来源锁；采用后普通测试检查摘要，带测试 DSN 时重放逐字比对 | ▲ 生成/CI 级：默认仍读取 migrations；仅离线哈希不证明数据库一致。快照仅支持一个 PostgreSQL SQL 项，不支持的结构失败；不是 SQL 沙箱或部署备份 |
| schema 文档不与迁移脱节 | `appkit schema` 把 `db/migrations` 应用到一次性临时库（复用生产的迁移 runner）再读回 `pg_catalog`；在固定数据库环境、可复现迁移下生成确定性文档，不承诺跨 PostgreSQL/扩展/模板库或随机 SQL 的绝对纯函数。CI 一步 `-check` 比对，缺文件/被手改/删表后的残留都算漂移。渲染不了的特性（原生分区表、生成列、继承…）点名报错；RLS 如实渲染（策略被删/FORCE 被摘即漂移） | ▲ CI 级，**有个洞**：`db/SCHEMA.md` 与 `db/schema/` 都不存在时打条 `::notice` 后放行；从不启用的仓库永远不被检查，跑过一次 `make schema` 就永久转严。新增检查随 appkit release + sync 显式进入下游，不会由 main 突然扩散。 |
| service-role 权限声明不靠手抄 SQL | `db/access.yaml` 经 `appkit db-access validate\|render\|check` 严格解析；登录角色及秘密只能外部管理，permission role 固定 NOLOGIN/NOSUPERUSER/NOBYPASSRLS/NOCREATEDB/NOCREATEROLE；标识符白名单、确定性 SQL 与拒绝覆盖已有文件把声明转成可审查的追加 migration；RLS policy 集合和 catalog 定义在 apply 时精确匹配 | ▲ 生成/静态检查 + RLS catalog apply 守卫：当前能证明 manifest 合法、生成物同源及声明时 policy 无缺失/额外/定义漂移，**尚不能证明数据库完整实际 ACL、继承/PUBLIC 有效权限或 RLS 谓词业务行为**；删掉旧 grant 不会自动推导 REVOKE，须在新 manifest 显式列入 forbidden/reconciliation，后续仍需 catalog verifier 与真实低权限行为测试 |
| 表有说明（`COMMENT ON TABLE`） | 缺的表在 `db/SCHEMA.md` 表清单里标 ⚠ 缺说明并给出该补的那一句；`appkit schema -check` 在 CI 里逐表打 `::warning` 注解 | ▲ 软约束：不阻断 CI（刻意的，存量仓库不会突然红），且 `db/SCHEMA.md` 带 `linguist-generated` 在 PR diff 里默认折叠——⚠ 没人主动打开就看不见，::warning 注解是让它浮出水面的那一半 |
| 长驻任务死了必被发现 | `Registry.Worker` 托管：异常退出上报主循环并触发关停；需要资源生命周期的组件用 `ManagedService`（Critical/Optional、Ready、反序 Drain/Close） | ★ API 设计级 |
| ctx 只能传白名单元数据 | `callctx.Meta` 是具名字段的 struct 而非 map，防火墙剥值后只放回它 | ★ 编译器级：塞不进去 |
| 周期任务多副本不重跑、后台协程托管 | `job.Every` 用 Postgres advisory lock（session 级，连接断开自动释放）；`forbidigo` 禁裸 `time.NewTicker/Tick`，`appkit-lint:nogoroutine` 禁生产代码裸 `go` 语句（有界并发可 `//appkit:ignore nogoroutine -- <理由>`） | ▲ API 设计级 + CI 级：绕过需显式带理由豁免 |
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
| 业务包 / transport 文件按功能成簇、子包只嵌套在业务包下 | `appkit check`（`CheckLayout`）白名单校验 `internal/` 顶层目录（堵住平级包逃出 `internal/<domain>/**` 机检的洞），并禁止在 `internal/<domain>/` 下建 `model/service/repo/dto` 等按层子包；文件命名与拆分粒度仍由 AGENTS.md「文件怎么分」约定 | ▲ CI 级（目录拓扑）+ 非阻断建议（业务/HTTP 生产文件超过 400 行）；命名仍按可读性 review |
| 要求幂等键的业务写端点 fail closed | `idem.ProtectWrite` 强制启用 `WithRequired`；把保护后的 handler 挂到相应 Registry 安全分类下，权限校验仍在回放之外 | ▲ 运行时守卫（显式采用后）；POST 也可用于登录/只读 RPC，框架不按方法推断业务语义 |
| 框架 DDL 与指南引用不漂移 | 框架仓测试从基础设施 `MigrationSQL` 派生表名，拒绝模板和 docs 中的建表副本；检查 GUIDE 的常见 `make` / `appkit` 引用及 lint README 与注册表一致 | ▲ 测试级；不执行指南 shell、不证明示例的外部环境可用 |
| 迁移 DDL 与查询/配置静态风险拦截 | `appkit check`（`CheckMigrationDDL` / `CheckQueries` / `CheckConfigs`）静态拦截事务内 `CREATE INDEX CONCURRENTLY`、缺 `DEFAULT` 的 `ADD COLUMN NOT NULL`、`ALTER COLUMN TYPE`、浮点列类型（`REAL`/`DOUBLE PRECISION`/`FLOAT`）、无确认的 `DROP TABLE`/`TRUNCATE`（已发布迁移中的单表 `DROP TABLE` 可用绑定原文件哈希和语句位置的独立审查记录，不改运行时校验）、`db/queries/*.sql` 中的 `SELECT *` 与无 `WHERE` 写查询、非 dev `config/*.yaml` 里的 `disabled`/明文私钥/明文 HTTP OIDC；`domain-ci.yml` 在 PR 期禁止修改/删除已合并迁移并执行 `govulncheck`；AppKit 自身 CI 跑同一个门禁（版本同源 `ruleset.GovulncheckVersion`，测试守住），避免框架把可达漏洞经 MVS 发给下游而自查不到 | ▲ CI 级：正则/语句切分与 YAML 静态检查，不替代真实数据库回放或大表锁评估 |

逃生舱（防止约束被政治性推翻）：带理由的 `//nolint`（nolintlint 强制）、
go-arch-lint 的存量违规"技术债合法化"清单、跨域报表/对账走**事件驱动读模型**
（官方模式，而不是放开跨 schema JOIN）。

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
  `outbox.InboxWithTransactor(pool, txr, schema, consumer, handler)` 去重；普通域的
  兼容入口 `outbox.Inbox` 使用 plain `pgtx.New`；routed 域传空 schema，让同一
  事务级 `search_path` 同时定位 inbox 与业务表），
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
  只有 request/partition/tenant/caller 四个具名字段被放回；事件 meta 也由 outbox/relay
  快照与还原。但 HTTP 根入站是另一道信任边界：严格模式只保留 request id，
  unsigned 身份头会被清空；用户 tenant 由 authn 从已验 tid 重建，服务 caller
  来自已验 sub，租户/分区委托须通过显式策略。生成的 `NewSecureClient` 使用
  HTTPS 和每跳新服务凭证，不转发用户令牌；旧 `NewClient` 的 `callctx.Transport`
  仅传播候选元数据，不是身份证明。`apptest.ConformWithMeta` 可使用合法业务
  租户/分区对拍；真实严格 App + TLS 集成另验证完整身份链。
- **本地开发。** 普通业务改动在本仓运行 `make verify`。主动联调未发布代码时才运行 `appkit dev` 生成临时工作区，`go.work` 不提交。
  发版联动用 Renovate 自动升 require。私有库配 `GOPRIVATE=github.com/forgeplex/*`。
- **对账（reconciliation）是 PSP 一等公民**：appkit 提供 recovery point 表约定与
  对账 worker 骨架（比较 gateway 侧与 ledger 侧状态、外部渠道对账文件），不是运维脚本。

## 9. 风险与代价（诚实评估）

1. **appkit 是全系统单点**。MVS 依赖钻石要求 appkit 近乎永久向后兼容；核心稳定面
   只依赖 stdlib 正是为此（gin/pgx 换代不波及 Module 契约）。仍需一个实质"框架 owner"。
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
