# 受管应用开发速览（v2）

本页是面向**人类开发者**的 v2 受管应用心智模型。
如果你需要逐字段查 `.appkit.yml`、`contract/api.yaml`、生命周期、RPC、部署角色或由 **AI Agent** 执行代码修改，请直接查阅 [Agent 版受管应用完整规范](agent/APPLICATIONS.md)。

## 1. 五条黄金法则

1. **声明驱动边界**：项目清单统一为 `.appkit.yml`（`version: 2`），接口契约统一写在 `contract/*.appkit` 与 `http/*.appkit`（`syntax = "v2"`）。
2. **生成物与手写代码彻底隔离**：所有生成代码落在 `gen/`（及 `cmd/<app>/main.go`），禁止手改；手写业务逻辑集中在 `internal/<domain>/`，且每个普通操作独占 `usecase_<op>.go` 与 `usecase_<op>_test.go`。
3. **单一事务与同事务外发**：写操作由生成 Service 开启受管事务（`*pgtx.Writer`），业务写库、Outbox 事件发布与 Audit 记录在同一事务内原子提交。
4. **默认拒绝（Default Deny）**：未声明权限的操作默认无法通过 HTTP 暴露；跨域调用必须经过 `contract.Call` 边界与显式 `packages` 授权，禁止直接 import 其他域的 `internal/`。
5. **单仓可验证**：任何域仓只需运行 `make gen && make verify` 即可独立完成代码生成、架构检查与单测，不依赖外层多仓工作区。

## 2. Domain vs System 分工

| 维度 | Domain 仓库（业务域） | System 仓库（组合系统） |
|---|---|---|
| 职责 | 持有业务事实、数据库 schema、领域契约与用例实现 | 选择要装配的 Domain、定义可部署程序、HTTP 入口、后台任务与认证策略 |
| 关键声明 | `.appkit.yml`（`kind: domain`）+ `contract/*.appkit` | `.appkit.yml`（`kind: system`）+ `http/*.appkit` |
| 业务目录 | `internal/<domain>/`（零 infra import） | `internal/<system>/`（仅放组合业务，不直接操作域表） |
| 数据库 | 每域独占一个 Postgres schema（`-no-db` 为无库域） | 不直接拥有业务表，通过域模块完成迁移与读写 |
| 远程调用 | 通过 `contract/<pkg>` 发布版本化契约模块 | 通过 `packages[].remotes` 与 `internal/remote/provider.go` 绑定凭据 |

## 3. 按业务能力拆分契约和 HTTP 入口

- **域内能力**：在 `contract/*.appkit` 定义结构体、权限、查询（`@query`）和命令（`@command`），负责领域事实与数据一致性。
- **宿主入口**：在 System 的 `http/*.appkit` 定义对外 HTTP / SSE / WebSocket / MCP 路由，或用 `@expose` 原样选用域已发布的公开/签名协议。
- **授权责任**：域负责声明所需权限码和对象级授权（`Authorize<Op>`）；System 负责提供身份认证器、会话策略与 `exposure` 暴露上限，不能为了绕过报错扩大上限。

详细语法见 [DSL 语法参考](DSL.md) 与 [HTTP 与流式协议契约](agent/HTTP_AND_PROTOCOLS.md)。

## 4. 升级已有项目

### 从 v1 / 旧版声明升级
- v0.26.x 起只接受 `version: 2` 的 `.appkit.yml` 与 `syntax = "v2"` 的 `.appkit` 声明。
- System 旧字段（`targets`、`handlers`、`http.default.contract`、`tasks: true`）迁移对照表见 [组合系统 §从旧声明升级](SYSTEM.md#从旧声明升级)。

### 常规 AppKit 版本升级步骤

```sh
go get github.com/forgeplex/appkit@vX.Y.Z
go mod tidy
appkit sync
appkit gen app
appkit check
```

> 建议用 `go install github.com/forgeplex/appkit/cmd/appkit@vX.Y.Z` 安装与 `go.mod` 一致的 CLI 版本，避免 `appkit sync` 写入错误的 CI workflow 引用。

## 5. 深入阅读

- **AI Agent 精确规范（含全部 15 个可机检 YAML 范例）**：[docs/agent/APPLICATIONS.md](agent/APPLICATIONS.md)
- **组合系统与多程序配置**：[docs/SYSTEM.md](SYSTEM.md)
- **安全、服务认证与租户隔离**：[docs/reference/SECURITY.md](reference/SECURITY.md)
- **运维预检、Outbox/Job 诊断与恢复**：[docs/reference/OPERATIONS.md](reference/OPERATIONS.md)
