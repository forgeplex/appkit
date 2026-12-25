# AppKit v2 DSL 速查卡

所有 `.appkit` 文件以 `syntax = "v2"` 开头，支持 `//` 与 `/* */` 注释。

## 1. Domain 契约（`contract/*.appkit`）

```go
syntax = "v2"
domain catalog

permission read "查看商品"
permission create "创建商品"

type (
    GetItemReq struct {
        ID string `validate:"uuid"`
    }
    CreateItemReq struct {
        Title  string   `validate:"required,max=120"`
        Amount string   `validate:"decimal,precision=18,scale=2"`
        Tags   []string `json:",omitempty" validate:"max_items=20,dive,max=32"`
        Note   *string  `json:",omitempty" validate:"max=500"`
    }
    Item struct {
        ID    string
        Title string
    }
)

type Service interface {
    @permission(read)
    @query
    GetItem(GetItemReq) (Item, error)

    @permission(create)
    @command
    CreateItem(CreateItemReq) (Item, error)
}
```

### 常用注解
- **查询**：`@query`（单条）、`@query(list)`（分页列表）、`@query(report)`（带汇总）、`@query(current)`（当前身份空输入）、`@query(search)`（POST 敏感正文检索）。
- **命令**：`@command`（创建）、`@command(patch|replace|delete|action.<x>|dispatch)`。
- **访问控制**：`@permission(code)`、`@authenticated`、`@public`、`@scheme("scheme", "policy")`。
- **执行与租户**：`@confirmation(name)`、`@inbox("topic")`、`@awaitJob("name")`、`@platform`、`@tenantFrom(field, "domain:delegate")`、`@tenantLookup("domain:delegate")`、`@tenantBatch("domain:batch")`、`@sharedWhen(field, "val", "domain:perm")`。

### 类型与校验 Tag
- 原生标量：`string`、`int`、`int64`、`float64`、`bool`、`time.Time`（映射 UTC 字符串）、有界 `json.RawMessage`（配 `validate:"max_bytes=..."`）。
- 可选字段：标量/结构体用 `*T`；切片/map/`json.RawMessage` 用 `json:",omitempty"`；可组合 `validate:"nullable"`、`validate:"allow_empty"`。
- 敏感字段：`sensitive:"true"`（限请求体，禁止直接回显未脱敏响应）。
- 事件与错误：`event Updated "catalog.updated" { id "string" required }`、`error INVALID_ITEM 400 "无效商品"`。

## 2. System HTTP / SSE / WebSocket / MCP（`http/*.appkit`）

```text
syntax = "v2"

@server (adapter: "internal/web" prefix: /v1)
service Storefront {
    @doc "查看商品"
    @middleware(CheckWorkspace)
    @permission("catalog:read")
    @handler Show
    get /items/{id} (Lookup) returns (View)

    @authenticated
    @handler Events
    get /events returns (sse)

    @authenticated
    @handler Chat
    get /chat returns (websocket)
}
```

- **响应形式**：`returns (T)`（信封 `{"data":...}`）、`returns (json T)`（裸 JSON）、`returns (empty)`（204）、`returns (native T[, ...])`、`returns (binary ["mime"])`、`returns (redirect)`、`returns (passthrough)`、`returns (sse)`、`returns (websocket)`，支持多状态块与 `|` 联合。
- **Handler 构造**：每个 `adapter` 包提供唯一非泛型 `NewHandler(...) *Handler` 或 `(*Handler, error)`，依赖从 Registry 自动解析。
- **域协议复用**：`@expose catalog.Notify` 独占一个 `service`，原样保留域路径与策略。

### MCP 单端点多权限（v0.26.5+）

```text
syntax = "v2"

type SearchReq struct { Query string }
type SearchResp struct { Summary string }
type DeleteReq struct { ID string `validate:"uuid"` }
type DeleteResp struct { ID string }
type ProfileResp struct { Name string }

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

- 允许同一 `/mcp` 端点上的不同 tool/resource 声明各自 `@permission(...)` / `@authenticated`（禁止与 `@public`/`@scheme` 混挂）。
- 权限不一致时 HTTP 路由自动以 `MountAuthenticated` 挂载，每个 tool/resource 在 `tools/call` / `resources/read` 前独立执行 `PermissionDecl.Authorize(ctx)`。
