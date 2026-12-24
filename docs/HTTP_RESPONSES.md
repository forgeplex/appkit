# HTTP 响应与 OpenAPI

在 [System 接口](DSL.md#system-自有接口和已发布的域协议)里写一次 `returns`。生成的 Go 返回类型、响应写入、回放检查与 OpenAPI 共用这份声明。已发布的 Domain 操作仍由 Domain 定义，不在 System 重写返回类型。

## 选择状态和响应头

在根清单中，将 `internal/web` 加入程序对应的 `http.<入口>.services`。在包内提供 `NewHandler`。以下为 `http/jobs.appkit` 示例。

```text
syntax = "v2"

type Lookup struct {
    ID string
}

type Receipt struct {
    // 任务编号
    ID string
    // 当前处理状态
    Status string
}

type Conflict struct {
    Reason string
}

@server (adapter: "internal/web" prefix: /v1)
service Jobs {
    @doc "读取任务"
    @authenticated
    @handler Read
    get /jobs/{id} (Lookup) returns (Receipt)

    @doc "提交任务\n需要继续处理时，客户端按 Location 查询。"
    @permission("jobs:submit")
    @handler Start
    post /jobs returns {
        200 (json Receipt) headers ("Cache-Control": "no-store")
        202 (json Receipt) headers ("Cache-Control": "no-store" "Location": string)
        204 (empty)
        409 (json Conflict)
    }

    @authenticated
    @handler History
    get /history returns (native []Receipt, ...)

    @authenticated
    @handler Events
    get /events returns (sse)

    @authenticated
    @handler Chat
    get /chat returns (websocket)
}
```

| 声明 | 默认状态 | 响应正文 |
| --- | --- | --- |
| `returns (Receipt)` | 200 | `{"data":{"id":"42","status":"done"}}` |
| `returns ([]Receipt)` | 200 | `{"data":[{"id":"42","status":"done"}]}` |
| `returns (json Receipt)` | 200 | `{"id":"42","status":"done"}` |
| `returns (json []Receipt)` | 200 | `[{"id":"42","status":"done"}]` |
| `returns (empty)` | 204 | 无正文 |
| `returns (native Receipt)` | 200 | 原生处理器自行写入顶层 JSON 对象，检查时只允许声明字段 |
| `returns (native Receipt, ...)` | 200 | 检查已声明字段，允许其他顶层属性 |
| `returns (native []Receipt)` | 200 | 原生处理器写入顶层 JSON 数组，逐项核对对象字段，允许空数组 |
| `returns (native []Receipt, ...)` | 200 | 数组每项都要满足已声明字段，允许各项带额外属性 |
| `returns (native)` | 204 | 原生处理器写入空响应 |
| `returns (binary)` / `returns (binary "text/csv")` / `returns (media "text/html")` | 200 | 显式二进制/非 JSON 媒体流边界；若指定媒体类型则检查 `Content-Type` |
| `returns (redirect)` | 303 | 显式 HTTP 重定向边界（3xx），回放检查 `Location` 头 |
| `returns (passthrough)` | 200 | 显式透传/上游反向代理边界，不强制 JSON 校验 |
| `returns (sse)` | 200 | GET 或 POST，检查 `text/event-stream` |
| `returns (websocket)` | 101 | GET，检查 HTTP 升级响应头 |

同一状态码支持联合分支 `|`，例如 `200 (json []Receipt | json ReceiptPage)` 或 `200 (native []Receipt | native ReceiptPage)`：生成类型按类型名区分字段（如 `Status200ReceiptList` / `Status200ReceiptPage`），回放检查在任意匹配分支通过时放行，OpenAPI 导出 `oneOf`。显式边界 `binary`、`media`、`redirect`、`passthrough` 属于已声明响应，`appkit viz -lint-routes` 不会对其误报 `route-doc-untyped-response`。

单个 JSON 返回类型且没有动态头时，保留 `(Receipt, error)` 形式。多状态、动态头或空正文使用生成的 `服务名方法名Response`。一次只选一个分支。空正文用 `Status204: true`。业务错误若已有指定 JSON 结构，直接选相应分支。返回非空 `error` 时走框架统一错误处理。

```go
func (h *Handler) Start(ctx context.Context) (JobsStartResponse, error) {
    receipt, err := h.jobs.Start(ctx)
    if err != nil {
        return JobsStartResponse{}, err
    }
    if receipt.Status == "pending" {
        return JobsStartResponse{
            Status202: &receipt,
            Header: http.Header{"Location": {"/v1/jobs/" + url.PathEscape(receipt.ID)}},
        }, nil
    }
    return JobsStartResponse{Status200: &receipt}, nil
}
```

固定头由生成器写入。`string` 要求处理器提供一个非空值。漏选、多选、缺头、重复头、未知动态头或字段不合规会在写入前返回 500。每一分支独立声明必需的头。回放允许框架或代理另外写入未声明的头。

可声明 `Cache-Control`、`Content-Disposition`、`ETag`、`Last-Modified`、`Link`、`Location`、`Retry-After`、`Vary` 及非保留的 `X-` 自定义头。禁止控制字符、身份及代理指令等保留名。业务负责校验链接目的地和缓存语义。身份、Cookie、协议升级和媒体类型不通过这个字段写入。

## 现有处理器如何验收

原生入口保留 `func(http.ResponseWriter, *http.Request)`，框架不截获写入器，也不缓冲流。原生分支可组合使用，同一方法不能混用生成写入与原生写入。如果给原生处理器声明了输入类型，文档会列出参数，实际读取和验证由处理器负责。

顶层数组适用于已有原生接口。`returns { 201 (native []Receipt) }` 要求成功时返回 `201` 和 JSON 数组。`null`、单个对象、缺少必填字段的元素均会导致回放失败。

Domain 的 `@protocol` 在访问策略和方法路径后也可用原生响应形式。把下面的路由放在域服务内部。探针由框架管理，保留 204 语义。

```text
@protocol Updates unless "Headless" {
    @doc "订阅变更"
    @internal post "/v2/updates" returns (sse)
}
```

有显式响应的包会生成 `CheckHTTPResponse`。System 将服务名作为第一个参数。Domain 使用协议名，例如 `Updates`。第二个参数传包含前缀的声明模式，包括占位符。示例中的 `res` 是通过测试服务器实际调用得到的 `*http.Response`。

```go
defer res.Body.Close()
if err := web.CheckHTTPResponse("Jobs", "POST /v1/jobs", res); err != nil {
    t.Fatal(err)
}
```

- 生成式接口声明 4xx 或 5xx 时，同一状态可能来自框架拒绝。OpenAPI 同时列出业务响应和 `application/problem+json`。业务分支必需的头记录在 `x-appkit-declared-response`，空正文分支标作 `x-appkit-declared-empty`。不能对框架拒绝强制要求业务响应头。
- 断言只匹配已声明分支。业务用例另行断言预期状态、字段值和头值。框架拒绝和准入拒绝也要分别测试。
- JSON 检查最多读取 4 MiB，空正文检查最多读 1 字节。需要另作断言时，先保存响应，再传入副本。调用方负责关闭正文。
- SSE 和 WebSocket 仅检查响应状态与握手头，保留流给真实客户端。WebSocket 的握手关联由客户端完成。V2 双向调用的请求和响应还须协商 `Sec-WebSocket-Protocol: appkit.contract.bidi.v1`。通用原生 WebSocket 没有这个要求。消息顺序、内容、取消、关闭和重连都要用对应客户端验证。

`appkit viz -lint-routes` 在域的路由注册和响应检查代码都与当前生成结果一致时，按访问策略、方法和路径关联 `@protocol` 的 `returns`。缺少文件或生成结果过期时，先运行 `appkit gen app -check` 定位差异。检查报告按状态码区分数组和单条记录。缺少响应声明时，在对应的 `@protocol` 中按实际协议补充 `returns`。不要编辑生成文件。静态声明仍需用实际响应验证。

## 只读导出

使用和生成相同的声明、权限、字段类型和校验规则。`@doc` 首行为摘要，余下为说明。紧邻结构体字段的 `//` 注释和行尾注释进入字段描述。接口说明和注释会出现在导出文件里，避免放入密钥等敏感内容。

```sh
appkit gen app -dir ./domain -export openapi
appkit gen app -dir ./system -target shop -export openapi
appkit gen app -dir ./system -target shop -surface portal -export openapi
appkit gen app -dir ./system -target shop -role reader -export openapi
```

V2 能力调用的 HTTP 与 RPC 入口共用 `wire.ReadInvocation`。升级前请核对旧 HTTP 客户端，必须准确匹配字段名，省略不发送的可选字段，按 JSON 数字发送数值。显式 `null`、带引号的数字、未知或重复字段会返回 422。鉴权仍在读取请求体之前，超出大小限制返回 413。

V2 调用的请求和响应若共用一个 Go 类型，序列化结果仍可能不同。例如，未省略的`nil` 切片或映射在响应中写成 `null`，严格请求解码仍拒绝 `null`。文档只在两侧语义不同时拆分对应的类型引用。

输出为标准输出上的 OpenAPI 3.1 YAML。上述命令不改写应用。导出范围取决于目标和监听面。

1. 独立 Domain 导出自己的本地操作、协议及探针。内部 RPC 保持各自的契约包文档。
2. System 默认筛选目标的默认监听面 Handler，另附整份目标操作授权。`-surface` 只选该具名监听面声明的 Handler 和 `@expose`。`SurfaceOperations` 的实际运行分配可能改变域操作所在监听面，详见 `x-appkit-operation-surface` 和 `x-appkit-operation-scope`。运行时设置了 `SurfaceOperations` 的具名监听面会继承目标准入，即使该进程没有启用所分配的域。声明了 `requestGuard` 的默认入口以及声明了 `@expose` 的具名入口标记 `x-appkit-request-guard`。即使本次不启用被引用的域，保护仍然生效。其他具名入口以 `x-appkit-request-guard-if-surface-operations` 标明有条件的继承。`x-appkit-middleware` 只列出 DSL 中的分组和操作检查。
3. 主目标声明 `exposurePresets` 时，省略 `-role` 或使用 `all` 选择主目标。具体角色只选清单指向的子目标，不会继承主目标入口。其他角色无法离线推断，导出会失败。

没有声明响应的原生接口保留 `default` 和 `x-appkit-schema: unspecified`。已发布域根模块的 `exposure` 依据 `go.mod`、`go.sum` 和本机缓存中的注册表核对路径、方法、权限及版本。独立契约模块可能与根模块版本不同，故这类操作只报告 `registration-only`，完整类型需从相应域的源码导出。缺少固定模块、校验不符或授权项没有匹配注册时导出失败。

OpenAPI 的路径表不直接表达 Go ServeMux 的任意方法、子树或剩余路径通配符。这些模式完整保存在 `x-appkit-serve-mux`。条件开关保留为 `x-appkit-when` 和 `x-appkit-unless`。上线前用 `Routes()`、`SurfaceRoutes(name)` 对照实际装配，分别回放开启和关闭的配置。
