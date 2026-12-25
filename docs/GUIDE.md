# 5 分钟上手指南（v2）

本指南面向人类开发者，用最短路径跑通 **Domain（业务域）→ System（组合系统）→ 本地验证**。
如需查看完整 YAML 字段规范或交由 AI Agent 执行，请直接读 [Agent 文档路由表](agent/INDEX.md) 与 [受管应用完整规范](agent/APPLICATIONS.md)。

## 1. 环境准备

使用私有 Go 仓库前先配置一次，并运行体检确认环境就绪：

```sh
go env -w GOPRIVATE=github.com/forgeplex/*
appkit doctor
```

确认本地已有 Go（与 `go.mod` 一致）和可用的 PostgreSQL（无库域 `-no-db` 不需要数据库）。

## 2. 创建第一个业务域（Domain）

```sh
appkit new domain catalog
cd domain-catalog
```

核心目录分工一眼看懂：

```text
domain-catalog/
├── .appkit.yml              # v2 清单：声明模块、数据库、权限与依赖
├── contract/catalog.appkit  # 对外契约 DSL（结构体、权限、查询/命令）
├── gen/                     # ⚠️ 框架生成目录（入口/HTTP/操作胶水/DTO），禁止手改
├── internal/catalog/        # ✅ 手写业务逻辑：每个操作对应 usecase_<op>.go + _test.go
└── db/migrations/           # schema 级 SQL 迁移（独占 catalog schema）
```

> **黄金分工**：`contract/*.appkit` 定义边界 → `make gen` 生成 `gen/` → 开发者只在 `internal/<domain>/` 写业务与单测。

### 写一个契约并生成代码

编辑 `contract/catalog.appkit`（完整语法见 [DSL 参考](DSL.md)）：

```go
syntax = "v2"

domain catalog

permission read "查看商品"
permission create "创建商品"

type GetItemReq struct {
    ID string `validate:"uuid"`
}
type Item struct {
    ID    string
    Title string `validate:"required,max=120"`
}

type Service interface {
    @permission(read)
    @query
    GetItem(GetItemReq) (Item, error)
}
```

生成代码并验证：

```sh
make gen
make verify
```

`make gen` 会根据 `.appkit` 自动生成 `gen/dto/`、`gen/http/`、`gen/operation/` 与装配入口；你只需在 `internal/catalog/` 实现对应的 `usecase_getitem.go` 与 `usecase_getitem_test.go`。

## 3. 创建组合系统（System）

System 仓库把多个独立 Domain 组合为一个或多个可部署程序（Web / Gateway / Worker）：

```sh
appkit new system shop
cd shop
```

在 `.appkit.yml` 中声明引入的 Domain、对外暴露的 `applications` 和 `http/*.appkit` 适配器（详细装配规则见 [组合系统](SYSTEM.md)）：

```sh
appkit dev      # 本地多仓联调时自动维护 go.work
make gen        # 生成 cmd/<app>/main.go 与装配代码
make verify     # 离线校验生成物、架构边界与单测
```

## 4. 日常开发高频命令

| 场景 | 命令 |
|---|---|
| 格式化与检查 `.appkit` 声明 | `appkit gen app -fmt -check` |
| 重新生成全部受管代码 | `make gen` 或 `appkit gen app` |
| 检查生成漂移与架构边界 | `make check` / `appkit check` |
| 导出 OpenAPI 3.1 文档 | `appkit gen app -export openapi` |
| 升级 AppKit 后同步规则与 CI | `appkit sync` |
| 查看操作/事件/依赖拓扑 | `appkit viz -root . -json` |

## 5. 下一步看什么

- **理解设计哲学与边界**：[核心架构设计](DESIGN.md)
- **写复杂接口（HTTP / SSE / WebSocket / MCP）**：[DSL 语法参考](DSL.md)
- **多程序与后台任务**：[组合系统装配](SYSTEM.md)
- **鉴权、租户隔离、排障与事件**：[安全与租户](reference/SECURITY.md) · [运维与诊断](reference/OPERATIONS.md) · [事件与契约](reference/EVENTS_AND_CONTRACTS.md)
- **交给 AI Agent 开发**：把 [docs/agent/INDEX.md](agent/INDEX.md) 作为入口即可。
