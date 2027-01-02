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

### 网关启动时复核租户表归属

声明了共享表、共享行或子表的域会在装配选项上生成 `TenantLayout()`。网关可以用 `opts.TenantLayout().Isolation()` 在另一个连接池上复核行级安全策略。每次读取都会创建独立的表清单，域服务仍会在启动时校验自己的连接池。

### 单独装配事件工作进程

只需运行某个本地事件处理器时，可在域清单开启 `builtinPackages: true`，并在本域独立契约的 `packages` 项中声明 `worker.name`。例如设置为 `accrual` 后，运行 `appkit gen app` 会生成 `builtin/accrual/binding.gen.go`，提供 `Options` 和返回该契约 `Service` 的 `Bind`。此入口不注册 HTTP 路由。

需要执行受管命令的独立 PostgreSQL 域可声明 `worker.writes: true`。生成器在处理器包内提供 `bindWorkerWrites(svc, pool)`，启用 `writeCodec` 时第三个参数为域的写入编解码器。在构造函数中调用它，再通过域服务执行命令。生成器沿用主模块的租户事务和共享表写入策略。

在 `internal/module/accrual` 实现 `New`，返回未包装的契约实现。PostgreSQL 域先接收宿主连接池，接着接收日志器。无库域从日志器开始。其余参数按 `worker.inputs` 顺序传入，每项通过 `field`、`path`、`type` 声明导出字段名、已登记的契约包和导出类型。每个输入包只声明一次。宿主给 `Options` 的内嵌 `bootstrap.Deps` 和输入字段赋值。生成的入口调用契约的 `WrapService`，请在调用方事务结束后再调用业务方法。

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

### 跨模块角色检查（AK022）

普通 `appkit check` 沿用单仓离线检查。接入时由独立维护者在候选仓外固定角色清单和可信模块缓存，按项目逐个启用。按实际发布版本填入以下示例中的版本列表。

```yaml
version: 1
project: github.com/forgeplex/catalog
modules:
  - {path: github.com/forgeplex/catalog, kind: domain, scope: shared}
  - {path: github.com/forgeplex/shop, kind: system, versions: [v1.0.0], subjects: [shop-admin, shop-worker]}
  - {path: github.com/forgeplex/shop/sdk, kind: library, versions: [v0.4.0]}
  - {path: github.com/forgeplex/billing, kind: domain, scope: product, contractVersions: [v0.2.0]}
  - {path: github.com/forgeplex/common-contracts/go, kind: contract, scope: shared, versions: [v1.1.0]}
```

```sh
appkit check -dir . -module-roles /trusted/roles.yml -json
```

- `project` 必须与本仓声明及根模块一致。用 `versions` 登记精确模块版本，用所属项目的 `contractVersions` 单独登记其 `/contract` 版本，契约继承归属。本仓引用已发布的自身契约也要登记。无所属项目的共享契约单独登记为 `contract`。
- System 可装配 Domain。域只通过契约依赖其他域，不能直接或间接依赖 System。示例中的共享域可以用独立 SDK 和共享契约，禁止依赖产品域及其契约。若 SDK 引回 System，`libraries` 和 `allowRequires` 也不能放行。原有包授权仍须满足。
- 在临时副本上用本机 Go 分别解析根与 `contract` 的独立构建列表（`GOWORK=off`，拒绝 `replace`、`exclude`）。预填 `APPKIT_CONTRACT_CACHE` 或 `GOMODCACHE` 的模块元数据。受管命名空间、显式登记的依赖与清单内模块还需所选版本的归档和对应构建的 `go.sum` 摘要，框架三个模块免登记。
- 检查选中模块的依赖链及受管源码的导入，含生成文件、测试和不同构建标签。清单缺失、版本不符、归档身份冲突或离线解析失败均阻断。第三方中间模块只追踪模块依赖。检查结果不证明编译通过或清单已获独立审批。

### 共享域的宿主身份判断（AK023）

同一份外部清单可在 `kind: system` 行登记 `subjects`。由独立维护者根据宿主发布来源、应用声明及调用方绑定逐个核对，保留来源提交。主体按完整字符串区分大小写，不接受通配符、空白、重复或多重归属。即使共享域没有引用宿主模块，也可单独登记主体并省略该行的 `versions`。如果实际选中了该模块，AK022 仍要求精确版本。

使用上例清单执行 `appkit check -dir . -module-roles /trusted/roles.yml -json` 时，`scope: shared` 的 Domain 若用 `if callctx.From(ctx).Caller == "shop-admin"` 或 `switch meta.Caller` 的 `case "shop-worker"` 决定行为，会按 AK023 报出位置、字段、主体和宿主模块。把宿主到能力的映射放回宿主，域内仍须核对业务范围、主体、租户和对象权限。禁止仅删除拒绝分支或把 Caller 当成已验证身份。

- 仅检查根模块手写 Go 源码，含装配和适配器。检查直接的 `callctx.Meta.Caller`、`appkit.ServicePrincipal.Subject` 与字符串常量的相等、不等和 switch 判断，包括布尔赋值及返回值。普通检查、未登记主体的旧清单、产品专属域和 System 不启用此规则。
- 记录来源、传递调用方、日志参数、权限码或同名业务字段本身不会触发。排除测试、testdata、生成文件及独立子模块。跨函数数据流、提取后单独存储的字符串、动态值、构建变体冲突及无法确定类型的表达式不作阻断。通过检查不代表清单完整或授权正确。

## 5. 下一步看什么

- **理解设计哲学与边界**：[核心架构设计](DESIGN.md)
- **写复杂接口（HTTP / SSE / WebSocket / MCP）**：[DSL 语法参考](DSL.md)
- **多程序与后台任务**：[组合系统装配](SYSTEM.md)
- **鉴权、租户隔离、排障与事件**：[安全与租户](reference/SECURITY.md) · [运维与诊断](reference/OPERATIONS.md) · [事件与契约](reference/EVENTS_AND_CONTRACTS.md)
- **交给 AI Agent 开发**：把 [docs/agent/INDEX.md](agent/INDEX.md) 作为入口即可。

### 契约中的服务授权与用户代办

接收方通过已有服务验签器的 `OperationPermissions`，按可信签发方、主体、受众及精确委托范围授予 `appkit.RPCPermission(system, method)`。该权限只适用于一个生成的 unary 方法。宿主应限制接收程序与方法，域仍须校验对象归属和操作条件。普通调用无需变更。

- 仅服务的操作在契约实现中检查 `appkit.ServiceRPCAllowed(ctx, system, method)`。混合身份、仅有用户或更窄的商户委托均不能当成租户服务。
- 代办操作用 `appkit.DelegatedRPCUser(ctx, system, method, required...)` 要求真实用户同时持有列出的域权限。用返回的用户标识做复核、对象及审计检查。服务自身不能指定审核人。跨租户委托仍须额外检查目标租户及平台权限。
- 仅限本次调用、原元数据及有效期内。防火墙不传递主体、用户上下文或凭据，后续调用不继承授权。远端接收方重新验签两个身份。普通服务客户端不会转发用户凭证，缺少独立用户验证的代办请求将被拒绝。不要把路由元数据、服务名或请求字段当作授权。
- 双身份写入在原子写回调内使用 `appkit.RunDelegatedRPCCommand` 绑定原调用和当前单租户写事务。生命周期审计只记录同域的验签用户，跨租户要求平台身份和独立代办权限。域仍须核对目标、读权限、复核条件及锁后的有效性。
- 租户级聚合读取可用 `appkit.RPCTenantRestricted(ctx, system, method)` 排除更窄的委托、租户冲突和过期身份。返回 false 仍须检查租户和对象。跨租户读取可在本地契约内用 `appkit.PlatformRPCUserAllowed(ctx, system, method, permission)` 要求无租户的已验签用户、有效期及本域权限。只传当次权限判定所需的范围，不能代替双身份代办。
