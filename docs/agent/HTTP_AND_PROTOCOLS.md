# HTTP 响应、流式协议（SSE / WSS）、MCP 与 OpenAPI 契约

本页定义 `http/*.appkit` 与 `@protocol` 的响应契约、WebSocket 限流守卫、回放检查及 OpenAPI 3.1 导出规则。

## 1. HTTP 响应状态、头与原生边界

在 `http/*.appkit` 中写一次 `returns`，生成类型、响应写入、`CheckHTTPResponse` 与 OpenAPI 共用同一声明：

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

### `returns` 语义速查表

| 声明 | 默认状态 | 响应正文与校验 |
|---|---|---|
| `returns (T)` / `returns ([]T)` | 200 | 标准信封 `{"data": ...}` |
| `returns (json T)` / `returns (json []T)` | 200 | 裸顶层 JSON 对象 / 数组 |
| `returns (empty)` | 204 | 无正文 |
| `returns (native T)` / `returns (native T, ...)` | 200 | 原生处理器自行写顶层 JSON 对象；`, ...` 允许额外顶层字段 |
| `returns (native []T)` / `returns (native []T, ...)` | 200 | 原生处理器写顶层 JSON 数组（`null` / 单对象会失败） |
| `returns (native)` | 204 | 原生处理器写空响应 |
| `returns (binary)` / `returns (binary "text/csv")` / `returns (media "text/html")` | 200 | 显式二进制/非 JSON 媒体流边界；指定媒体类型时校验 `Content-Type` |
| `returns (redirect)` / `returns (passthrough)` | 303 / 200 | 显式 3xx 重定向（检查 `Location`）/ 上游透传边界 |
| `returns (sse)` / `returns (websocket)` | 200 / 101 | 校验 `text/event-stream` / HTTP 升级握手头 |

- **联合分支**：同状态码支持 `|`，如 `200 (json []Receipt | json ReceiptPage)`，OpenAPI 导出 `oneOf`。
- **多状态响应结构**：单 JSON 返回且无动态头时保持 `(Receipt, error)`；多状态/动态头/空正文生成 `<Service><Method>Response`，每次只选一个分支（漏选、多选、缺动态头或字段违规在写入前返回 500）。
- **允许声明的响应头**：`Cache-Control`、`Content-Disposition`、`ETag`、`Last-Modified`、`Link`、`Location`、`Retry-After`、`Vary` 及非保留 `X-*`；禁止控制字符及身份/Cookie/代理保留头。

## 2. Domain 专有协议与回放验收

Domain `@protocol` 支持在方法路径后声明原生响应形式：

```text
@protocol Updates unless "Headless" {
    @doc "订阅变更"
    @internal post "/v2/updates" returns (sse)
}
```

带显式响应的包会生成 `CheckHTTPResponse(serviceOrProtocol, pattern, res)`，供测试直接校验真实 `*http.Response`（JSON 最多读 4 MiB，空正文最多读 1 字节；SSE/WS 只校验状态与握手头，V2 双向流另需 `Sec-WebSocket-Protocol: appkit.contract.bidi.v1`）。

## 3. 远程双向 Stream：WSS

### 远程双向 Stream：WSS

V2 Bidi 远程 Transport 位于 `httpserver` 子包。服务器必须把 `WebSocketHub` 注册为 Host `ManagedService` 并**显式设置连接数及双向帧/字节速率与突发上限**（无隐式生产默认预算，`MaxMessageBytes` 不得大于 Inbound/Outbound `ByteBurst`）：

```go
hub, err := httpserver.NewWebSocketHubWithLimits(httpserver.WebSocketHubLimits{
	MaxConnections: 64,
	Inbound: httpserver.WebSocketRateLimits{
		FramesPerSecond: 10,
		FrameBurst:      2,
		BytesPerSecond:  1 << 20,
		ByteBurst:       1 << 20,
	},
	Outbound: httpserver.WebSocketRateLimits{
		FramesPerSecond: 10,
		FrameBurst:      2,
		BytesPerSecond:  1 << 20,
		ByteBurst:       1 << 20,
	},
})
if err != nil {
	return err
}
if err := reg.ManagedService("websocket-hub", appkit.ServiceCritical,
	func(*appkit.Registry) (appkit.ManagedService, error) { return hub, nil }); err != nil {
	return err
}

handler, err := chatv2.NewChatWebSocketHandlerV2(httpserver.WebSocketConfig{
	Stream: contract.StreamConfig{
		MaxDuration: 10 * time.Minute, IdleTimeout: time.Minute,
		CloseTimeout: 5 * time.Second, QueueSize: 16,
	},
	MaxMessageBytes: 1 << 20, HandshakeTimeout: 5 * time.Second,
	WriteTimeout:   10 * time.Second,
	OriginPatterns: []string{"https://console.example.test"},
	Hub:            hub,
}, chatService)
if err != nil {
	return err
}
reg.MountAuthenticated("GET /v2/chat", handler)
```

认证在 Upgrade 前执行，绝不从 query、URL 参数或消息帧读取身份；跨 Origin 浏览器只放行显式 `OriginPatterns`。

## 4. MCP 协议与逐项鉴权

- `httpserver.MCPTool` 与 `httpserver.MCPResource` 支持 `Authorize func(ctx context.Context) error`（`MCPTool.WithAuthorize(...)`）。
- `tools/call` 鉴权失败返回 MCP 工具错误 `isError: true`（包含 `PERMISSION_DENIED`）；`resources/read` 鉴权失败返回 JSON-RPC `-32003`（包含 `PERMISSION_DENIED`）。
- DSL 声明规则见 [docs/DSL.md §MCP](../DSL.md#mcp-端点与按-tool--resource-独立鉴权v0265)。

## 5. OpenAPI 3.1 只读导出

```sh
appkit gen app -dir ./domain -export openapi
appkit gen app -dir ./system -target shop -export openapi
appkit gen app -dir ./system -target shop -surface portal -export openapi
appkit gen app -dir ./system -target shop -role reader -export openapi
```

- 严格请求解码（`wire.ReadInvocation`）：禁止未知字段、重复键、显式 `null` 与带引号数字（违反返回 422；超限返回 413；鉴权先于读体）。
- `@doc` 首行为摘要、余下为说明，字段 `//` 注释进入 schema 描述（切勿写入密钥）。
- Go ServeMux 特殊模式保留在 `x-appkit-serve-mux`，条件开关保留在 `x-appkit-when` / `x-appkit-unless`。上线前须用 `Routes()` / `SurfaceRoutes(name)` 与真实请求核对装配。
