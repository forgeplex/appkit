# 组合系统：程序、入口与后台任务（System）

一个 System 仓库在根目录维护一份 `.appkit.yml`（`kind: system`）。`applications` 中的每个键都是一个可独立部署的程序（生成 `cmd/<name>/main.go`），可按需组合 HTTP 入口与后台任务。

## 1. 一份服务声明，多处复用

```yaml
version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop:
    http:
      default:
        services: [internal/receipts]
      office:
        services: [internal/receipts, {service: internal/reports, module: reporting}]
    tasks: [orders.Reconcile]
  shop-gateway:
    http:
      default:
        services: [internal/receipts]
    tasks: []
  shop-worker:
    tasks: [orders.Reconcile, orders.invoice.created.v1]
adapters:
  transport: [internal/receipts, internal/reports]
```

关键规则：
- **`adapters.transport`**：划定允许实现 HTTP 的 Go 包目录；每个包由一份 `http/*.appkit` 声明路由，目录末段默认即模块名（不一致时显式写 `module`）。
- **多入口（Surface）**：`default` 对应默认监听（运行时以空字符串 `""` 表示）；其余键（如 `office`）对应同名 `appkit.Surface`，端口由运行配置决定，不写进清单。
- **装配顺序**：本地服务在所属模块 `Setup` 后通过 Registry 构造一次（同服务只调一次 `NewHandler`）；路由按「模块顺序 → 入口内 `services` 顺序 → 文件内声明顺序」注册。
- **域协议复用**：公开或签名域协议通过 `@expose` 原样挂载，不覆盖域策略；带用户权限的域操作继续通过 `exposure` 筛选。

## 2. 按运行配置启用子集（`SelectHTTP`）

部署时可用 `appkit.SelectHTTP` 按运行配置只启用部分入口或服务（只做配置映射，不手工组装 Handler）：

```go
func selected(public, office bool) appkit.Option {
    var entries []appkit.HTTPSelection
    if public {
        entries = append(entries, appkit.HTTPSelection{Entry: ""})
    }
    if office {
        entries = append(entries, appkit.HTTPSelection{
            Entry: "office", Services: []string{"internal/receipts"},
        })
    }
    return appkit.SelectHTTP(entries...)
}
```

- 省略 `SelectHTTP`：启用清单声明的全部入口。
- `SelectHTTP()` 空调用：关闭清单中的所有 HTTP 服务选择。
- 传入未知入口、未知服务、未启用模块或重复调用 `SelectHTTP` 均会在启动时 fail-fast。
- 按角色切换操作授权子集可使用 `exposurePresets`，子程序不能扩大主程序上限或丢掉必需守卫。

## 3. 后台任务（`tasks`）

`tasks` 条目按第一个点拆分为 `<module>.<task>`（匹配 `Registry.Worker` 名称、`NamedConsumer` 组名或 `Consumer` 完整主题）：

| 声明 | 启动行为 |
|---|---|
| 省略 `tasks` | 保留已选模块原有的 Worker 与消费者 |
| `tasks: []` | 不启动任何 Worker 与消费者（纯 API 网关常用） |
| `tasks: [orders.Reconcile]` | 仅启动指定任务；未启用模块、找不到或重名均启动失败 |

纯 Worker 程序可配合 `Headless` 关闭默认 HTTP 监听（若需探针则保留监听并对非 HTTP 模块使用 `WithoutHTTP`）。

## 4. 从旧声明升级

| 旧声明 | v2 替代写法 |
|---|---|
| `targets[].name` | 迁移为 `applications.<name>`（默认模式 `postgres`） |
| `handlers`（`adapter`/`surface`/`module`） | 迁移为 `applications.<app>.http.<入口>.services`（原空入口写 `default`） |
| `http: ops` / `http.default.contract` | 已移除；改用 `http.<入口>.services` + 域 `exposure` |
| `tasks: true` | 改为 `commandFlags: true`（一次性命令参数）；后台任务改用 `tasks: [...]` |
| `@server` 内 `middleware` | 移到 `@server(...)` 与 `service` 之间的 `@middleware(...)` |
| YAML `middleware` 列表 | 业务检查移至 DSL `@middleware`；路由前入口保护改用 `requestGuard` |

升级后执行 `appkit gen app && appkit gen app -check`，并结合 [运维与诊断](reference/OPERATIONS.md) 与 [HTTP 与流式协议契约](agent/HTTP_AND_PROTOCOLS.md) 核对实际路由与 OpenAPI。
