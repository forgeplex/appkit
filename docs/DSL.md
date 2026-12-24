# .appkit 声明与操作级准入

`appkit new domain merchant` 会创建 `contract/merchant.appkit`。新项目把业务能力写在 `contract/*.appkit`，把每个入口如何调用这些能力写在 `http/*.appkit`。两类文件都用 `syntax = "v2"` 开头。生成、格式化、检查、解释和导出共享解析器与操作模型。项目清单 `.appkit.yml` 继续使用 YAML，负责选择目标、依赖、会话提供方和权限上限。

## 检查现有声明

常规生成和格式化只读取 `syntax = "v2"` 的 `.appkit` 文件。早期 YAML 或 `syntax = "v1"` 写法仅在[只读对比](MIGRATION_INSPECTION.md)的旧侧解析。检查命令不生成替换源码或可应用的计划。保留旧提交，在独立分支人工修改声明，并对照调用方、授权和实际响应。

```sh
appkit gen app -fmt -check
appkit gen app -check -report json
appkit check -json
```

需要格式化时显式运行 `appkit gen app -fmt`，它只整理当前声明的空白、顺序和注释位置。确认声明后运行 `appkit gen app` 更新生成物。回退时同时恢复源文件、生成物和工具版本。旧基线无法读取时按[首次接入与破坏性升级](BOUNDARY.md#首次接入与破坏性升级)独立复核。

## 保留域内服务的现有入口

已有 `contract/contract.yaml` 的域仍能读取原声明。改用 `contract/<域名>.appkit` 时，域的普通操作只能保留一份根声明。原有 `exposure` 仍决定各目标的挂载范围。逐项核对操作、协议、权限、事件、错误、SDK 和完整生成结果。类型包和独立协议的 Go 实现仍由原项目维护。

```go
syntax = "v2"

domain catalog

type Key struct {
    ID string `json:"id"`
}
type Entry struct {
    Title string `json:"title"`
}

type Service interface {
    @permission(read)
    @query
    Lookup(Key) (Entry, error)
}

service catalog {
    @handler Lookup
    get /catalog/v1/items/{id} {
        id = path.id
    }
    @protocol Export {
        @permission("catalog:export") get "/catalog/export/summary"
    }
}
```

同一域的域内服务只有一份根声明。每个方法对应一个 `@handler`，路径和动词必须符合该动作的原有规则。`@permission(read)` 对应 `catalog:read`，公开操作必须显式标注 `@public`。协议每条路由单独声明访问策略。`@protocol` 可带 `when` 或 `unless` 条件，允许的策略为 `@internal`、`@public`、`@permission("域:权限")` 和 `@scheme("方案", "策略")`。核对路径参数、别名和请求来源。显式绑定省略字段时需用 `...`，身份字段始终显式指定。

`@platform`、`@tenantFrom(owner_id, "catalog:delegate")`、`@tenantLookup("catalog:delegate")`、`@tenantBatch("catalog:batch")` 和 `@sharedWhen(scope, "global", "catalog:global")` 沿用已有作用域校验。在方法上核对确认、挑战、缓存失效、快照、摘要、任务和事件投递等约束。访问策略和业务判断仍由原服务负责。要把现有入口移交给独立宿主，另行按[宿主入口检查流程](APPLICATIONS.md#核对宿主-http-入口)评估调用方和授权变化。

## 领域接口

[完整领域](../internal/gen/testdata/roles/contract/merchant.appkit)可按文件拆分。同域的类型、权限和方法各声明一次，所有 `contract/*.appkit` 合并为一个服务。请求与返回值使用 Go 风格的具名结构体，方法采用 `方法名(请求类型) (结果类型, error)`。运行时的 context、事务和错误转换由生成器接入。

```go
syntax = "v2"

domain merchant

permission fee_update "修改商户费率"

type (
    UpdateFeeReq struct {
        ID           string `validate:"uuid"`
        MerchantRate string `json:"merchant_rate" validate:"decimal,precision=6,scale=4"`
    }
    FeeUpdateReceipt struct {
        ID string `validate:"uuid"`
    }
)

type Service interface {
    @permission(fee_update)
    @confirmation(update_fee)
    @command(patch)
    UpdateMerchantFee(UpdateFeeReq) (FeeUpdateReceipt, error)
}
```

- `@query` 读取单条结果，带 `ID` 时按对象标识处理。`@query(list)` 与 `@query(report)` 返回行类型，框架补分页参数和响应元数据。`@query(current)` 不接受输入字段，`@query(search)` 要求敏感正文输入。旧契约的公开令牌检查 `inspect` 不能用于需要权限的领域接口。
- `@command` 默认创建。需要其他执行语义时标注 `@command(patch)`、`@command(replace)`、`@command(delete)`、`@command(action.cancel)` 或 `@command(dispatch)` 等。HTTP 入口只在宿主声明。`@confirmation` 表达通用逐笔确认要求，`@inbox("topic")`、`@awaitJob("name")` 继续复用执行器。具体校验和授权由业务代码实现。
- 字段用导出的 Go 名，默认推导 snake_case。显式 `json` 名需与生成的 Go 名一致。`*string` 表示可选，仍受操作规则限制。金额、整数和时间沿用字符串传输，使用 `validate:"decimal,precision=18,scale=2"`、`validate:"integer,min=1"`、`validate:"utc"`。`sensitive:"true"` 声明敏感字段。切片要限定长度，例如 `[]string` 搭配 `validate:"max_items=20,dive,uuid"`。`map[string]string` 需要 `validate:"max_bytes=1024"`。可以引用具名结构体或内嵌 `struct { ... }`。
- 事件和错误仍写作 `event Updated "merchant.updated" { id "string" required }`、`error INVALID_ENTRY 400 "无效条目"`。支持 `//` 和 `/* */` 注释。`-fmt` 会展开类型分组、补全标签并验证往返一致性。

## 复用类型

同一域根目录跨文件直接引用。需要独立共享的结构体放在 `contract/shared/types.appkit` 这类单层包中，每个文件只声明包、导入和结构体。

```go
syntax = "v2"
package shared

type Key struct {
    ID string `validate:"uuid"`
}
```

使用方在 `domain` 或 `package` 之后写 `import`，别名仅在当前文件生效。下例假设模块名为 `example.org/merchant`。`time.Time` 映射到现有 UTC 字符串规则，生成代码沿用协议字段类型。

```go
syntax = "v2"
domain merchant

import (
    ids "example.org/merchant/contract/shared"
    "time"
)

permission read "查看记录"
type Record struct {
    CreatedAt time.Time
}

type Service interface {
    @permission(read)
    @query
    GetRecord(ids.Key) (Record, error)
}
```

跨仓共享时，发布方先运行 `appkit gen app`，将 `.appkit` 和生成的 Go 包标记一起纳入契约模块。消费方在 `.appkit.yml` 的 `packages` 中逐包声明，使用 `go get <契约包>@<版本>` 固定版本并缓存归档，再生成并运行 `go mod tidy`。仅供依赖解析的导入文件保留版本与校验和，默认构建不加载该包。生成器按 `go.mod`、`go.sum` 离线核验归档，不执行导入代码。未授权、未固定、未使用、循环导入和递归类型都会失败。`api`、`catalog` 及 Go 特殊目录不可用作共享包。

## HTTP 入口

宿主通过 `@handler 域.方法` 引用契约，沿用项目清单的域模块。请求、响应、权限与字段约束从领域读取。`service` 用于组织路由，已选目标共享同一会话策略。`group` 导出为 OpenAPI 标签，`@doc` 导出为接口摘要。

```text
syntax = "v2"

@server (
    auth: opsSession
    group: merchants
    prefix: /v1
    middleware: CheckSession
)
service ops {
    @doc "修改商户费率"
    @middleware(CheckLimit)
    @handler merchant.UpdateMerchantFee
    patch /merchants/{id}/fee
}
```

省略绑定块时，`{id}` 取自路径，GET、DELETE 和分页参数使用同名 query，其他输入使用同名请求体字段。显式块必须列全字段，末尾用 `...` 才推导余项。例如 `{ id = principal.tenant_id ... }`。可信身份必须显式绑定，自动推导不会替代领域授权。已有明确来源的声明应保持显式，后续开启自动绑定会进入边界差异。带连字符的策略使用双引号。一个文件可包含多个服务分组，分组中间件在操作中间件前按声明顺序执行。

1. 目标通过 `http: ops` 选中 `http/ops.appkit`，配好 `session`。运行 `appkit gen app`。在 PostgreSQL 宿主的 `options(f entry.Flags, checks *targetMiddleware)` 内给 `checks.CheckSession` 和 `checks.CheckLimit` 赋值，使用[同一套 Admission 回调](APPLICATIONS.md)。嵌入式目标通过生成的 `newHTTPApp` 传入同一类型。缺少回调会阻止服务正常启动。
2. 所有操作都需要的检查放在目标级 `middleware`。同名检查可以在不同操作间共用，重复声明在同一操作或同时声明在目标和操作上都会被拒绝。禁止在回调中另建路由表或手写第二条绑定链。
3. 请求先经过目标检查、路由权限和会话检查，再按顺序执行操作检查。失败后立即停止，清理函数逆序执行。此时请求体尚未经过领域校验，`ReadBody` 只提供有限副本。逐笔确认仍交给 `@confirmation`，对象授权、幂等和事务复核仍由原执行器负责。操作中间件只覆盖该 HTTP 绑定。非 HTTP 入口所需的业务约束应由领域实现。
4. 同一回调可通过 `AdmissionKey` 传递私有业务值，用 `SetResponseHeader` 设置受限响应头，并用 `AfterResponse` 观察结果。参见[业务上下文和响应](APPLICATIONS.md#业务上下文和响应)。
5. 用 `appkit viz -root . -domain ../merchant -explain merchant.UpdateMerchantFee -json` 核对各目标的绑定和操作检查顺序。框架只识别回调名称与类型。身份提供方、宿主和领域各自负责身份凭证、准入判断和业务规则。

### System 自有接口和已发布的域协议

先确定谁定义接口。每个入口只在一个地方声明方法、路径、访问策略和处理器。

| 需求 | 在 `http/*.appkit` 中写什么 | 谁实现 |
|---|---|---|
| 将域操作绑定到宿主 URL | 上面的 `@handler catalog.Read` 与目标会话策略 | 域负责契约与用例 |
| 原样选用域已注册的公开或签名 HTTP 协议 | `@expose catalog.Notify` | 域负责已有路径、策略及原处理器 |
| 宿主自己的业务方法或协议 | 在 `adapter` 服务中写访问策略和本地 `@handler` | 宿主提供方法，生成器负责注册 |

`adapter` 指向清单 `adapters.transport` 精确允许的 Go 包目录。每个包使用一份 HTTP 文件，可含多个服务。服务名用导出的 Go 标识符。文件和下例中的 `internal/web` 包归同一 System。不要再用目标的 `http` 字段选择该文件。目标的 `handlers` 选择包、所属模块和监听面。包中只要包含本地接口，就需要填写 `module`，值与模块的 `Name()` 一致。只引用域协议时省略 `module`，由已发布的域决定归属。

```yaml
version: 2
kind: system
system: shop
module: example.org/shop
targets:
  - name: shop
    mode: postgres
    handlers:
      - {adapter: internal/web, module: storefront}
adapters:
  transport: [internal/web]
modules:
  - path: example.org/domain-catalog
```

下面的 `http/web.appkit` 选用一个域协议，并定义一个宿主查询和一个原样写入响应的事件流入口。若只需要本地接口，可以省去 `import` 和 `Notifications` 服务。

```text
syntax = "v2"

import catalog "example.org/domain-catalog"

type Lookup struct {
    Shop string
    Item string
    Locale *string
}

type View struct {
    Title string
}

@server (adapter: "internal/web")
service Notifications {
    @expose catalog.Notify
}

@server (adapter: "internal/web" prefix: /v1)
service Storefront {
    @doc "查看店铺中的商品"
    @middleware(CheckWorkspace)
    @permission("catalog:read")
    @handler Show
    get /shops/{shop}/items/{item} (Lookup) returns (View)

    @authenticated
    @handler Events
    get /events
}
```

在 `internal/web` 定义一个 `Handler`。例中 `Catalog` 由现有模块通过 `appkit.Provide` 或 `appkit.ProvideValue` 提供。构造器只接收业务依赖。

```go
type Handler struct{ catalog Catalog }

func NewHandler(c Catalog) *Handler { return &Handler{catalog: c} }

func (h *Handler) Show(ctx context.Context, in Lookup) (View, error) {
    return h.catalog.View(ctx, in.Shop, in.Item, in.Locale)
}

func (h *Handler) CheckWorkspace(ctx context.Context, r httpserver.AdmissionRequest) (httpserver.Permit, error) {
    return h.catalog.CheckWorkspace(ctx, r)
}

func (h *Handler) Events(w http.ResponseWriter, r *http.Request) {
    h.catalog.Stream(w, r)
}
```

运行 `appkit gen app`，生成器负责本地输入输出类型、依赖解析和路由装配。模块保留原有服务注册。请移除旧的包级挂载调用、手写路由注册和手动构造 Handler 的代码。不要从业务包调用生成的装配函数。

#### 构造、选择和顺序

- 每个选中的本地适配包定义一个非泛型的 `NewHandler`，返回 `*Handler` 或 `(*Handler, error)`。允许无参、命名类型及其指针。导入路径末段和包名不同时写显式导入别名。相同类型的多项配置用一个具名结构体表达。生成器只读取签名，编译器核对方法集。
- 在实际启用的所属模块注册之后，生成代码通过同一个 Registry 的 Setup 构造一次 Handler。所属模块可以在自己的 Setup 提供依赖。跨模块共享的依赖请在 Register 提供。缺失、重复、循环依赖、空值及构造错误均使启动失败。仅执行数据库迁移时不会构造 Handler。
- 路由顺序先按运行时启用的模块，再按同一模块在 `handlers` 的声明顺序，最后按文件内服务和方法的顺序。未加载的模块不创建 Handler。限制隐式 HTTP 的模块也不会挂载这批接口。请在集成测试中断言实际启用的模块和路由数量，防止遗漏模块或名称拼写错误。
- 省略 `surface` 使用默认监听面。选择具名监听面时填写 `surface: edge` 并由宿主配置同名的 `appkit.Surface`。不同监听面可使用同一路径。生成器拒绝同一目标同一面下相互冲突的已知模式，包括条件分组之间的冲突。
- 只给一组接口加开关时，在 `@server` 中写 `when: Preview`。业务包实现 `func (h *Handler) Preview() bool`，每次装配只求值一次。返回 false 时整组不注册，其他组照常装配。请求级权限仍在接口访问策略和 `@middleware` 中判断。
- 使用 `postgres` 目标时由生成的入口调用装配。使用 `embedded` 时宿主调用生成的 `newHTTPApp(modules, opts...)`。目标已有 `requestGuard` 时保留对应日志、守卫和准入参数。若该入口位于已有的组合适配包，可将 `assembly` 设为该包的精确目录，包须同时获得 `adapters.composition` 和 `adapters.transport` 授权并被该目标选中。只在该包生成构造入口。

#### 处理接口与协议

- 本地每个方法必须选择一种访问方式。`@public` 显式公开，`@authenticated` 要求登录，`@permission("catalog:read")` 要求已声明的权限，`@scheme("partner", "notify")` 使用已有认证方案和策略。业务授权、会话、验签和事务属于应用。跨域调用继续使用受保护的契约。
- 普通 `returns (View)` 走现有 JSON 字段绑定、输入校验、错误处理和响应信封。上例的两个路径参数都是必填项，`Locale` 是可选查询参数。写请求默认从 JSON 请求体取值。可用 `{ Shop = path.shop Item = path.item Locale = query.lang }` 显式指定来源。类型使用本文件的结构体，支持已有字符串、嵌套结构及约束。敏感输入限请求体，拒绝直接输出标记为敏感的字段。没有输入时省略参数括号。
- 不写类型和 `returns` 时，原始方法直接接收 Go 的响应写入器和请求。若 Handler 自身实现 `http.Handler`，使用 `@handler ServeHTTP`。已有处理器带附加接口时，可以在 Handler 结构体显式声明 `Feed http.Handler` 或 `Feed http.HandlerFunc` 字段，使用 `@handler Feed` 保留原对象。启用的字段不可为空，包括已赋给接口的空指针。原始响应、流式刷新和协议升级仍由处理器完成。特殊模式加双引号，如 `get "/{$}"`、`options "/{path...}"`、`any "/assets/"`。沿用 Go ServeMux 语义，包括 GET 匹配 HEAD。
- 分组和方法的 `@middleware` 顺序沿用普通操作。同名准入不能同时在目标和可能继承该目标准入的操作上声明。生成器检查默认监听面、预设角色及可能通过 `SurfaceOperations` 继承根链的具名监听面。认证包装器若要读取原对象的附加接口，必须直接接收它。`@scheme` 与操作级准入合用会将对象包装成普通的 `http.Handler`，生成器会在 `http.Handler` 字段和直接使用对象的 `@handler ServeHTTP` 上拒绝这种组合。认证只依赖标准接口时，可用普通的具名方法。本地接口按名称调用 Handler 上的准入方法。调整接口声明顺序不会改变回调归属。原始处理器能继续使用业务侧的特殊协议，避免在准入回调里二次解析完整请求。
- `@expose` 独占一个服务，不能覆盖路径、访问策略或中间件。导入别名必须与域声明一致。生成器依据 `go.mod`、`go.sum` 和本机模块缓存中的根模块核对已发布注册，缺少匹配时失败。探针、内部 RPC 和受用户授权的操作不能通过它导出。一个协议名有多条绑定时整组选取。含有内部或用户授权绑定的混合组整组拒绝。
- 选中 `@expose` 的目标须正常装配域。具名面还要将域分配到对应的 `SurfaceOperations`。显式选中的协议和已有操作经过原访问检查，其余隐式挂载被过滤。声明了 `exposurePresets` 的主程序在默认或 `all` 模式使用主协议选择，预设角色使用对应子目标的选择，其他自定义模块组合不附加主协议。
- 多状态码、响应头、原生响应和 OpenAPI 3.1 共用[响应契约](HTTP_RESPONSES.md)。例如 `appkit gen app -target shop -export openapi` 导出目标声明。静态声明无法确定所有运行时模块、条件开关及监听分配。用 `Routes()` 与 `SurfaceRoutes(name)` 核对实际装配，再用真实响应检查状态、头和正文。流式及升级协议另测消息、取消、关闭和重连。

[宿主入口检查流程](APPLICATIONS.md#核对宿主-http-入口)说明如何定位手写注册、核对声明和回放实际请求。
