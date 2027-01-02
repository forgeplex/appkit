# AppKit 核心架构设计

本页面向人类开发者，用一页篇幅讲清 AppKit 的架构拓扑、核心不变量、请求链路与约束分级。
详细字段契约与 Agent 执行规范见 [docs/agent/INDEX.md](agent/INDEX.md)；历史决策记录见 [docs/adr/](adr/README.md)。

## 1. 为什么是这套架构

1. **业务域独立演进，组合系统按需装配**：每个业务域（Domain）是独立 Go 仓库与独立 Postgres schema，互相零源码依赖；组合仓（System）在编译期组合多个域为单体或拆分为多个可部署进程（Web / Gateway / Worker）。
2. **声明驱动边界，消除风格漂移**：`.appkit.yml` 与 `.appkit` DSL 是对外边界的唯一真相源。入口、路由、输入校验、鉴权、幂等、事务包装全部由框架生成在 `gen/` 中，开发者与 AI Agent 只需专注 `internal/<domain>/` 里的业务逻辑。
3. **进程内 ≠ 裸调用**：即使单体同进程部署，跨域调用仍必须穿过 `contract.Call` 边界（事务守卫、ctx 防火墙、超时、错误规范化），保证单体与微服务语义一致。
4. **约束左移**：优先用 Go 编译器 > 代码生成 > 运行时守卫 > 静态检查/CI > 人工约定。

## 2. 仓库拓扑与依赖方向

```text
                  ┌────────────────────────────────┐
                  │   System 组合仓库 (shop)        │
                  │   .appkit.yml + http/*.appkit  │
                  │   装配 Domain、入口、认证、任务  │
                  └───────────┬──────────┬─────────┘
                              │          │
              ┌───────────────▼──┐    ┌──▼───────────────┐
              │ Domain A 仓库     │    │ Domain B 仓库     │
              │ contract/*.appkit │    │ contract/*.appkit │
              │ gen/  (框架生成)  │    │ gen/  (框架生成)  │
              │ internal/a/ (业务)│    │ internal/b/ (业务)│
              └────────┬─────────┘    └─────────┬────────┘
                       │     contract/api       │
                       └──── (仅经版本化契约) ───┘
```

- **硬约束**：Domain 之间禁止互相 `import` `internal/`；业务包 `internal/<domain>/` 禁止直接导入数据库驱动、HTTP 传输层或全局时间/随机数（由 `appkit check` 与 `go-arch-lint` 守卫）。
- **零驱动根包**：`appkit` 根包与 `tx` 包仅依赖 Go 标准库，第三方驱动隔离在 `pgtx`、`cache/redis` 等适配包中。

## 3. 目录分工

### Domain 仓库（`appkit new domain <name>`）
- `.appkit.yml`：v2 清单（模块、数据库/无库、权限、授权外部包）
- `contract/*.appkit`：对外契约 DSL（结构体、权限、查询/命令、事件、错误）
- `gen/`：受管生成目录（DTO、HTTP 适配、操作胶水、装配入口），禁止手改
- `internal/<domain>/`：纯业务用例（每操作独占 `usecase_<op>.go` + `_test.go`）
- `db/migrations/` & `db/queries/`：独占 schema 迁移与 sqlc 查询

### System 仓库（`appkit new system <name>`）
- `.appkit.yml`：多程序声明（`applications`）、暴露范围（`exposure`）、模块与远程绑定
- `http/*.appkit`：宿主自有 HTTP / SSE / WebSocket / MCP 路由与 `@expose` 域协议
- `cmd/<app>/main.go`（生成）+ `program.go`（宿主配置与模块选择）
- `internal/<system>/`：纯组合业务，遵守与 Domain 相同的业务包依赖边界

## 4. 普通 JSON 命令的请求链路

```text
HTTP Request
  → 根中间件链（RequestID / Recover / AccessLog / OTel）
  → 入口保护（requestGuard，可选）
  → 路由认证与权限检查（authn + PermissionDecl / Session Policy）
  → 操作级 @middleware 准入链
  → 租户校验（appkit.RequireVerifiedTenant）与输入校验（wire）
  → 对象级授权（Authorize<Op>）与逐笔确认（Confirmation，可选）
  → 幂等键占坑/回放（idem，POST 写命令）
  → 受管事务（pgtx.Writer：业务写库 + outbox.Publish + audit.Record 原子提交）
  → 标准信封响应（httpserver.WriteOutput / apperr RFC 9457）
```

## 5. 数据与运维核心约定

- **每域独占 schema**：通过 `pgmigrate` 独立迁移，配合最小权限数据库角色（`db/access.yaml`）与 PostgreSQL RLS 做租户行级隔离。
- **Outbox + Inbox**：事件在业务写事务内写入 Outbox，Relay 异步发布；消费端在同一事务内完成 Inbox 去重与业务写入。
- **金额与时间**：金额统一用 `money.Money` / decimal 字符串，禁止 `float`；业务时间通过注入时钟获取，禁止直接调用 `time.Now()`。
- **生命周期与停机**：后台任务通过 `Registry.Worker` / `ManagedService` / `drain.Group` 托管，禁止生产代码裸启 `go func()`。

## 6. 诚实权衡

- **同进程不是安全沙箱**：单体内多域共享内存，源码规则 + CI 提高绕过成本，真正强隔离需拆分为独立进程与独立数据库登录角色。
- **离线静态检查不替代真实集成测试**：`appkit check` / `viz` 验证声明与结构，真实 RLS 策略、外部凭据、流式重连与业务语义仍须在一次性 PostgreSQL 与端到端测试中验证。

## 7. 约束落地对照表（诚实分级）

> 强度记号：**★** 编译器/生成期/运行时绕不过｜**▲** 静态检查/CI 提高绕过成本｜**◆** 依赖业务或外部平台验证

| 领域 | 关键约束与落点 | 强度 |
|---|---|---|
| 根包与事务抽象 | `appkit` 根包与 `tx` 零第三方依赖，由 `stdlib_only_test.go` 在 `make check` 守卫 | ★ |
| 依赖方向与业务包隔离 | Go `internal/` 可见性 + `appkit check`（AK002–AK005）+ `go-arch-lint` + `depguard`（经 `appkit sync` 物化到 CI） | ★ / ▲ |
| 跨模块角色与归属 | [`appkit check -module-roles`](GUIDE.md#跨模块角色检查ak022)（AK022）按独立清单、Go 选版与离线归档检查域的直接和传递依赖，须由维护方启用并保护清单 | ▲ |
| 事务内本地回调 | 使用 `contract.CallbackContext` 时，运行时要求已有事务，剥离数据库句柄、写入器和请求身份，保留事务标记、只读限制、调用元数据、链路和取消信号。嵌套契约调用仍被拒绝。回调只能同步使用提供方显式授予的能力，框架无法阻止闭包捕获其他上下文。 | ★ 运行时 / 回调使用范围依赖提供方 |
| 独立工作进程装配 | 清单校验本域契约、工作进程包名及输入契约，生成入口固定调用 SDK 的 WrapService。构造函数与契约类型由 Go 编译器核对。事务、超时、上下文与错误边界在运行时由 contract.Call 执行。 | ★ 编译器、代码生成、运行时 |
| 领域公开入口 AK024 | 领域根包及 gen 仅接受生成计划内文件，允许 internal、contract、cmd 下的 main 和声明的 builtin。builtin 对本域的依赖限于 contract、其他 builtin 子包及一级 builtin 对应的同名 internal/module 装配包。内部装配包须用显式别名，仅可在返回本域独立契约类型（可附加 error）的工厂函数体中引用。此项检查返回类型语法，不判断构造逻辑或跨文件数据流。System 手写代码仅可在 internal/assembly、已声明应用的 cmd/应用名/program.go 或声明的 composition 目录用显式别名引用模块根包的 Module、Options、PermissionCatalog。测试文件仍受已有导入约束。仅核对直接声明和引用，不追踪反射与运行时调用 | ▲ |
| 共享域的宿主身份判断 | [AK023](GUIDE.md#共享域的宿主身份判断ak023) 按受保护清单中登记的 System 主体检查已识别的身份字段和常量判断。须显式启用，不能证明运行时授权 | ▲ |
| 契约与 DSL 一致性 | `contract/*.appkit` 与 `http/*.appkit` 单一解析器生成 DTO/HTTP/Operation/OpenAPI；`gen app -check` 校验漂移 | ★ / ▲ |
| 跨域调用边界 | `contract.Call` 强制事务守卫、ctx 防火墙、超时与错误规范化；仅允许通过 `.appkit.yml` 显式授权的 `packages` | ★ / ▲ |
| 服务契约逐次授权 | 接收方通过 `OperationPermissions` 显式授予 `RPCPermission(system, method)`。本次 `contract.Call` 内用 `ServiceRPCAllowed` 验纯服务，或用 `DelegatedRPCUser` 校验同租户的有效用户及域内权限。主体映射和对象校验分别由宿主与域负责。 | ★ / ▲ |
| 契约写入审计 | RunDelegatedRPCCommand 绑定本次双身份凭据和单租户写事务。audit.Advance 验证生命周期、来源域及审核人，域负责对象范围。 | ★ / ▲ |
| 契约读取范围 | 接收方显式检查 RPCTenantRestricted 排除更窄、错租户或过期的委托。平台用户跨租户读取还需 PlatformRPCUserAllowed 验本次方法及本域权限。 | ▲ |
| 认证与凭证边界 | 验签统一在 `authn` 中间件链执行；`appkit-lint:authheader` 拦截生产代码直接从 `http.Header` 读取敏感认证头 | ▲ |
| 鉴权、租户与 MCP | HTTP 路由与 MCP 每条 tool/resource 强制执行 `PermissionDecl.Authorize`；受保护租户入口经 `appkit.RequireVerifiedTenant` 校验可信租户，写操作强制 `*pgtx.Writer` 绑定事务与租户作用域 | ★ / ▲ |
| 幂等、确认与敏感输出 | 写命令授权先于 `idem` 占键/回放；`@confirmation` 绑定一次性确认器；`sensitive` 输出强制逐笔确认与整份脱敏 | ★ / ▲ |
| 金额、时间、错误与 SQL | `appkit-lint:moneyfloat` 禁浮点金额、`appkit-lint:timenow` 禁裸 `time.Now`、`appkit-lint:apperronly` / `errcmp` 规范错误、`appkit-lint:pgtxbypass` / `sqlstatic` / `txparam` 守卫数据库访问 | ▲ |
| 后台协程与周期任务 | `job.Every` 使用 Postgres advisory lock；`appkit-lint:nogoroutine` 禁生产代码裸 `go` 语句（有界并发需带理由显式豁免） | ▲ |
| 流式协议（SSE / WSS） | `contract.ServerStream[T]` 隔离单向流；`NewWebSocketHubWithLimits` 强制显式连接数与双向帧/字节限流，拒绝无界 Hub | ★ / ▲ |
| 边界变更审批 | `appkit boundary` 对照基线与候选计算规范化边界摘要，新增公开接口/扩权/专有协议需独立维护者批准 | ▲ / ◆ |

完整静态分析器清单见 [lint/README.md](../lint/README.md#检查器)；规则编号索引可通过 `appkit rules` 查看。
