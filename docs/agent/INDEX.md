# AI Agent 文档路由表

本目录面向**在业务仓库（Domain / System）中执行编码、生成、升级与排障的 AI Agent**。
请按当前任务只读取对应的 1–2 篇文档，不要一次性全量加载整个 `docs/`。

## 1. 按任务路由

| 任务类型 | 必读文档 | 关键命令 |
|---|---|---|
| 新建/修改域操作、`.appkit.yml`、跨域依赖、RPC、生命周期 | [agent/APPLICATIONS.md](APPLICATIONS.md) | `appkit gen app` · `appkit check` · `make verify` |
| 编写/修改 `contract/*.appkit` 或 `http/*.appkit`（含 MCP） | [../DSL.md](../DSL.md) | `appkit gen app -fmt -check` · `appkit gen app` |
| 配置 HTTP 多状态、原生响应、SSE、WebSocket、OpenAPI 导出 | [HTTP_AND_PROTOCOLS.md](HTTP_AND_PROTOCOLS.md) | `appkit gen app -export openapi` · `appkit viz -lint-routes` |
| 配置 System 多程序、多入口、后台任务、远程绑定 | [../SYSTEM.md](../SYSTEM.md) | `appkit gen app -check` · `appkit viz -root . -json` |
| 离线安全变更（`plan` / `apply`）、命名实例、升级 AppKit | [WORKFLOW.md](WORKFLOW.md) | `appkit plan ...` · `appkit apply -plan ...` |
| 服务认证 JWT、多租户 RLS、独立边界审批 | [../reference/SECURITY.md](../reference/SECURITY.md) | `appkit db-access verify` · `appkit boundary` |
| 启动预检码、Outbox Relay、Job、恢复、迁移与保留策略 | [../reference/OPERATIONS.md](../reference/OPERATIONS.md) | `appkit retention preview` · `appkit outbox` |
| 事件清单/策略、契约兼容性、消费方法、`refs` 引用 | [../reference/EVENTS_AND_CONTRACTS.md](../reference/EVENTS_AND_CONTRACTS.md) | `appkit viz -events` · `appkit contract-check` |
| 修改 `appkit` 框架本体（非业务仓） | [../../AGENTS.md](../../AGENTS.md) | `make check` · `make test-lint` |

## 2. 业务仓硬红线（不可违背）

1. **禁止手改生成物**：`gen/`、`cmd/<app>/main.go`、`*.gen.go` 均由 `appkit gen app` 生成，改声明再生成，禁止手改。
2. **禁止扩大权限上限**：遇到越权或 `exposure` 报错，核对 `.appkit.yml`、DSL 与授权策略，不得为图省事放宽权限上限或改 `@public`。
3. **禁止绕过架构边界**：
   - `internal/<domain>/` 禁止直接导入数据库驱动、`http.Header` 敏感认证头、`time.Now()`、裸 `go func()`、浮点金额。
   - 禁止跨域 `import` 其他域的 `internal/`；所有外部包必须在 `.appkit.yml` 的 `packages` 中显式授权。
4. **单操作单文件**：每个普通操作在 `internal/<domain>/` 独占 `usecase_<op>.go` 与 `usecase_<op>_test.go`（含失败断言）。
5. **收尾必跑验证**：改完声明或代码后，至少执行 `appkit gen app -check`、`appkit check` 与 `go test ./...`（或 `make verify`）。
