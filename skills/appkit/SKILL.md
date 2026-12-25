---
name: appkit
description: 开发、改造、升级或排查基于 forgeplex AppKit（v2）的 Go Domain/System 仓库。当目录包含 .appkit.yml、contract/*.appkit、http/*.appkit、gen/，或用户提到 appkit、受管应用、DSL、MCP 鉴权、appkit sync/check/gen/plan/apply 时激活。不用于修改 appkit 框架本体（见 appkit/AGENTS.md）。
---

# AppKit v2 业务开发规程

面向基于 `github.com/forgeplex/appkit`（v2）的 Go Domain 仓库与 System 组合仓库，保证所有 AI Agent 产出风格一致、边界可机检的代码。

## 1. 接手先看 3 件事

1. 读根目录 `.appkit.yml`：确认 `version: 2`、`kind`（`domain` 或 `system`）、`tenant`、已授权 `packages` 与 `applications`/`exposure`。
2. 读契约声明：Domain 读 `contract/*.appkit`；System 读 `http/*.appkit`。
3. 确认边界：所有生成代码在 `gen/`（及 `cmd/<app>/main.go`），手写业务只在 `internal/<domain>/` 或 `internal/<system>/`。

## 2. 按任务路由（按需加载 reference）

| 任务 | 标准动作 | 按需阅读 |
|---|---|---|
| 新增/修改 Domain 操作 | 改 `contract/*.appkit` → `appkit gen app` → 在 `internal/<domain>/` 写 `usecase_<op>.go` + `usecase_<op>_test.go` | [dsl-cheatsheet.md](references/dsl-cheatsheet.md) |
| 配置 System HTTP / SSE / WS / MCP | 改 `http/*.appkit` 与 `.appkit.yml` → 在 `adapters.transport` 包实现 `NewHandler` → `appkit gen app` | [dsl-cheatsheet.md](references/dsl-cheatsheet.md) |
| 升级 AppKit 版本 | 安装同版本 CLI → `go get` + `go mod tidy` → `appkit sync` → `appkit gen app` → `appkit check` | 见下方 §4 |
| 排查 `appkit check` / `lint` / 权限报错 | 按错误码查根因，严禁靠扩权或 `nolint` 绕过 | [troubleshooting.md](references/troubleshooting.md) |

## 3. 五条不可违背红线

1. **禁止手改生成物**：`gen/`、`cmd/<app>/main.go`、`*.gen.go` 一律由 `appkit gen app` 生成；改声明再生成，禁止直接编辑。
2. **禁止扩大权限上限**：遇到越权或 `exposure` 报错，核对 `.appkit.yml`、DSL 与业务授权，不得为绕过报错改 `@public` 或放大权限上限。
3. **禁止绕过架构边界**：
   - `internal/<domain>/` 禁止直接导入数据库驱动、`http.Header` 敏感认证头、`time.Now()`、裸 `go func()`、浮点金额（金额用 `money.Money` 或 `decimal` 字符串）。
   - 禁止跨域导入其他域的 `internal/`；所有外部包须在 `.appkit.yml` 的 `packages` 中显式授权。
4. **单操作单文件 + 失败断言**：每个普通操作在 `internal/<domain>/` 独占 `usecase_<op>.go` 与 `usecase_<op>_test.go`（测试必须包含失败路径断言）。
5. **禁止用 `(devel)` CLI 跑 `sync`**：升级下游仓必须使用与 `go.mod` 同版本的已发布 `appkit` CLI（`go install github.com/forgeplex/appkit/cmd/appkit@vX.Y.Z`），避免写出非法 CI workflow 引用触发 `AK013`。

## 4. 升级与安全变更流程

常规生成与验证：

```sh
appkit gen app -fmt -check
appkit gen app
appkit check
make verify
```

需要两阶段审查与防漂移落盘时使用 `plan` / `apply`：

```sh
appkit plan sync -out /tmp/sync.plan.json
appkit apply -plan /tmp/sync.plan.json
appkit plan app -out /tmp/app.plan.json
appkit apply -plan /tmp/app.plan.json
```

导出 OpenAPI 3.1 或排查装配拓扑：

```sh
appkit gen app -export openapi
appkit viz -root . -json
```

## 5. 交付前必跑门禁

改完代码或声明后，必须全部通过才能交付：
1. `appkit gen app -fmt -check`（DSL 格式规范）
2. `appkit gen app -check`（无生成漂移）
3. `appkit check`（架构边界、依赖与规则通过）
4. `make verify` 或 `go test -count=1 ./...`（单测全绿）
