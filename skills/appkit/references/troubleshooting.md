# AppKit 常见报错与排障速查

## 1. 常见 `appkit check` / `appkit-lint` 报错

| 错误 / 规则 | 根因 | 正确修法 |
|---|---|---|
| `AK002` 手写路由/绑定 | 在业务包或手写代码直接调用 HTTP 路由注册、重设身份或导入受限包 | 路由改写到 `http/*.appkit` 或 `contract/*.appkit` 后执行 `appkit gen app` |
| `AK003` / `AK004` / `AK005` | 缺少 `contract/go.mod`、未在 `.appkit.yml` 的 `adapters`/`packages` 授权导入 | 核对 `.appkit.yml` 精确包路径并重新生成，禁止导入其他域 `internal/` |
| `AK013` CI workflow 引用非法 | 用本地未打标 `(devel)` 的 `appkit` 二进制跑了 `appkit sync` | 安装与 `go.mod` 一致的已发布 CLI：`go install github.com/forgeplex/appkit/cmd/appkit@vX.Y.Z` 后重跑 `appkit sync` |
| `AK015` 缺少用例/测试文件 | 普通操作没有独立的 `usecase_<op>.go` 或 `usecase_<op>_test.go`（或缺少失败断言） | 按操作名补齐专属用例文件与含失败路径断言的测试 |
| `appkit-lint:moneyfloat` | 金额字段或计算使用了 `float32`/`float64` | 改用 `money.Money` 或 `decimal` 字符串 |
| `appkit-lint:timenow` | 生产代码直接调用 `time.Now()` | 通过注入时钟或上下文获取时间 |
| `appkit-lint:nogoroutine` | 生产代码裸启 `go func()` | 改为 `Registry.Worker` / `ManagedService` / `drain.Group`；确需有界并发则加 `//appkit:ignore nogoroutine -- <理由>` |
| `appkit-lint:authheader` | 生产代码直接读 `Authorization` / `X-Tenant-Id` 等敏感头 | 从 `callctx` 读取 `authn` 已验签身份，禁止手解认证头 |
| `appkit-lint:pgtxbypass` / `txparam` / `sqlstatic` | 绕过受管 `*pgtx.Writer` 或拼接动态 SQL | 使用受管事务执行器与 sqlc 静态查询 |

## 2. 生成与启动预检排障

- **生成漂移（`gen app -check` 失败）**：不要手改 `gen/`；改声明后重新运行 `appkit gen app`。
- **操作未挂载 / 404（`operation_unbound` / `operation_suppressed`）**：检查 System `.appkit.yml` 的 `exposure`、目标 `WithoutHTTP` 与 `SelectHTTP`；用 `appkit viz -root . -explain <op> -json` 查看实际绑定。
- **租户校验失败（`verified tenant required`）**：受保护租户入口必须携带已验证租户身份；平台专属操作需显式声明 `@platform`（或 `scope: platform`）。
- **MCP 工具返回 `PERMISSION_DENIED`**：检查调用方主体是否具备该 tool/resource 声明的 `@permission(...)`，不要把工具改成 `@public`。
- **WebSocket Hub 启动失败**：必须使用 `httpserver.NewWebSocketHubWithLimits` 显式配置 `MaxConnections` 及双向帧/字节限流，且 `MaxMessageBytes <= ByteBurst`。
- **出站调用返回 `apperr.CallInterrupted`**：表示取消/超时/EOF/网络中断，远端结果未知，**禁止自动重试**，须通过幂等键或查询接口核实。
