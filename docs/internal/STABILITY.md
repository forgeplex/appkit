# v1.0 稳定面与版本支持政策（候选）

状态：#42 的候选政策，供试点证据评审；本文件不等于 v1.0 Go/No-Go、发版或下游业务验收。

## 稳定面

除下方明确列出的实验 API 外，已发布的公开 Go API、文档化配置、CLI 输入和版本化 manifest，作为 v1.0 稳定候选面。`internal/` 不属于公开承诺。普通项目只遵循[受管应用指南](../APPLICATIONS.md)。下表是 v1.0 候选承诺。0.x 允许通过 minor 移除旧入口，破坏性变更要有 API 差异、迁移步骤与验收证据。

| 面 | v1.0 候选承诺 | 边界与证据 |
|---|---|---|
| Go API | 主模块与嵌套 `lint` 模块中已发布公开包的导出标识符保持源码兼容；新增能力优先加法表达。根包核心与 `tx` 的标准库边界继续保持。 | CI 分别对三个模块运行 `apidiff`（0.x 非阻断报告），基线为最新发布 tag；它覆盖各 module 的导出 API，包括实验 API。通过 apidiff 只证明 API 形状兼容，不证明默认行为、配置或业务兼容。 |
| 配置 | GUIDE 中记录的键名、含义、验证与默认值构成配置契约；已有合法配置不得被静默重解释。 | 新配置应可选并有安全默认值。改变稳定配置的既有含义，须作为不兼容变更处理；安全修复例外必须在发布说明中写明影响和迁移办法。 |
| CLI | GUIDE 中记录的命令、参数和退出语义构成稳定输入面；可加新命令/参数，不得静默改写现有含义。 | 面向人的帮助/诊断文本不是机器协议。机器可读输出只有在带稳定版本 schema 并明确列入本表后才算稳定；带 `alpha` 的格式仍属实验。 |
| `.appkit` 源文件 | `syntax = "v2"` 的领域接口和 HTTP 服务共用已有操作模型。 | 旧 YAML 与 v1 语法需要[显式迁移](../DSL.md)，不影响 `.appkit.yml` 与 `contract.yaml` 的格式版本。 |
| Manifest / 契约 | `.appkit.yml` v2 与 `contract/contract.yaml` v1 为受管项目输入。v0.22.0 移除 `.appkit.yml` v1。`db/access.yaml v1`、`codes.yaml v1`、`events.yaml v1` 和 `contract.yaml v1` 是版本化输入；已发布版本继续按原语义解析。`contract.yaml v1` 继续只表示 Unary。 | `contract.yaml v2` 的 Streaming 部分仍实验性。新增字段须保留旧版含义；不兼容语义使用新版本，不做隐式升级。`refs.Spec` 描述的是消费方业务资源规范，AppKit 只校验结构，不拥有其业务含义或版本策略。 |
| HTTP 和调用语义 | 已发布方法、URL、认证要求、错误语义及租户范围须显式迁移。受管程序统一使用生成的 `entry.Main`。 | 本地和远程契约保留事务守卫、上下文隔离、超时与错误规范化。改契约时按[验收说明](FRAMEWORK_ACCEPTANCE.md)验证受影响组合。请求回放、业务完成和事件投递分别按[恢复说明](../reference/OPERATIONS.md)验证。 |
| 生成物 | 稳定输入的生成结果必须能用对应 AppKit 版本编译，并由 drift 检查器验证；改生成格式需有升级说明。 | 生成文件是派生物，不手改。`contract.yaml v1` 生成物继续逐字节稳定；其他生成器/脚手架升级须审阅实际 diff，脚手架产物须通过自身 `appkit check` 与编译。任意业务语义不由生成器保证。 |
| 数据库迁移 | 已应用 migration 的编号、内容和 checksum 不可变；框架结构变化通过新的追加 migration 表达。 | 每个下游负责在隔离数据库验证其真实升级与前向修复。API 兼容或框架本地 DB 测试不等于任一业务库迁移已验收。 |

以上每项稳定承诺的窗口覆盖整个 v1 主版本。格式代号与 Go 模块版本独立，例如 `.appkit.yml` v2 无需等待框架 v2。迁移旧输入要先实现新版本解析和差异检查，再提供显式转换、验证和回退说明。禁止通过升级工具静默换格式。旧路由退役还需实际调用方确认迁移。已应用的 SQL 历史在任何版本均不得改写。

### 暂不纳入 v1.0 稳定承诺的 API

按已接受的 [ADR-0047 §8](../adr/0047-app-host-and-streaming.md#8-generationreload-和-v10-稳定面)，以下新增 API 不因已合并或有本地测试而自动稳定：

- Headless / 新 Host Profile 入口：`appkit.Headless`、`appkit.WithoutHTTP`、`App.Start`、`RunningApp`、`ManagedService` / `ManagedServiceFactory`，以及 `bootstrap` 的 `Core`、`Runner`、`ProfileOptions`、`ProfileDeps`、`Capabilities`、`ProbeOptions`、`RunningProfile` 及其配套生命周期 API。
- Streaming：`contract` 的 `Stream`、`ClientStream`、`StreamConfig`、`StreamHandler`、`OpenLocal` 和 `contract/streamtest`；`httpserver` 的 SSE 与 WebSocket handler、Hub、配置、限额和 secure client API。
- Registry Contribution：`appkit.Contribution`、`Contribute`、`ResolveContributions`。

以上三类能力按 ADR 的首个消费方和第二个独立消费方完成真实升级与运行验收，且 ADR 与兼容检查就绪后，才可逐项提升；否则保持实验性或明确排除，不阻塞 Go/No-Go。Streaming 当前仍是实验性；GUIDE 示例正确不代表下游运行验收已经完成。

“实验性”表示不承诺其业务语义/长期稳定面，不表示 CI 放行破坏性 API 变更：当前 `apidiff` 仍检查以上所有导出 API。任何兼容门禁调整都必须单独评审并保留稳定 API 的保护。

### 缓存评审（#171、#42，实验性）

数据属主列出允许陈旧的视图、租户范围、过期时间和失效责任。需要立即生效的控制项每次读取权威来源。未选缓存的目标不链接 Redis。受管项目当前没有缓存装配声明，不在业务包创建第二条装配路径。

| 现有公开接口 | 行为与限制 |
|---|---|
| `cache.NewKeyBuilder(prefix).Key(ctx, segments...) (string, error)` | 取 `callctx` 租户。缺失返回 `ErrNoTenant`，含 NUL 返回 `ErrInvalidKey`。`WithoutTenant` 只允许全局数据使用独立命名空间。原始字符串键不会自动校验。命名空间和键段的结构须固定，完整租户前缀须包含分隔符。 |
| `cache.NewScopedKeyBuilder(prefix).Key(scope, key, segments...)` / `Prefix(scope, segments...)` | 面向无租户显式对象范围键，不读取 `callctx` 租户；`Key` 要求显式传入非空 `scope` 与至少一个非空非纯空白子段（杜绝不被 `Prefix(scope)` 覆盖的游离根键），空段、纯空白段或含 NUL 返回包装 `ErrInvalidKey` 的错误；`Prefix` 以分隔符结尾以覆盖该作用域全部键并防相邻对象前缀碰撞。 |
| `cache.New[V](Config[V]) *Cache[V]`、`Get(ctx, key, loader) (V, error)` | 要求 `TTL > 0` 和 `0 ≤ Jitter < TTL`，否则构造时 panic。空加载函数返回 `ErrNilLoader`。`Loader[V]` 返回 `(V, bool, error)`，错误向上传递，false 不存。`Invalidate(key)`、`InvalidatePrefix(prefix) int` 分离正在读的旧请求，禁止其回填。已在等待的调用仍可完成。 |
| `redis.New[V](*redis.Client, Config[V]) Store[V]`、`Get(ctx, key, loader) (V, error)` | 空客户端或非正 TTL 会 panic，使用至少 1 毫秒。空加载函数返回普通错误。无法读取版本时回源且跳过写入。序列化、写回或比较失败不使已取得的值失效。L1 的 `ErrBackendUnavailable` 不代表此适配器的错误。 |
| `Invalidate(ctx,key) error`、`BumpAndInvalidate(ctx,key) (int64,error)` | 业务提交后对准确的键调用其中一个，原子递增版本并删除值与索引。`BumpVersion` 只递增。`cache.Version` 是 `int64` 别名。`SetIfVersion(ctx,key,captured,v) (bool,error)` 比较失败返回 false，Redis 写失败包装 `redis.ErrUnavailable`。记录并重试失效，禁止重做业务提交。 |
| `InvalidatePrefix(ctx,prefix) (int,error)` | 按字节字面前缀扫描索引，空前缀匹配整个命名空间。逐键原子，可能部分成功，首次还未建立索引的加载不受保护。扫描时间随键空间增长。需要精确失效的写入必须知道完整键。 |

升级前核对 NUL、通配符和命名空间。默认数据键的 `ver:` 前缀保留给版本标记，自定义数据、索引及版本键不得重叠。标记没有 TTL，按写过的键数估算容量。丢失标记可能使旧读取按版本 0 回填。使用能保留标记的独立空间，切换或回退时排空旧读写并隔离新旧键，避免旧实例绕过围栏。

L1 命中年龄上限为 TTL 加抖动，Redis 以数据 TTL 过期。端到端窗口还包括源数据延迟、加载时长、失效传播和多层缓存叠加。`OldestEntryAge` 只反映在缓存中停留的时间。框架维护者用 `go test -race ./cache` 和 `make test-cache-redis-local`（需安装 redis-server，逐例新建本地临时实例）验证竞态、版本精度、故障回源和控制项直读。控制项用例是合成示例。实际使用方仍需在同负载、同数据范围下提供开启前后每请求数据库读取数、p99、失效时延分布及故障恢复记录。缺少这些证据，缓存继续排除在稳定承诺之外。

## 弃用、默认行为与版本号

- 稳定 Go API 的弃用注释使用 Go 的 `Deprecated:` 约定，写出替代入口和迁移说明；稳定 v1 API 不在 v1 主版本内移除。配置键、CLI 输入、manifest/schema 也不得在 v1 内静默删除或改变含义。v2 是进行不兼容清理的最早版本，但不预定其发布日期；当前不承诺按月份或发布次数计的弃用窗口。
- 稳定配置与 API 的默认行为在 v1 内保持兼容。确需改变时先提供显式 opt-in/迁移路径；若仍破坏已记录用法，按不兼容版本处理。安全或正确性修复可以修正有风险的既有行为，但必须在 patch 发布说明中清楚说明影响、规避方式和迁移步骤。
- 版本号遵循仓库既有 SemVer 纪律：修 bug、内部重构和兼容性加法用 patch；值得所有消费者重新评估的默认语义变化用 minor；稳定面不兼容变更只能进入下一 major。主模块、`lint/`、`cache/redis/` 的 tag 锁步。

## 支持与安全修复

目前不承诺固定的维护时长、响应时限、历史 minor 支持窗口或安全修复回补窗口；消费者应优先升级到最新发布 patch。AppKit 维护者负责评估并修复框架自身缺陷/漏洞；消费项目负责升级到修复版并处理自身配置与业务风险。当前不据此推导 SLA 或旧版本回补义务。待 #43 确认维护负责人、两个消费项目及其版本后，再决定正式支持哪些版本线、回补责任和相应资源；该决定应在 Go/No-Go 前更新本文件。

候选分工如下，最终名单与版本线由 #43 确认。三模块同一提交，分别解析与比对最新发布版本，报告不得相互替代。

| 模块 | 候选责任 | 版本与回补 |
|---|---|---|
| 主模块 | 运行时与生成器维护人核对接口、语义、迁移与修复。发版负责人复核运行和回退证据。 | 当前推荐最新 0.x 发布版。旧线回补逐案决定。 |
| `lint` | 工具链维护人核对分析器兼容性和真实规则测试，负责对应修复。 | 与主模块同号发版和评估回补。 |
| `cache/redis` | 适配器维护人核对驱动升级、错误语义、真实 Redis 测试和修复。 | 同号发布，仍属实验性，单独评估实际使用版本。 |

## 责任边界与验收门

- AppKit 负责框架机制、公开接口、配置/CLI/manifest 契约、生成器、基础设施机制件、兼容门禁和准确的升级说明。
- 消费项目负责业务语义、业务配置值、数据转换与前向修复、密钥/身份配置，以及部署环境、容量、回滚和业务验收。AppKit 示例不把 Slack、Relay、Provider 等产品集成归入框架能力。
- 源码测试、required CI、发布产物、运行时观察和业务验收分别留证，不相互替代。#41 的真实业务试点和 #43 的两个消费者证据未完成前，不把文档矩阵宣称为已运行验证。
- #42 的最终稳定面须吸收 #41 试点反馈；支持负责人/版本线依赖 #43；#44 才执行最终 Go/No-Go 和受保护发布验收。

## v1.0 发布判断

当前为 **No-Go**。隔离副本的升级结果只能说明源码差异和迁移风险。#41 仍需获准的真实试点，#43 仍需两个项目的维护人、版本线、观察期和恢复记录。#42 据此确认兼容范围、支持与回补资源。#44 最后验收正式发布条件。0.x 的兼容报告、三模块标签和临时环境的测试均不能代替这些证据。
