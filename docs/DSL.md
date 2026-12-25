# .appkit DSL 语法参考（v2）

`contract/*.appkit` 定义业务域的对外能力，`http/*.appkit` 定义 System 的 HTTP / SSE / WebSocket / MCP 入口。两类文件均以 `syntax = "v2"` 开头，生成、格式化、检查与 OpenAPI 导出共用同一解析器。

```sh
appkit gen app -fmt -check   # 检查格式与语法
appkit gen app -fmt          # 格式化声明文件
appkit gen app               # 重新生成受管代码
```

## 1. 领域契约（`contract/*.appkit`）

同一域的所有 `contract/*.appkit` 合并为一个服务。请求与响应使用 Go 风格的具名结构体，方法签名为 `Method(Req) (Resp, error)`（`context.Context`、事务和错误转换由生成器自动接入）。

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

### 操作注解速查

| 注解 | 含义 |
|---|---|
| `@query` / `@query(list)` / `@query(report)` | 单条查询 / 分页列表 / 带汇总报表（框架自动补分页与元数据） |
| `@query(current)` / `@query(search)` | 当前身份空输入查询 / POST 敏感正文检索 |
| `@command` / `@command(patch\|replace\|delete\|action.<x>\|dispatch)` | 受管写命令（默认创建）；`dispatch` 用于外部权威服务变更 |
| `@permission(code)` / `@public` / `@authenticated` | 访问策略：域内权限、显式公开、或仅需已登录 |
| `@confirmation(name)` / `@inbox("topic")` / `@awaitJob("name")` | 逐笔确认 / 幂等事件消费 / 同步等待持久任务结果 |
| `@platform` / `@tenantFrom(...)` / `@tenantLookup(...)` / `@tenantBatch(...)` / `@sharedWhen(...)` | 平台与多租户作用域声明 |

### 字段类型与校验 Tag

- **原生类型**：支持 `string`、`int`、`int64`、`float64`、`bool`、`time.Time`（映射 UTC 字符串）及有界 `json.RawMessage`（配合 `validate:"max_bytes=..."`）；支持具名/嵌套结构体、`[]T`、`map[string]string`。
- **可选字段**：标量与结构体使用 `*T`；切片、`map`、`json.RawMessage` 使用 `json:",omitempty"`；可选修饰符 `validate:"nullable"`、`validate:"allow_empty"`。
- **JSON 名称**：默认从 Go 导出字段名推导 `snake_case`，可显式指定 `json:"orderId"`。
- **常用校验**：`uuid`、`decimal,precision=18,scale=2`、`integer,min=1`、`utc`、`max_items=20,dive,uuid`、`max_bytes=1024`；`sensitive:"true"` 标记敏感字段（禁止出现在 query 或未脱敏响应中）。
- **事件与错误**：`event Updated "merchant.updated" { id "string" required }`、`error INVALID_ENTRY 400 "无效条目"`。
- **独立 RPC / 流式契约包**：可在 `contract/<pkg>/contract.appkit` 声明（`contract <pkg>` + `system <sys>`，支持 `@rpc`、`@internalRPC`、`@idempotent`、`@permission`、`@invokeMiB`、`@cursor`、`@terminalEvent`）。

### 复用共享类型

同域根目录跨文件直接引用；跨文件/跨仓共享结构体放在单层包（如 `contract/shared/types.appkit`），声明 `package shared` 后在消费方 `import` 即可。跨仓共享需在 `.appkit.yml` 的 `packages` 逐包授权并通过 `go.mod`/`go.sum` 固定版本。

---

## 2. 域内服务与专有协议

如果域自身持有 HTTP 路由或专有协议，在 `contract/<domain>.appkit` 中写 `service <domain>`：

```go
service catalog {
    @handler Lookup
    get /catalog/v1/items/{id} { id = path.id }
    @protocol Export {
        @permission("catalog:export") get "/catalog/export/summary"
    }
}
```

`@protocol` 支持 `when` / `unless` 条件，每条路由单独声明 `@internal`、`@public`、`@permission("域:权限")` 或 `@scheme("方案", "策略")`。

---

## 3. System HTTP 入口与 MCP

### System 自有接口和已发布的域协议

| 需求 | 在 `http/*.appkit` / `.appkit.yml` 中写什么 | 谁实现 |
|---|---|---|
| 发布域操作并在宿主授权挂载 | 域内声明 `service` / 操作，宿主通过 `exposure` 选择范围 | 域负责契约与用例 |
| 原样选用域已发布的公开或签名协议 | `@expose catalog.Notify`（独占一个 `service`） | 域负责路径、策略与处理器 |
| 宿主自有业务接口或流式入口 | 在 `@server(adapter: "...")` 服务中写 `@handler` | 宿主实现 `Handler`，生成器装配 |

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

对应在 `internal/web` 中提供唯一的非泛型 `NewHandler(...) *Handler`（或 `(*Handler, error)`）：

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

核心规则：
- **访问策略必选**：每个本地方法必须显式标注 `@public`、`@authenticated`、`@permission("domain:code")` 或 `@scheme("方案", "策略")`。
- **中间件顺序**：`service` 级与方法级 `@middleware(...)` 按声明顺序在路由权限与会话检查之后执行；同一操作禁止重复声明同名中间件。
- **条件开关**：`@server(..., when: Preview)` 调用一次 `h.Preview() bool`，返回 `false` 时整组不挂载。
- **多状态 / 原生 / SSE / WebSocket 响应**：详见 [HTTP 与流式协议契约](agent/HTTP_AND_PROTOCOLS.md)。

### MCP 端点与按 Tool / Resource 独立鉴权（v0.26.5+）

在 `http/*.appkit` 中使用 `@server(adapter: "..." protocol: "mcp" prefix: /mcp)` 声明 MCP 服务，服务内用 `@mcp(tool: "...", desc: "...")` 和 `@mcp(resource: "<uri-template>")` 声明工具与资源（每个 MCP handler 必须声明强类型返回）：

```text
syntax = "v2"

type SearchReq struct {
    Query string
}

type SearchResp struct {
    Summary string
}

type DeleteReq struct {
    ID string `validate:"uuid"`
}

type DeleteResp struct {
    ID string
}

type ProfileResp struct {
    Name string
}

@server(adapter: "internal/mcp" protocol: "mcp" prefix: /mcp)
service Assistant {
    @permission("docs:read")
    @mcp(tool: "search_docs", desc: "搜索文档")
    @handler SearchDocs (SearchReq) returns (SearchResp)

    @permission("docs:delete")
    @mcp(tool: "delete_doc", desc: "删除文档")
    @handler DeleteDoc (DeleteReq) returns (DeleteResp)

    @authenticated
    @mcp(resource: "docs://profile")
    @handler CurrentProfile returns (ProfileResp)
}
```

权限模型：
- **允许同端点多权限**：同一个 `/mcp` 端点上的不同 tool/resource 可以声明各自的 `@permission(...)` 或 `@authenticated`（禁止在同一端点混挂 `@public`/`@scheme` 与用户认证）。
- **两层防护**：当所有项共享同一权限时，HTTP 路由直接以该权限挂载；当存在不同权限时，HTTP 路由以 `MountAuthenticated` 挂载，同时为每个 `@permission(...)` 的 tool 生成 `.WithAuthorize(...)`、为 resource 生成 `Authorize`，在 `tools/call`（返回 `isError: true` + `PERMISSION_DENIED`）和 `resources/read`（返回 JSON-RPC `-32003` + `PERMISSION_DENIED`）前强制执行权限校验。
- **排障定位**：运行 `appkit viz -root . -explain <op> -json` 查看各目标的绑定与中间件顺序。
