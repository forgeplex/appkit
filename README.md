# appkit

AppKit 是面向独立 Go 领域仓库的后端框架。业务仓声明操作和依赖，框架生成入口、路由、调用和装配。
**所有应用先读[受管应用开发](docs/APPLICATIONS.md)**，项目声明统一使用 v2。升级时请先读[破坏性变更](docs/APPLICATIONS.md#升级已有项目)。

**使用手册：[docs/GUIDE.md](docs/GUIDE.md)**（从零构建一个系统的完整步骤，以 SSO 为例）。
**设计文档：[docs/DESIGN.md](docs/DESIGN.md)**（仓库拓扑、约束分级、组合机制、请求路径）。
**模块复用与 Agent 流程：[docs/AGENT_WORKFLOW.md](docs/AGENT_WORKFLOW.md)**（AppKit 主运行时、命名实例、plan/apply 与恢复边界）。
**可复用框架验收：[docs/FRAMEWORK_ACCEPTANCE.md](docs/FRAMEWORK_ACCEPTANCE.md)**（真实多 module 复用/升级、数据库隔离与可重复执行的门禁）。
**服务认证：[docs/SERVICE_AUTH.md](docs/SERVICE_AUTH.md)**（短期服务 JWT、显式委托、bootstrap 配置与 HTTPS 契约客户端）。
**可选业务引用：[docs/REFS.md](docs/REFS.md)**（跨产品复用的具名引用、资源规范与校验，附订单示例）。
**v1.0 稳定面与版本支持候选政策：[docs/STABILITY.md](docs/STABILITY.md)**（须结合试点与消费方运行证据最终确认）。

## 包一览

| 包 | 职责 |
|---|---|
| `appkit`（根） | 运行时核心：`Module` / `Registry` / `Provide` / `Resolve` / `App.Run`，只依赖标准库；`App.Start` 属于 ADR-0047 新 Host API，稳定性见候选政策 |
| `contract` | 跨模块契约调用边界：事务守卫、ctx 防火墙、超时、错误规范化 |
| `config` | koanf 分层配置（file→env）+ 强类型校验，启动 fail-fast |
| `bootstrap/entry` 与 `bootstrap` | 生成入口共用 `entry.Main`，按构建能力选择宿主。已有 Core 和嵌入式入口保留 |
| `apperr` | 统一错误形态：错误身份 = 错误码，RFC 9457 problem+json |
| `health` | liveness/readiness 探针注册表 |
| `telemetry` | slog + OpenTelemetry 三信号统一初始化 |
| `httpserver` | 根 HTTP 中间件链（RequestID/Recover/AccessLog/OTel），标准库风格 |
| `tx` / `pgtx` | 事务边界接口面（零驱动依赖）/ pgx 实现，事务藏 ctx |
| `pgmigrate` | schema 级迁移 runner（每域独占 Postgres schema） |
| `outbox` | 事务性事件外发 + relay + inbox 幂等消费 |
| `idem` | Stripe 式幂等键中间件（claim 先行，防双重执行） |
| `money` | 金额值类型（decimal + currency），禁 float |
| `refs` | 可选具名业务引用：严格 JSON、版本化资源规范、完整/更新/筛选校验；不代替身份或存储 |
| `audit` | 同事务审计（actor/action/before/after，随业务事务同生共死） |
| `ruleset` | golangci-lint v2 / go-arch-lint v3 配置模板（经 `appkit sync` 物化） |
| `lint`（嵌套 module） | 自研 analyzer：`moneyfloat`（金额禁浮点）、`ctxstruct` |

## CLI

```sh
go run github.com/forgeplex/appkit/cmd/appkit help
```

| 命令 | 作用 |
|---|---|
| `appkit doctor` | 环境体检：GOPRIVATE、git 私有仓库凭据、go.work、docker，附修复命令 |
| `appkit new domain <name>` | 生成业务域仓库骨架（默认 PostgreSQL，`-no-db` 生成无库域） |
| `appkit new system <name>` | 生成组合仓库骨架（用 `modules` 选择域，`-target` 控制启用范围） |
| `appkit dev` | go.work 多仓本地联调（幂等） |
| `appkit sync [--check]` | 物化/校验 lint 配置与 CI 引用（漂移即 CI 失败） |
| `appkit check` | 核对架构、受管生成物、依赖、SQL 与规则 |
| `appkit gen app [-check]` | 从 v2 声明生成应用入口、装配与操作，也可只检查漂移 |
| `appkit boundary` | 受保护工作流对照基线与候选，检查边界差异与批准范围 |
| `appkit schema [-check]` | 从迁移派生 schema 文档；需要临时数据库 |
| `appkit gen events\|errors\|wrap` | 从 yaml 生成事件/错误码；从接口生成 contract.Call 拦截 wrapper |
| `appkit gen contract [-check]` | 从契约 YAML 生成五份产物，或只读检查生成漂移 |
| `appkit plan app\|sync\|contract\|events\|errors\|wrap\|new` | 输出带输入/输出前置条件的规范 JSON 文件变更计划，不写目标 |
| `appkit plan schema -allow-temp-db` | 在临时库执行可信迁移，输出绑定目录快照的文档计划；apply 不再连 DB |
| `appkit apply -plan <file>` | 应用已审查计划，拒绝漂移，支持故障恢复与幂等重放 |
| `appkit contract-check -base <yaml> -candidate <yaml>` | 保守比较 AppKit 契约模型，JSON 列出不兼容点，不写文件 |

## 快速开始

用 `appkit new domain catalog` 创建数据库域，`-no-db` 创建无库域。组合仓用
`appkit new system shop`。同一套开发流程使用 `make gen` 和 `make verify`，
单仓验证不需要相邻代码仓或外层工作区。见[受管应用开发](docs/APPLICATIONS.md)。

[examples/greeter](examples/greeter) 演示底层宿主与契约 API，供嵌入和旧仓迁移参考。

可选引用见 [examples/refsorder](examples/refsorder)：同一个订单类型表达 PSP 四个引用与无 merchant 的门店订单，
`go run ./examples/refsorder` 无需数据库即可运行；真实业务归属与存储仍由域实现。

工作负载 Profile、Probe Listener 安全边界和 Signal 所有权见
[docs/GUIDE.md §6](docs/GUIDE.md#bootstrap-core-与工作负载-profile)。

## 测试

```sh
make test
# 数据层集成测试需要：
TEST_DATABASE_URL=postgres://localhost:5432/appkit_test make test
```
