# .appkit 声明与操作级准入

`appkit new domain merchant` 会创建 `contract/merchant.appkit`。新项目把业务能力写在 `contract/*.appkit`，把每个入口如何调用这些能力写在 `http/*.appkit`。两类文件都用 `syntax = "v2"` 开头。生成、格式化、检查、解释和导出共享解析器与操作模型。项目清单 `.appkit.yml` 继续使用 YAML，负责选择目标、依赖、会话提供方和权限上限。

## 迁移现有声明

下面的语法迁移适用于早期 YAML 或 v1 源文件。已在使用 v2 的项目可以直接添加 [System 自有接口和已发布的域协议](#system-自有接口和已发布的域协议)，也可以[从手写注册迁移](APPLICATIONS.md#迁移宿主手写-http-注册)。旧语法不兼容，先在干净分支用新工具分别预览域仓和宿主仓。

```sh
appkit gen app -dir . -migrate-syntax
```

检查 JSON 的 `Changes`，将本次 `Digest` 的完整值填入下列命令。`AlreadyApplied` 为 true 时跳过写入。无需改扩展名或维护新旧两份声明。

```sh
appkit gen app -dir . -migrate-syntax -apply 'sha256:...'
appkit gen app -fmt -check
appkit gen app
appkit gen app -check
make verify
```

- 迁移器读取早期 YAML 和 `syntax = "v1"` 的 `.appkit` 文件。旧 `on` 资源名由宿主的实际路径取代，逐条保留 HTTP 方法、路径与显式字段来源。旧结构体 `Service` 及其引用自动改为 `ServiceDTO`，如已重名需先消除冲突。它保留注释文本并集中放到文件头。新语法文件原样保留。转换后重新解析，逐个比较类型、操作、权限、事件、错误和路由，再对整个项目做引用校验。若输入已变，重新预览。未知字段、锚点、空值、多个文档或不能无损表示的内容会中止计划。
- `-fmt` 统一空白、声明顺序和注释位置。`-inspect-migration` 对比时可读取旧基线。常规生成拒绝旧语法。项目清单、子包契约、数据库声明和 Go 源码保持原样。禁止同时维护两份操作源。
- 验收时对照调用方、授权范围和生成物。回退时一起恢复本次变更前的源文件、生成物和工具版本。不移动标签，不改 SQL。旧版基线无法由新工具读取时，按[首次接入与破坏性升级](BOUNDARY.md#首次接入与破坏性升级)独立复核。单独提交准入策略的变化，便于审查。

## 保留域内服务的现有入口

已有域把 `operations` 放在 `contract/contract.yaml` 时，也使用上面的 `-migrate-syntax`。计划创建 `contract/<域名>.appkit` 并删除旧根文件。已有 `exposure` 仍决定各目标的挂载范围。类型包和独立协议的 Go 实现继续由原项目维护。转换前先用原版本恢复生成基线。工具会比较操作、协议、权限、事件、错误、SDK 和完整生成结果。无法还原原行为或存在生成漂移时，计划失败且不写文件。旧根文件可复用 YAML 锚点，转换后保留展开值，注释集中到文件头。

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

同一域的域内服务只有一份根声明。每个方法对应一个 `@handler`，路径和动词必须符合该动作的原有规则。`@permission(read)` 对应 `catalog:read`，公开操作必须显式标注 `@public`。协议每条路由单独声明访问策略。`@protocol` 可带 `when` 或 `unless` 条件，允许的策略为 `@internal`、`@public`、`@permission("域:权限")` 和 `@scheme("方案", "策略")`。迁移器写出完整输入绑定，保留路径参数、别名和请求来源。手写绑定省略字段时需用 `...`，身份字段始终显式指定。

`@platform`、`@tenantFrom(owner_id, "catalog:delegate")`、`@tenantLookup("catalog:delegate")`、`@tenantBatch("catalog:batch")` 和 `@sharedWhen(scope, "global", "catalog:global")` 沿用已有作用域校验。确认、挑战、缓存失效、快照、摘要、任务和事件投递等约束随方法迁移。访问策略和业务判断仍由原服务负责。要把现有入口移交给独立宿主，另行按[领域与宿主迁移流程](APPLICATIONS.md)评估调用方和授权变化。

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

省略绑定块时，`{id}` 取自路径，GET、DELETE 和分页参数使用同名 query，其他输入使用同名请求体字段。显式块必须列全字段，末尾用 `...` 才推导余项。例如 `{ id = principal.tenant_id ... }`。可信身份必须显式绑定，自动推导不会替代领域授权。已有明确来源的迁移计划保持显式，后续开启自动绑定会进入边界差异。带连字符的策略使用双引号。一个文件可包含多个服务分组，分组中间件在操作中间件前按声明顺序执行。

1. 目标通过 `http: ops` 选中 `http/ops.appkit`，配好 `session`。运行 `appkit gen app`。在 PostgreSQL 宿主的 `options(f entry.Flags, checks *targetMiddleware)` 内给 `checks.CheckSession` 和 `checks.CheckLimit` 赋值，使用[同一套 Admission 回调](APPLICATIONS.md)。嵌入式目标通过生成的 `newHTTPApp` 传入同一类型。缺少回调会阻止服务正常启动。
2. 所有操作都需要的检查放在目标级 `middleware`。同名检查可以在不同操作间共用，重复声明在同一操作或同时声明在目标和操作上都会被拒绝。禁止在回调中另建路由表或手写第二条绑定链。
3. 请求先经过目标检查、路由权限和会话检查，再按顺序执行操作检查。失败后立即停止，清理函数逆序执行。此时请求体尚未经过领域校验，`ReadBody` 只提供有限副本。逐笔确认仍交给 `@confirmation`，对象授权、幂等和事务复核仍由原执行器负责。操作中间件只覆盖该 HTTP 绑定。非 HTTP 入口所需的业务约束应由领域实现。
4. 用 `appkit viz -root . -domain ../merchant -explain merchant.UpdateMerchantFee -json` 核对各目标的绑定和操作检查顺序。框架只识别回调名称与类型。身份提供方、宿主和领域各自负责身份凭证、准入判断和业务规则。

### System 自有接口和已发布的域协议

先确定谁定义接口。每个入口只在一个地方声明方法、路径、访问策略和处理器。

| 需求 | 在 `http/*.appkit` 中写什么 | 谁实现 |
|---|---|---|
| 将域操作绑定到宿主 URL | 上面的 `@handler catalog.Read` 与目标会话策略 | 域负责契约与用例 |
| 原样选用域已注册的公开或签名 HTTP 协议 | `@expose catalog.Notify` | 域负责已有路径、策略及原处理器 |
| 宿主自己的业务方法或协议 | 在 `adapter` 服务中写访问策略和本地 `@handler` | 宿主提供方法，生成器负责注册 |

`adapter` 指向清单 `adapters.transport` 精确允许的 Go 包目录。每个包使用一份 HTTP 文件，可含多个服务。服务名用导出的 Go 标识符。文件和下例中的 `internal/web` 包归同一 System。不要再用目标的 `http` 字段选择该文件。依赖由宿主在原来的分支或监听面上注入，可以继续复用已有注册接口。项目清单只需要声明目标、目录和依赖。

```yaml
version: 2
kind: system
system: shop
module: example.org/shop
targets:
  - {name: shop, mode: postgres}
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

运行 `appkit gen app` 后，`internal/web/appkit_http.gen.go` 提供 `NotificationsHTTP`、`mountStorefrontHTTP` 和本地输入输出类型。宿主在现有的 `Register` 里调用一次生成的注册函数。传入的 `h` 在本包实现以下方法，`checkWorkspace` 是已有的 `httpserver.Admission`。若原来用 `reg.Surface(name)` 或包内的保护器，继续传它，保留原来的调用顺序。

```go
type storefront interface {
    Show(context.Context, Lookup) (View, error)
    Events(http.ResponseWriter, *http.Request)
}

func registerStorefront(reg *appkit.Registry, h storefront, checkWorkspace httpserver.Admission) error {
    return mountStorefrontHTTP(reg, h, mountStorefrontMiddleware{
        CheckWorkspace: checkWorkspace,
    })
}
```

有中间件的服务在挂载前核对所有字段，缺少任一项会返回带名称的错误。将错误传给 `Register` 的调用方。未配置中间件时直接调用 `mountStorefrontHTTP(reg, h)`，无需传入检查或处理返回值。

- 本地每个方法必须选择一种访问方式。`@public` 显式公开，`@authenticated` 要求登录，`@permission("catalog:read")` 要求已声明的权限，`@scheme("partner", "notify")` 使用已有认证方案和策略。业务授权、会话、验签和事务属于应用。跨域调用继续使用受保护的契约。
- 带 `returns` 的方法走现有 JSON 字段绑定、输入校验、错误处理和响应信封。上例的两个路径参数都是必填项，`Locale` 是可选查询参数。写请求默认从 JSON 请求体取值。可用 `{ Shop = path.shop Item = path.item Locale = query.lang }` 显式指定来源。类型使用本文件的结构体，支持已有字符串、嵌套结构及约束。敏感输入限请求体，拒绝直接输出标记为敏感的字段。没有输入时省略参数括号。
- 不写类型和 `returns` 时，原始方法直接接收 Go 的响应写入器和请求。可通过 `@handler ServeHTTP` 传入现成的 `http.Handler`。原始响应、流式刷新和协议升级仍由处理器完成。特殊模式加双引号，如 `get "/{$}"`、`options "/{path...}"`、`any "/assets/"`。沿用 Go ServeMux 语义，包括 GET 匹配 HEAD。
- 分组和方法的 `@middleware` 顺序沿用普通操作。与目标级中间件一样，按字段名传入各个准入回调。调整接口声明顺序不会改变回调归属。原始处理器能继续使用业务侧的特殊协议，避免在准入回调里二次解析完整请求。
- `@expose` 独占一个服务，不能覆盖路径、访问策略或中间件。导入别名必须与域声明一致。生成器依据 `go.mod`、`go.sum` 和本机模块缓存中的根模块核对已发布注册，缺少匹配时失败。探针、内部 RPC 和受用户授权的操作不能通过它导出。一个协议名有多条绑定时整组选取。含有内部或用户授权绑定的混合组整组拒绝。
- 在需要该协议的目标里给原有 `AppOptions` 追加 `web.NotificationsHTTP("")`。默认端口关闭时，使用 `web.NotificationsHTTP("edge")` 并将域分配到原来的 `SurfaceOperations("catalog")` 监听面。宿主仍需正常装配域。选中的域只保留明确选择的协议和原有的显式操作，其他隐式路由会被过滤。原处理器只经过一次认证。未选中的域保持既有行为。
- 目标契约的 `-export` 只覆盖该目标声明的契约入口。原始协议和运行时分支的文档由应用验证。用 `appkit viz -root . -lint -category declaration -json` 看声明位置，用 `appkit viz -root . -lint-routes -json` 查看文档及未解析位置。监听面与实际启用集合用 `Routes()` 在装配后核对。

[从现有 Go 注册迁移](APPLICATIONS.md#迁移宿主手写-http-注册)包括预览、审查和回放步骤。
