# appkit

AppKit 是面向独立 Go 领域仓库的后端框架。业务仓声明 `.appkit` 契约与操作，框架生成入口、路由、校验、鉴权、事务与装配代码，让每个业务仓库保持一致的结构与安全边界。

## 文档导航

> **人类与 AI Agent 分层阅读**：人类看顶层速览快速建立心智模型；AI Agent 从 `docs/agent/INDEX.md` 按任务按需加载精确契约，避免浪费上下文。

### 👤 人类快速阅读（每篇 5 分钟）

| 文档 | 内容 |
|---|---|
| [5 分钟上手指南](docs/GUIDE.md) | 从零创建 Domain、编写 DSL/用例、装配 System 并本地运行 |
| [受管应用速览](docs/APPLICATIONS.md) | v2 受管应用的 5 条黄金法则、目录边界与升级速查 |
| [核心架构设计](docs/DESIGN.md) | 多仓拓扑、请求链路、约束分级对照表与运维约定 |
| [DSL 语法参考](docs/DSL.md) | `contract/*.appkit` 与 `http/*.appkit`（HTTP / SSE / WS / MCP） |
| [组合系统装配](docs/SYSTEM.md) | System 多程序、多入口、后台任务与按配置启用子集 |

### 🤖 AI Agent 精确规范（按需加载）

| 文档 | 内容 |
|---|---|
| [Agent Skill（跨仓库自动触发）](skills/appkit/SKILL.md) | 可安装到 `~/.agents/skills/appkit`，在任意下游业务仓自动加载 v2 规程与速查卡 |
| [Agent 文档路由表](docs/agent/INDEX.md) | 按任务类型（Domain / System / DSL / 运维 / 排障）精确路由必读文档与红线 |
| [受管应用完整规范](docs/agent/APPLICATIONS.md) | 全部 v2 清单/操作/契约/生命周期 YAML 机检规范与不变量 |
| [HTTP 与流式协议契约](docs/agent/HTTP_AND_PROTOCOLS.md) | 响应信封、多状态、原生处理器、WebSocket 限流、MCP 与 OpenAPI 导出 |
| [Agent Plan/Apply 工作流](docs/agent/WORKFLOW.md) | `plan` / `apply` 安全变更、命名实例与故障恢复边界 |

### 🛠️ 专题参考与框架治理

- **专题参考**：[安全、服务认证与租户](docs/reference/SECURITY.md) · [运维与诊断手册](docs/reference/OPERATIONS.md) · [事件、契约与业务引用](docs/reference/EVENTS_AND_CONTRACTS.md)
- **框架维护**：[框架本体 AGENTS.md](AGENTS.md) · [Lint 检查器清单](lint/README.md) · [架构决策 ADR](docs/adr/README.md) · [内部治理文档](docs/internal/README.md) · [更新记录](CHANGELOG.md)

## 核心包一览

| 包 | 职责 |
|---|---|
| `appkit`（根） | 运行时核心：`Module` / `Registry` / `Provide` / `Resolve` / `App.Run`，零第三方依赖 |
| `contract` / `contract/wire` | 跨模块契约调用边界（事务守卫/ctx 防火墙/超时/错误规范化）与统一输入校验/深拷贝 |
| `httpserver` | 标准库风格 HTTP 中间件链、响应写入、SSE、WebSocket Hub 限流、MCP Server |
| `tx` / `pgtx` / `pgmigrate` | 事务接口面（零驱动依赖）、pgx 事务与租户 RLS、schema 级迁移 |
| `outbox` / `idem` / `audit` | 同事务 Outbox/Inbox 事件投递、幂等键、同事务审计 |
| `apperr` / `money` / `refs` | RFC 9457 错误码、禁浮点金额类型、可选具名业务引用 |
| `config` / `health` / `telemetry` | 分层配置 fail-fast、探针注册、slog + OpenTelemetry 三信号 |
| `bootstrap/entry` / `ruleset` / `lint` | 生成入口宿主、物化 lint/CI 规则、`appkit-lint` 静态分析器（独立嵌套 module） |

## 常用 CLI

```sh
appkit doctor                  # 环境体检（GOPRIVATE / 私有仓凭据 / go.work / Docker）
appkit new domain <name>       # 生成业务域骨架（-no-db 生成无库域）
appkit new system <name>       # 生成组合系统骨架
appkit gen app [-check|-fmt]   # 生成/检查/格式化 v2 应用代码与装配
appkit check                   # 架构、受管生成物、依赖、SQL 与规则全量检查
appkit sync [--check]          # 物化/校验 lint 配置与 CI 模板
appkit dev                     # go.work 多仓本地联调
```

完整命令运行 `go run github.com/forgeplex/appkit/cmd/appkit help`。

## 快速验证框架本体

```sh
make check                                          # fmt + vet + build + 单测（跳过 DB 集成测试）
make test-lint && make test-cache-redis             # 验证独立嵌套 module
TEST_DATABASE_URL=postgres://localhost:5432/appkit_test make test-db
```

示例参考：[examples/catalog](examples/catalog)（完整受管域）、[examples/greeter](examples/greeter)（底层嵌入宿主）、[examples/refsorder](examples/refsorder)（零数据库可选引用示例）。
