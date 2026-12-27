# Changelog

按版本倒序；每条是其 annotated tag message 的镜像，事实源是 tag，本文件禁手改（发版后跑 `make changelog` 重新生成）。网页版见 [Releases](https://github.com/forgeplex/appkit/releases)。

## v0.27.0（2026-12-27）

AppKit v0.27.0 交付 #498 的共享域检查、受委托 RPC 约束和契约生成器修正。

实质变更：
- 新的受委托 RPC 凭证绑定到生成的操作、指定接收方和请求范围。接收方必须在验签请求路径上启用对应授权，生命周期审计会核验来源租户和目标。不要在未升级的接收方上启用新授权流，也不要用普通服务凭证替代。
- AK022 按外部角色清单和离线模块选版检查模块依赖方向，AK023 检查共享域依赖宿主身份的判断。角色清单须由独立维护者登记；普通单仓检查入口保留。
- V1 内部一元请求支持对非必填 string 使用 `omit: empty`。旧 CLI 不支持该声明；必填和非字符串字段仍不允许使用它。

先安装 v0.27.0 CLI，将运行时锁定到同版，重新生成并检查无漂移。先升级并验证契约提供方，再升级消费者和宿主，最后启用新授权流。回退时同时恢复工具、模块锁和生成物。根模块、lint 和 cache/redis 的正式标签来自同一个提交。

## v0.26.13（2026-12-27）

AppKit v0.26.13 修复域仓库 CI 读取同仓嵌套契约伪版本时的模块解析失败（#496）。

- 受管工作流在原有只读预取步骤中，按根模块锁定的版本补齐同仓 `contract` 模块的版本元数据，避免后续静态分析为核验伪版本再次访问私有仓库。
- 保留根模块和嵌套模块的 `go mod tidy -diff` 校验。未引用同仓契约的根模块无需额外下载，预取失败会使检查失败。

已固定工作流提交的域仓库需升级 AppKit，并使用同版本 CLI 运行 `appkit sync` 更新工作流引用。本次修复不改变运行时 API。

## v0.26.12（2026-12-26）

AppKit v0.26.12 修复七项运行时问题（#451）。

- 本地流处理函数发生 panic 时，`contract.OpenLocal` 结束当前会话并向对端返回 INTERNAL，调用方可以正常关闭流。
- `audit.Batcher` 在写入失败时保留原批次，优先重试并按入队顺序排空。持续失败时队列有界，关停排空失败会返回错误，可对同一实例再次调用 `Flush`。
- 共享缓存加载因发起请求取消或超时而失败时，仍有效的等待者可重新合并加载。单个请求的截止时间继续生效，独立的上游错误仍由等待者共享。
- `page.Parse` 对无法解析的查询串返回 422，避免畸形分页参数被忽略。请对所有查询参数正确编码，包括非分页字段。
- `page.Trim` 在上限为零或负数时返回空页和空游标。
- Inbox 将缺少事件 ID 的错误标记为 Permanent，保留 INVALID_ARGUMENT 错误码，便于消息总线直接转交死信处理器。
- HTTP 访问日志忽略 103 等中间响应，记录首个终态，保留 101 协议切换。

升级说明

主模块、lint 和 cache/redis 相对 v0.26.11 均无公开 API 签名变更。无需数据库迁移或缓存键转换。审计重试仅在内存中保留失败批次。接收端若可能部分写入，应按事件标识去重，调用方应检查关停错误。

## v0.26.11（2026-12-26）

v0.26.11: allow http/inbox components to depend on gen-http/gen-inbox/gen-dto in .go-arch-lint.yml

## v0.26.10（2026-12-26）

Release v0.26.10

Security hardening:
- `httpserver/tenant_host.go`: tighten `parseValidHost` (discovered by `FuzzParseValidHost` on `"%"`) to require strict DNS hostname bytes `[a-z0-9.-]` or bracketed zone-less IPv6 so `HostTenantOrigin.BaseURL()` always parses as a clean URL with no percent-escapes or userinfo.
- `httpserver/typed_stream.go`: enforce `appkit.IdentityExpiryFrom(r.Context())` in `NewTypedWSHandler`, rejecting expired credentials pre-upgrade and closing active WebSocket connections when credentials expire mid-session.
- `lint/authheader/authheader.go`: add `X-Service-Authorization` and `X-Merchant-Id` to `protectedHeaders` to match `identityBoundary` and `authn.HeaderServiceAuthorization`.

Verification & formal testing:
- Add 6 Go fuzz targets across security boundaries (`FuzzParseValidHost`, `FuzzTenantSlugFromHost`, `FuzzDecodeFields`, `FuzzCheckServiceEncoding`, `FuzzIsPublicAddr`, `FuzzParseMigrationTables`) plus `TestGoRuleParseTagRuleRoundTrip` and `TestEnvelopeTamperResistance`.
- Add zero-dependency exhaustive BFS state-machine model checkers in `go test` for `idem` (416 states / 1,363 transitions), `outbox.Relay` (771 states / 2,244 transitions), and `httpserver.WebSocketHub` (138 states / 308 transitions).

## v0.26.9（2026-12-26）

Release v0.26.9

Security hardening:
- `httpserver/tenant_host.go`: strictly validate `Host` header (port `1..65535` via `net.SplitHostPort`, reject `@/?#\`, whitespace, control chars) to prevent Host header injection into `HostTenantOrigin.BaseURL()`.
- `pgpartition/manager.go`: execute child partition creation and `pgtx.TenantPolicySQL` atomically inside one transaction and backfill missing RLS on existing child partitions when `PropagateTenantRLS` is enabled.
- `outbound/client.go`: strip `Authorization`, `Cookie`, and `Proxy-Authorization` in addition to custom auth headers on scheme/host redirect changes.
- `httpserver/typed_stream.go`: reject `tx.HasTx(r.Context())` before WebSocket upgrade.
- `authn/oidc.go`: accept case-insensitive `Bearer ` scheme per RFC 9110 and bound stale JWKS fallback to `max(2*cacheTTL, 15m)`.

Bug fixes:
- `pgpartition/manager.go`: qualify expiration DDL with each child partition's actual schema namespace; reject sharing `Pool` as `LockPool` when `MaxConns == 1`.
- `pgmigrate/pgmigrate.go`: replace `fs.Glob` with `fs.ReadDir` so directory I/O errors are never silently swallowed.
- `idem/idem.go`: default `log` to `slog.Default()` when `nil`.
- `contract/wire` & codegen templates: introduce `wire.NullValue` sentinel to distinguish JSON `null` from literal `"null"` for nullable `*string` fields across HTTP, RPC, and Inbox.
- `internal/gen/contract_compat.go`: compare V2 invocation `doc.payloads` (fields, aliases, omit) and `InvokeMiB`, using `hasRequest()`/`hasResponse()`.
- `internal/gen/contract.go` & templates: resolve custom Go field names consistently across SDK structs, validators, bindings, bridge, and Inbox.
- `internal/gen/struct_dsl.go`: emit array-level `nullable` before `dive`.
- `internal/gen/pagination.go`: clear `Nullable` alongside `Optional` during temporary envelope validation for optional nullable object columns.
- `internal/gen/contract_dsl.go` & `contract_v2.go`: enforce `@invokeMiB` `1..64` in DSL parsing and shared V2 validation.
- `internal/gen/dbmodel.go`: support `RENAME COLUMN`, `ALTER COLUMN TYPE`, `SET/DROP NOT NULL`, `SET/DROP DEFAULT`, and SQL array columns (`[]T`).
- `internal/scaffold/sqlc.go`: include `gen/infra/crud.gen.sql` (when containing queries) in SQLC rebuild and drift checks while preserving pristine offline domain checks.
- `lint/decjson/decjson.go`: use `strconv.Unquote` and `name != "-"` so `json:"-,"` and interpreted string tags are classified accurately.

## v0.26.8-rc.3（2026-12-25）

Prerelease v0.26.8-rc.3

- Remove unused `appkit plan`, `appkit apply`, `appkit fix`, and `appkit tenant-exempts` CLI commands (0 references across all downstream forgeplex repositories).
- Remove unused `internal/agentplan` and `internal/upgrade` packages (~1,550 non-test lines + tests).
- Remove unused legacy v1 standalone `appkit gen events`, `appkit gen errors`, and `appkit gen wrap` subcommands and their standalone entrypoints/AST scanner code (`Events`, `Errors`, `Wrap`, `RenderEventsSource`, `RenderErrorsSource`, `RenderWrapSources`), while preserving internal `contract.yaml` / `gen contract` generation.
- Keep `internal/viz` (including human-facing Web workbench) and `appkit add` intact.
- Update scaffold templates (`Makefile.tmpl`, `AGENTS.md.tmpl`), docs (`README.md`, `docs/DESIGN.md`, `docs/agent/`), `skills/appkit/SKILL.md`, and tests accordingly.

## v0.26.8-rc.2（2026-12-25）

Prerelease v0.26.8-rc.2

- Add zero-third-party-dep runtime helpers in `security.go`: `CheckUserScope`, `CheckPlatformScope`, `CheckCommandScope`, `ValidateTenantOwner`, and `RunGuardedWrite`.
- Add `wire.ValidatePageBounds` in `contract/wire/struct_validate.go`.
- Slim `internal/assembly/templates/operation.tmpl` (318 → 260 lines): remove per-operation `check<Op>Actor` boilerplate in favor of `appkit.RequireVerifiedTenant`, replace inline scope checks, owner validation, pagination checks, and guarded-write mutex blocks with 1-line helper calls, and prune `sync`, `unicode/utf8`, and `strconv` imports from generated operation files.

- Split monolithic `internal/viz/scanner.go` (2,995 lines) into 5 cohesive files (`scanner.go`, `scan_repo.go`, `scan_ast.go`, `scan_wiring.go`, `scan_schema.go`, each 441–700 lines).
- Replace custom `slicesContains` helper with standard library `slices.Contains`.

- Update `scripts/release-tags.sh` to accept SemVer prerelease tags (`vX.Y.Z-rc.N`).

## v0.26.8-rc.1（2026-12-25）

Prerelease v0.26.8-rc.1 (baseline before operation.tmpl and internal/viz slimming)

## v0.26.8（2026-12-25）

Release v0.26.8

- Add zero-third-party-dep runtime helpers in `security.go` (`CheckUserScope`, `CheckPlatformScope`, `CheckCommandScope`, `ValidateTenantOwner`, `RunGuardedWrite`) and `contract/wire` (`ValidatePageBounds`).
- Slim `internal/assembly/templates/operation.tmpl` (318 → 260 lines): replace per-operation `check<Op>Actor` with `appkit.RequireVerifiedTenant`, collapse inline scope/owner/page/guarded-write boilerplate into 1-line runtime calls, and drop `sync`, `unicode/utf8`, `strconv` imports from generated operations.

- Remove zero-usage legacy CLI commands (`appkit plan`, `appkit apply`, `appkit fix`, `appkit tenant-exempts`, and v1 standalone `appkit gen events|errors|wrap`) plus unused `internal/agentplan` and `internal/upgrade` packages (net -4,882 lines).
- Preserve `internal/viz` (including human-facing Web workbench, wiring its sync/new endpoints directly to `appkit sync` / `appkit new`) and split monolithic `internal/viz/scanner.go` (2,995 lines) into 5 cohesive files (`scanner.go`, `scan_repo.go`, `scan_ast.go`, `scan_wiring.go`, `scan_schema.go`).
- Support SemVer prerelease tags (`vX.Y.Z-rc.N`) in `scripts/release-tags.sh`.

## v0.26.7（2026-12-25）

Release v0.26.7

- Filter `tools/list`, `resources/list`, and `resources/templates/list` responses in `httpserver.NewMCPHandler` by each item's `Authorize(ctx)` check so unauthorized tools and resources are not leaked to callers (preserving empty JSON arrays `[]` rather than `null`).
- Add standard MCP `ping` JSON-RPC method returning `{}`.

- Explicitly set `conn.SetReadLimit(wire.FieldLimit)` in `httpserver.NewTypedWSHandler`.
- Protect `send` in `NewTypedWSHandler` with a mutex and bounded 10s write timeout to prevent concurrent frame-write races and stalled writes.
- Explicitly write `http.StatusOK` before flushing headers in `httpserver.NewTypedSSEHandler`.

- Remove unused dead code `Operation.CopyInput` and `copyShape` from `internal/gen/shape.go` (superseded by `wire.Clone` in v0.26.5).

## v0.26.6（2026-12-25）

Release v0.26.6

- Reorganize and slim framework documentation (~63% reduction) into distinct Human quick-read guides (`README.md`, `docs/GUIDE.md`, `docs/APPLICATIONS.md`, `docs/DESIGN.md`, `docs/DSL.md`, `docs/SYSTEM.md`) and structured AI Agent progressive-loading specs (`docs/agent/INDEX.md`, `docs/agent/APPLICATIONS.md`, `docs/agent/HTTP_AND_PROTOCOLS.md`, `docs/agent/WORKFLOW.md`).
- Consolidate 14 fragmented reference documents into `docs/reference/{SECURITY,OPERATIONS,EVENTS_AND_CONTRACTS}.md` and move maintainer governance docs into `docs/internal/`.
- Update `docs/DSL.md` with verified `v0.26.5` MCP per-tool/per-resource authorization syntax and add `TestMCPDocumentationExample` parser verification.
- Update scaffold template (`internal/scaffold/templates/domain/README.md.tmpl`), code comments, and doc-checking tests to the new paths with zero broken markdown links.

- Add `skills/appkit/` (`SKILL.md`, `references/dsl-cheatsheet.md`, `references/troubleshooting.md`) for downstream AppKit v2 repositories, wired into `TestGuideCommandReferences` static command verification.

## v0.26.5（2026-12-25）

Release v0.26.5

- Add `appkit.RequireVerifiedTenant(ctx)` to replace repetitive inline tenant-check boilerplate in generated HTTP handlers.
- Add generic deep-copy `wire.Clone[T](v T) T` to replace expanded `CopyInput` struct/slice/map clone boilerplate in generated HTTP and operation files.
- Add `httpserver.WriteOutput`, `httpserver.CheckNoReplayOrQuery`, and `httpserver.CaptureBody` to replace inline response projection, replay/query validation, and confirmation body-teeing blocks in `internal/assembly/templates/http.tmpl`.
- Slim `internal/assembly/templates/http.tmpl` and `internal/assembly/templates/operation.tmpl` to delegate to these runtime helpers.

- Add `Authorize func(ctx context.Context) error` to `httpserver.MCPTool` and `httpserver.MCPResource`, plus `MCPTool.WithAuthorize(...)`.
- Enforce per-tool authorization before `tool.Call` (returning MCP tool error `isError: true` with `PERMISSION_DENIED`) and per-resource authorization before `res.Read` (returning JSON-RPC `-32003` with `PERMISSION_DENIED`).
- Allow a single `/mcp` endpoint in DSL (`internal/gen`) to host tools/resources with distinct `@permission(...)` / `@authenticated` annotations: the HTTP route mounts with `MountAuthenticated` when permissions differ, and each generated tool/resource enforces its own `(appkit.PermissionDecl{Code: ...}).Authorize(ctx)` check.

## v0.26.4（2026-12-25）

修复 MCP 协议细节、WebSocket 严格解码、DistinctFrom 空指针校验，并闭环租户表 CRUD 与 Repo 生成

主要变更：
1. contract/wire：修复 ValidateStruct 在 DistinctFrom 指向可选 nil 指针字段时的误判。
2. httpserver/mcp：确保 tools/list、resources/list、resources/templates/list 始终输出 JSON 数组 []（不再输出 null）；按 MCP 2025-03-26 规范拆分静态资源（resources/list）与带变量 URI 模板（resources/templates/list）。
3. httpserver/typed_stream：NewTypedWSHandler 接入 wire.DecodeFields 严格白名单解码，拒绝未知字段、重复键与非法 null，与 HTTP/MCP 契约保持一致。
4. internal/gen/dbmodel：支持租户复合主键 PRIMARY KEY (tenant_id, id) 生成 AutoGet<Entity>ByID / AutoCreate<Entity> / AutoDelete<Entity> SQL；将 gen/infra/deps.gen.go 从占位字段升级为强类型 <Entity>Repo 接口与干净的 Deps / TxScope。

## v0.26.3（2026-12-25）

修复 v0.26.2 下游批量升级暴露的 3 个边界问题

主要变更：
1. 放行手写专有协议目录（internal/assembly/roles.go）：sourceRoles 同时允许 internal/http/ 与 internal/inbox/ 中的手写专有协议及消费适配文件，与 gen/http/ 和 gen/inbox/ 生成目录解耦。
2. 支持 PostgreSQL 分区表迁移解析（internal/gen/dbmodel.go）：跳过 CREATE TABLE ... PARTITION OF ... 分区子表，并通过括号配对解析带 PARTITION BY / WITH / TABLESPACE 后缀的分区父表。
3. 桥接复合字段 DTO 与契约类型（contract/wire + operation_bridge.tmpl）：新增 wire.Convert[T]，在 operationService 桥接带 validate tag 的 gen/dto 与仅带 json tag 的 contract/api 匿名复合字段时自动转换，消除编译期类型不匹配。

升级指引：
1. 同步升级主模块、lint（lint/v0.26.3）、cache/redis（cache/redis/v0.26.3）及 CLI / CI 引用到 v0.26.3。
2. 运行 appkit sync、appkit gen app、appkit gen app -check 与 go test ./... 验证。

## v0.26.2（2026-12-25）

gen/ 物理隔离、运行时 struct tag 校验、MCP/类型化流 DSL 与自动派生 model/infra

实质变更：
本版重构受管域的代码生成目录布局与校验方式，并扩展 .appkit 语法以统一对外边界（HTTP / SSE / WebSocket / MCP）。

主要变更：
1. 运行时 struct tag 校验（contract/wire）
   - 新增 wire.ParseTagRule、wire.ValidateStruct、wire.ValidateOutput，按 reflect.Type 缓存字段规则。
   - 生成的操作 DTO 与适配器结构体保留 json / validate / sensitive struct tag，取代每个操作几十行平铺的 wire.Rule 校验代码。
2. MCP 运行时与类型化流式入口（httpserver + internal/gen）
   - 新增 httpserver.NewMCPHandler、httpserver.NewTypedMCPTool、httpserver.NewTypedSSEHandler、httpserver.NewTypedWSHandler。
   - .appkit syntax = "v2" 新增 @server(protocol: "mcp")、@mcp(tool / resource) 以及带类型的 returns (sse EventType) / returns (websocket MsgType)。
3. gen/ 目录物理隔离与单文件合并（破坏性变更）
   - 域操作 DTO 收口至 gen/dto/dto.gen.go；HTTP 适配器收口至 gen/http/handler.gen.go 与 gen/http/ops.gen.go；Inbox 收口至 gen/inbox/ops.gen.go。
   - 域内部几十个 internal/<domain>/op_*.gen.go 合并为单文件 internal/<domain>/ops.gen.go（通过类型别名复用 gen/dto）。
   - 同步更新 internal/archcheck、ruleset（.go-arch-lint.yml / .golangci.yml）与 internal/scaffold。
4. 从 db/migrations/*.sql 自动派生 gen/model 与 gen/infra
   - 新增 internal/gen/dbmodel.go，启用 PostgreSQL 的域自动生成 gen/model/model.gen.go（实体与插入参数）、gen/infra/crud.gen.sql（单表基础 CRUD）与 gen/infra/deps.gen.go（事务/依赖容器）。

升级指引：
1. 同步升级主模块、lint（lint/v0.26.2）、cache/redis（cache/redis/v0.26.2）及 CLI / CI 引用到 v0.26.2。
2. 运行 appkit sync 更新 .go-arch-lint.yml / .golangci.yml，再运行 appkit gen app 将生成物切换至 gen/ 目录并回收旧的 internal/http/op_*.gen.go、internal/inbox/op_*.gen.go 与 internal/<domain>/op_*.gen.go。
3. 将手写测试或装配代码中引用 <module>/internal/http 的受管导入切换为 <module>/gen/http（如有 inbox 则切换为 <module>/gen/inbox）。
4. 运行 GOWORK=off go mod tidy、appkit gen app -check、appkit check 与 go test ./... 验证。

## v0.26.1（2026-12-25）

升级 .appkit 类型系统、显式响应边界与 contract.appkit，移除废弃 http.contract 链路

本版完善 .appkit 声明表达力、消除非 JSON 路由的误报告警、支持发布型契约包使用 .appkit，并清理零使用的旧版链路与解析器。

主要变更：
1. .appkit 类型系统与 Wire Codec 升级
   - 支持原生 Go 标量 int、int64、float64、bool，支持显式 json tag（camelCase / PascalCase / snake_case），放开嵌套可选复合结构，新增 validate:"allow_empty" 与 validate:"nullable"，支持有界 json.RawMessage（强制 validate:"max_bytes=..."）。
   - 支持顶层 typed []T 数组响应（returns ([]T) / returns (json []T)）及同状态码联合分支 |（OpenAPI 3.1 导出 oneOf）；生成适配器保留局部具名结构体类型，不再退化为匿名 struct。
   - 保留存量 string 字段上的 validate:"decimal" 与 validate:"integer" 兼容，避免对存量金额与整数字符串契约造成破坏性变更。
2. 显式原生响应边界与 viz 路由检查
   - 新增 returns (binary) / returns (binary "mime") / returns (media "mime")、returns (redirect)、returns (passthrough)，与 sse / websocket 并列。
   - 生成的 CheckHTTPResponse 按声明校验媒体类型与 3xx Location 头，OpenAPI 导出 x-appkit-boundary，appkit viz -lint-routes 不再对显式边界误报 route-doc-untyped-response。
3. gen contract 与 gen app 原生支持 .appkit
   - 支持 contract/<pkg>/contract.appkit（v1 与 v2 streaming），通过 appkit gen contract、appkit gen app、appkit contract-check 及双向兼容检查，与 contract.yaml 生成逐字节一致的契约包代码与 OpenAPI。
4. 架构减法与不兼容清理（相对 v0.26.0）
   - 移除零使用的 http.default.contract / session 绑定链、-export go / -domain 导出以及旧版 YAML / syntax = "v1" .appkit 解析器。
   - 根模块公开 API 移除 5 个废弃符号：(*Registry).MountContractOperation、ActionChain、ContractRoute、ExposeContractRoutes、httpserver.ActionMiddleware；lint 与 cache/redis 两个嵌套模块无不兼容 API 变更。

升级指引：
1. 同步升级主模块、lint（lint/v0.26.1）、cache/redis（cache/redis/v0.26.1）及 CLI / CI 引用到 v0.26.1。
2. 如项目曾引用已移除的 http.default.contract 或 session，改用 applications.<程序>.http.<入口>.services 引用 adapter 服务，域操作使用 exposure。
3. 运行 appkit sync、appkit gen app、appkit gen app -check 与 appkit check；原有使用匿名内联结构体的适配器生成文件会自动收敛为具名结构体，直接重新生成并复核单测即可。
4. 可按需为非 JSON 路由补充 returns (binary / media / redirect / passthrough)，为 camelCase/PascalCase/数值字段补充原生类型，并将 contract/<pkg>/contract.yaml 迁移为 contract.appkit。

## v0.26.0（2026-12-24）

用一份 applications 声明装配程序、HTTP 入口和后台任务

实质变更：
System 的根目录只保留一份 .appkit.yml。每个独立启动的程序在 applications 下声明一次。入口引用已有的本地服务或域协议，同一服务可被多个程序、多个入口复用。在同一个程序中同时启用多个入口时，处理器只构造一次。先按模块顺序，再按入口内同一模块的服务顺序注册。每个入口独立执行访问检查。后台任务复用模块已有的 Worker 和消费者。

本版改变了 System 清单、HTTP DSL 中的分组中间件写法和生成绑定。旧声明须在升级时一起修改。三个 Go 模块的公开 API 比对没有删除项。根包新增 ApplicationTasks、HTTPBinding、DeclareHTTP、HTTPSelection、SelectHTTP 和 Registry.HTTPEntries。业务程序通过生成绑定使用声明，只在需要按运行配置缩小范围时传入 SelectHTTP。

路由检查会在域的路由注册和响应检查代码都与当前生成结果一致时，读取协议中声明的响应状态码、字段和响应头。生成代码过期时，先运行 appkit gen app -check 核对差异。多状态响应中分别展示数组和单条记录。已核对响应声明的内部协议不再沿用按路径猜测的 RPC 包。静态声明仍需要实际请求验证。

从 v0.25.12 升级

1. 先用旧版保存 `appkit gen app -inspect-migration` 结果、各角色的启动结果、路由、权限和实际请求。新旧清单须分别用对应版本盘点后对照。新版 `-compare` 不能直接读取带 `targets` 的旧基线。所有 `.appkit.yml`，包括 Domain 清单，都须把 YAML 别名和合并键展开为显式字段。
2. 同步升级根模块、使用到的 lint 和 cache/redis、CLI 与 CI 引用。把 `targets` 中的程序名改成 `applications` 下的键，保留原 `mode`，省略时默认为 `postgres`。将 `handlers` 的服务包移到 `http.<入口>.services`。本地服务的模块名与目录末段不同时显式填写 `module`。仅用 `@expose` 引用域协议的服务省略 `module`。原 `http: ops` 改为 `http.default.contract: ops`，保留 `session` 和原授权范围。
3. **先区分默认监听和同名具名监听。** 只有原先入口名为空时才写 `http.default`。旧清单若曾用 `surface: default` 表示独立监听，必须先改成一个未使用的名字，例如 `office`，在清单中写成 `http.office`，同步调整 `appkit.Surface`、运行配置、入口选择与测试。保持原地址、端口和访问限制，验证主监听没有新增这些路由。直接写成 `http.default` 会将接口移到主监听。
4. 只有 `postgres` 模式支持 `tasks` 和 `commandFlags`。原 `tasks: true` 改为 `commandFlags: true` 以保留命令参数。原 `tasks: false` 直接删去该字段。两种情况均省略新 `tasks` 即可保留已选模块的 Worker 和消费者。若要明确筛选后台任务，使用“模块名.任务名”列表。`tasks: []` 会关闭这两类任务，生命周期回调和框架投递仍会运行。纯后台程序须核对探针和 pprof，省去业务 HTTP 服务不会自动关闭默认监听。
5. 将 `@server` 内的 `middleware` 字段改为写在 `@server(...)` 与 `service` 之间的 `@middleware(...)`。操作级检查仍写在方法前。原清单中的业务检查按原顺序移到 HTTP DSL 的分组或操作上。在匹配路由前保护整个入口的限制使用 `requestGuard`，绑定守卫后验证公开路径及未匹配路径。守卫只能追加限制。默认入口、使用 `SurfaceOperations` 或声明了 `@expose` 的入口继承这层保护。`exposurePresets` 引用的程序若有守卫，主程序也须提供守卫。
6. 按项目需要运行 `appkit sync` 和 `appkit gen app`。同步更新生成绑定的调用点，测试优先通过生成的程序入口启动。自行注入依赖时同时保留 `Modules` 与 `AppOptions`。运行 `appkit gen app -check` 和 `appkit check`。检查工具只给出诊断和修改提示，不会重写业务源码或 DSL。
7. 同步核对边界与 OpenAPI。原先读取 `x-appkit-middleware-if-surface-operations` 的工具改读 `x-appkit-request-guard` 和 `x-appkit-request-guard-if-surface-operations`，分别检查固定和有条件的入口保护。`x-appkit-middleware` 只列出 DSL 的分组和操作检查。可视化清单中带适配器的具名入口路由 ID 新增入口名，依赖旧 ID 的索引须重新生成。
8. 省略 `SelectHTTP` 时按清单启用，`SelectHTTP()` 选择零个服务。`HTTPSelection.Entry` 用空字符串表示默认入口。省略 `Services` 会选择该入口已启用模块的服务，显式传入非 nil 的空列表会报错。只能选择已声明且可用的组合。已筛去的域协议不会恢复为隐式路由。选择服务不会关闭其他域的隐式路由、已授权操作和默认监听。空的具名入口沿用原有的监听启动条件。逐项验证单入口、多入口、部分服务、冲突与无权限请求。回退时一起恢复依赖、清单、DSL、调用点及生成物。

示例及检查步骤见 docs/SYSTEM.md、docs/APPLICATIONS.md、docs/DSL.md、docs/HTTP_RESPONSES.md 和 docs/MIGRATION_INSPECTION.md。

## v0.25.12（2026-12-24）

统一 System HTTP 装配、响应契约和 OpenAPI，移除源码与 DSL 自动迁移工具

System 在目标的 handlers 中选择适配包、模块和监听面。生成器通过现有 Module 与 Registry 解析 NewHandler 的依赖，在启用模块中按声明顺序注册。@server 的 when 控制整组接口。@expose 复用域提供的协议。业务方通过既有 @middleware 传递请求级业务值、设置受限响应头、提前拒绝或观察完成状态。身份、租户、权限和分发仍由框架控制。

HTTP DSL 的 returns 支持多状态、响应头、顶层 JSON、原生对象与数组、空响应、SSE 和 WebSocket。普通 returns (T) 仍默认返回 200 和 data 包装。用生成的 CheckHTTPResponse 在测试中检查实际响应。流式响应只检查状态与头，升级连接只检查握手，消息内容仍需用真实客户端验证。运行 appkit gen app -target NAME -export openapi 导出 OpenAPI 3.1。独立域省略 -target，具名监听面用 -surface。未声明的原生响应不会推断为完整模型。

升级注意事项

- 已删除 gen app 的 -migrate、-migrate-http、-migrate-syntax 和 -apply 及相关预览和改写功能。先用 appkit check -json、appkit gen app -check -report json 和只读的 -inspect-migration 盘点，再在独立分支修改声明。数据库迁移照常使用。
- 将手写挂载和仅转交注册的包装函数改为目标声明与 NewHandler，按需用 @middleware 实现业务检查。嵌入目标在创建应用时使用生成的 newHTTPApp。认证方案需要读取原始处理器具体类型时，不要先通过操作级中间件包装该对象。即使配置未启用某个域，显式指定的监听面也须和域协议一致。
- V2 HTTP 与 RPC 统一使用严格的请求解码。客户端须按字段名大小写传值，省略无值的可选项，数字传 JSON 数值。未知字段、显式 null 和数字字符串会被拒绝。重新生成 V2 文档并核对双向调用使用的 WebSocket 方法和子协议。
- 同步更新使用中的根模块、lint、cache/redis、CLI 和 CI 引用。适用的项目先运行 appkit sync，再运行 appkit gen app、appkit gen app -check 和 appkit check。分别验证权限、启用条件、注册顺序和实际响应。回退时同步恢复依赖、声明、业务代码和生成物。

详见 docs/APPLICATIONS.md、docs/DSL.md、docs/HTTP_RESPONSES.md 和 docs/MIGRATION_INSPECTION.md。

## v0.25.11（2026-12-24）

System 复用已发布的域 HTTP 协议并声明本地接口

宿主在 http/*.appkit 中使用 @expose 选择已装配域的公开或签名协议。沿用域的处理器、路径和访问策略，避免重复转发和认证。按固定的域根模块检查完整协议组，在启动时复核实际监听面与登记信息。普通域操作继续通过原有的 @handler 和目标策略绑定。

System 自有接口在获准的 transport 包内使用本地 @handler。带类型的方法复用字段绑定、校验和响应处理。已有流式、升级连接与特殊报文可以保留原始 HTTP 处理器。宿主仍负责业务和授权判断。使用中间件时，挂载前会检查所有具名回调，宿主应传回挂载错误。公开 Go API 新增 ProtocolRoute 与 ExposeProtocols。

升级时同步固定使用中的 AppKit 模块、CLI 和 lint 工具版本。在可信工作副本中运行 appkit gen app -dir . -migrate-http，核对 HTTP、SourceReaders 和 Changes，再用同一命令追加 -apply 及本次 Digest。两步使用相同的构建标签。动态注册和协议引用建议需要核对业务条件、监听面及生命周期。工具不会代为更新依赖。

运行 appkit gen app -fmt -check、appkit gen app -check、appkit check 和项目测试，逐目标核验实际路由、权限及响应。回退时一并恢复源文件、声明、生成物和依赖。示例与迁移说明见 docs/DSL.md 和 docs/APPLICATIONS.md。

## v0.25.10（2026-12-22）

域内服务声明可直接迁移到 .appkit

已有根 contract/contract.yaml 的域可以继续使用原来的 exposure、协议、租户边界和权限。域接口与 service 路由共用现有的类型、字段绑定、操作验证及生成流程。宿主挂载与授权策略保持原样。迁移不要求切换宿主，不改 SQL 或业务代码。

升级时同步固定使用中的 AppKit 模块和工具版本。先恢复生成基线，运行 appkit gen app -dir . -migrate-syntax，检查 Changes 后使用同一命令追加 -apply 和本次 Digest。成功后只保留新的根声明。子包契约、项目清单和独立协议实现保留。原声明中的注释移到文件头。旧版 .appkit 的升级步骤见 v0.25.9 和 docs/DSL.md。

无法等价表达操作、权限、协议、事件、错误或 SDK，生成文件发生变化或输入已过期时，迁移会停止。运行 appkit gen app -fmt -check、appkit gen app -check、appkit check 和项目测试复核。回退时一起恢复旧声明、工具和依赖版本。本次未变更公开 Go API。

## v0.25.9（2026-12-22）

领域接口、共享类型与 HTTP 操作级中间件

实质变更：.appkit 源文件使用 syntax = "v2"。领域用 Go 风格的结构体、字段标签和 Service 接口表达输入、输出与执行约束。同域文件共享声明，跨包可使用 import。跨仓导入按项目清单逐包授权，使用 go.mod、go.sum 和本地模块归档核验，生成的依赖引用在 go mod tidy 后保留。

宿主通过 @server、service 和 @handler 选择路径与操作。可在目标、服务分组与单个操作上按顺序挂载业务方提供的准入回调。框架检查装配和执行顺序，身份验证策略与对象授权由应用负责。可推导同名字段，可信身份来源需要明确绑定，推导开关纳入边界复核。解释、Go 客户端与 OpenAPI 导出使用同一契约。修正分页响应导出及租户 inbox 生成。

迁移指引
1. 升级工具和项目依赖后，分别在域与宿主执行 appkit gen app -migrate-syntax 预览旧 YAML 格式的 .appkit 和 v1 源文件。常规生成只读取 v2。核对 Changes 后，用 appkit gen app -migrate-syntax -apply '<Digest>' 应用当前计划，再执行 appkit gen app 和 appkit gen app -check。
2. 迁移保留现有显式字段来源。单独审查自动推导、中间件与权限变化。项目清单 .appkit.yml 和已有 contract.yaml 沿用各自格式。独立契约切换需按 docs/APPLICATIONS.md 核验域和宿主，不能用语法迁移代替。详见 docs/DSL.md。
3. 对照 v0.25.8，主模块、lint 和 cache/redis 未检测到不兼容的公开 Go API 变更。回退时同步恢复源文件、生成物和工具版本。

## v0.25.8（2026-12-22）

升级 AppKit 时，可以在同一份可审查的计划里更新依赖、校验和与受管规则。升级前后能够区分已有契约差异、本次新增问题和无法继续核验的内容，减少逐版维护替换脚本和手工比对报告的工作。

- 用目标正式版 CLI 执行 `appkit plan upgrade -dir . -to v0.25.8`，审查计划和复核提示后用现有 `appkit apply` 应用。默认包含直属契约，其他模块用可重复的 `-module-dir` 指定。三个 AppKit 模块必须来自同一提交。手写测试和定制工作流中的固定版本或特定 PR 条件只提示复核。
- 用 `appkit doctor -modules -target v0.25.8` 核对本机实际选版。选版未知、替换或与目标不一致时返回 3。未指定目标时保留原有诊断方式。
- `appkit viz -upgrade` 支持独立契约根、目标声明和基线比较。用同一版 CLI 对固定的旧提交重新生成基线，再用 `-baseline` 和 `-strict-new` 检查新增问题与证据丢失。旧报告缺少必要的源码摘要时需重扫。原有 `-strict` 仍检查全部问题。
- 受管域 CI 在 Go 模块代理传输中断时，对发生故障的 `go mod tidy -diff` 最多重试两次。真实文件差异、权限错误、校验和冲突和混合错误直接报告失败。

本次不改变运行时公开 Go API。升级操作与核验范围见 docs/AGENT_WORKFLOW.md 和 docs/UPGRADE_PLAN.md。

## v0.25.7（2026-12-22）

只读检查已有 SQLite 文件时，应用可以在执行迁移前识别旧数据。这样，版本回退和启动探测不会提前改动数据库，也能识别只允许读取的文件。

- `localstore.OpenSQLiteReadOnly(ctx, path, src)` 接收文件路径和迁移目录。它以只读方式建立连接，不创建数据库、不建迁移表、不执行待应用的迁移。
- 文件中已有迁移记录时，逐项核对版本、文件名和校验和。旧文件没有迁移表时，由应用确认所需的表和记录是否存在。
- 仍可读取 WAL 中已提交的数据。使用 WAL 时需要满足 SQLite 对共享内存和辅助文件的访问条件。

升级与回退

需要探测或回退的应用可选用新入口。正常启动仍使用 `localstore.Open` 迁移和写入。现有调用无需修改。回退框架版本前，请先移除对新增入口的依赖，并同步恢复模块版本与校验和。

## v0.25.6（2026-12-21）

升级前可以逐个核对宿主将开放哪些入口、跨版本请求会在哪个方向失败，以及哪些契约和消费方需要一起验证。

- `appkit gen app -inspect-migration` 列出各目标的静态入口、身份来源、权限、确认要求和报文形状。用 `-compare` 对照候选。历史域同时保留旧 HTTP 声明与过渡契约时，只有指定替换版本后才能读取旧侧入口，过渡契约只记录摘要供复核。
- `appkit.InspectOperations` 在一次注册中检查所选操作、实际挂载、依赖和确认器。核对报告中的预期入口并检查 `HasFailures()`，再独立验证资源、监听和实际授权。
- `appkit contract-check -directions` 分别报告旧客户端访问新服务和新客户端访问旧服务的静态风险。`apptest.CheckRPCMatrix` 使用两套编译后的客户端和 HTTP 处理器，核对 HTTPS 状态、解码结果及业务调用次数。
- `appkit viz -upgrade` 按显式输入列出模块依赖顺序，使用调用方固定的离线归档对照契约包，区分生成标记、接口方法和其他 Go 源码变化。`-strict` 对需要复核的结果返回 3。

升级与回退

保持原命令、声明和启动参数即可延续现有行为。所有新增检查均按需使用。先在测试环境对照新旧版本，按目标核验实际模块版本和业务行为。回退前移除新增的检查参数和测试辅助调用，恢复匹配的模块版本及校验和。操作示例与适用范围见 docs/APPLICATIONS.md。

## v0.25.5（2026-12-21）

在保留已有项目默认行为的前提下，让调用方能收窄服务依赖，让 CI 能核对业务错误码和必需的事件订阅。

- 在 `packages[].consumes[].methods` 选择一元方法，生成器按固定契约归档提供窄接口和适配器。沿用原有进程内和远程调用守卫。独立边界报告显示新增、收窄、换实例和恢复全服务等变化。
- 域可选择 `errorCodes: strict` 或 `errorCodes: baseline`。使用 `appkit check -preview-error-baseline` 预览存量，审阅后保存。默认继续提示，缺少目录和无法解析的值仍单列为未核验。
- `appkit viz -events` 按宿主目标展示声明、发布及订阅证据。可通过 `-event-policy` 核对必需的订阅、固定版本及 JSON 解码兼容性。静态结果不证明实际投递和业务终态。

直接从 v0.25.3 或更早的 v0.25.x 升级可同时获得 v0.25.4 的任务和投递诊断。未启用新配置的项目无需补录声明。采用前先升级工具和模块，按 docs/CONSUMER_METHODS.md、docs/APPLICATIONS.md 和 docs/EVENT_POLICY.md 准备受信契约缓存及审批输入。回退前先撤回新配置并恢复匹配的生成物和契约版本。

## v0.25.4（2026-12-21）

让值班人员能区分任务已经派发、外部结果待查证和数据库已经保存，并定位事件重投的原因。

- `job.Policy.Inspect` 只读解释下一步动作、到期时间和人工恢复条件。它不执行回调、不写指标，实际派发仍须先通过修订号检查。存储实现可用 `job.ErrRevisionConflict` 标明修订冲突。
- `appkit.job.execution` 分别记录同步首发、后台查证和结果保存。`appkit.outbox.relay.events` 区分总线调用、数据库标记、重试、死信、释放和租约丢失。原指标含义保持不变。
- 增加受管任务中断与同版本竞争验收，验证 Inbox 已提交但发布标记尚未写入时的接管和重投。排障步骤见 docs/JOB_DIAGNOSTICS.md 和 docs/RELAY_DIAGNOSTICS.md。

升级无需修改任务表、事件表或业务声明。投递仍为至少一次，消息确认不能单独证明业务完成。外部终态和人工恢复仍由领域核实。

## v0.25.3（2026-12-21）

增加四项只读诊断，帮助开发者在修改生成文件或启动服务之前分清声明差异、版本来源和运行依赖缺口。

- `appkit check -json` 用 AK021 对照手写 `apperr.New` 的常量错误码、HTTP 状态和本域错误目录。未登记与状态不一致会给出建议，缺少目录、动态值或无法解析的引用单列为未核验。默认退出码不变。
- `appkit gen app -check -report text` 或 `-report json` 汇总缺失、过期、退役和冲突的生成物，给出相对路径、声明来源和处理建议。检查不完整时保留可判断的差异。请先核对归属，再执行受管生成。
- `appkit doctor -modules -json` 利用本机模块缓存，分别解释根模块和契约在独立构建与工作区中的版本选择、替换和工具来源。缓存不全会报告未知，不自动更新项目依赖。
- `appkit.InspectDependencies` 在独立注册表检查选中目标的具名绑定、缺失服务、循环路径和运行条件。检查不执行服务构造、迁移或网络探测。绑定存在时仍需运行时验证。

旧 YAML 和新领域声明均可使用。使用嵌入式 RPC 且共享 `RPCMux` 的宿主，请先同步升级生成工具和运行依赖，执行 `appkit gen app` 更新装配，再使用依赖检查。手写模块的 Register 应只声明资源，可通过 `Registry.InspectingDependencies` 跳过对宿主外部对象的写入。

## v0.25.2（2026-12-21）

分离领域契约与实例 HTTP 入口，让多个实例复用同一份业务实现，并各自限制开放的操作和字段。

- 领域可在 `contract/*.appkit` 声明具名输入输出、查询、命令及精确权限。宿主在 `http/*.appkit` 选择路由和字段来源，在 `.appkit.yml` 绑定会话策略、提供方与权限上限。未选操作不挂载。已有项目继续使用原声明和命令。
- 新声明沿用受管的事务、确认和幂等路径。领域查询在取数前执行对象授权，写入在回放前和事务内复核。使用固定响应类型区分基础资料与管理详情。可信身份来自服务端核验后的会话。
- `gen app -fmt -check` 检查格式，`viz -explain` 按目标解释声明和运行时检查。单域、非分页的显式用户会话目标可用 `gen app -export go` 或 `-export openapi` 导出选定的 HTTP 契约。Go 产物提供请求构造和响应类型，调用方负责传输与会话。

升级时先在隔离副本使用 `gen app -migrate` 预览。核对旧查询确已执行对象授权，确保授权方法可重复调用且无业务副作用。按摘要应用并分别固定域与宿主依赖。禁止两套声明并存。工具不修改数据库、部署或依赖版本。

本版宿主迁移限于可等价核对的单域显式用户会话目标。组合查询、多域入口、预设、签名 API、部分已迁移的宿主和身份来源变更需另行评审。外部 SSO 映射、代办审计、对象转移、列表与缓存隔离、RPC 和事件委托仍需按业务验收。

相对 v0.25.1，根模块兼容新增 ContractRoute、ExposeContractRoutes 和 Registry.MountContractOperation，lint 与 cache/redis 无公开 API 差异。示例和迁移步骤见 docs/APPLICATIONS.md。

## v0.25.1（2026-12-21）

AppKit v0.25.1 为嵌入式宿主新增可选的角色装配、单向流代理、停机排空和 PostgreSQL 配置入口。单进程、双角色进程与离线迁移可以共用一份模块清单，减少手写装配时漏掉模块或绑定的风险。

- 在 embedded 系统的 .appkit.yml 中声明 deployment，运行 appkit gen app 生成两个互联角色和全量 all 的装配。特殊接口与自定义超时可通过强类型工厂提供。宿主负责身份、委托、共享总线、迁移时机和监听入口。
- 重新生成含 server_stream 的 V2 契约后，可使用 ServerStreamServiceV2 和 NewServerStreamClientV2。代理要求 HTTPS、服务凭证与流预算，逐次透传游标，按顺序转发并返回发送错误，不自动重试。混合契约的双向流仍需单独实现。
- drain.Group 可分别登记被动订阅和在途工作。BeginDrain 拒绝新工作并取消订阅，Drain 等待释放，超时后取消剩余工作。通过 App.Start 启动的宿主仍需自行接收信号，先排空 HTTP，再关闭模块和自有资源。
- bootstrap.NewCoreWithDatabase 接受宿主已解析的 PostgreSQL 配置，省去临时文件。该入口要求启用 PostgreSQL，并拒绝显式配置文件或生效的数据库环境覆盖。

相对 v0.25.0，三个模块均无不兼容的公开 API 变更。已有宿主可按需启用，部署声明和适配示例见 docs/APPLICATIONS.md。

## v0.25.0（2026-12-20）

AppKit v0.25.0 将 v2 项目的契约、业务入口、依赖和交付检查统一到受管应用流程，减少独立域与组合应用之间的手写装配差异。

实质变更：
生成的操作入口负责输入和输出校验，命令在事务内检查输出。校验失败时业务写入和事件一起回滚，客户端应按错误码与字段路径处理失败。受管项目通过 appkit gen app 生成装配、SDK 和接口文档。数据库项目用 appkit gen sqlc 跟踪生成文件，独立检查可回放迁移并核对边界。域 CI 通过 appkit gen app -check 同时核对受管装配和契约生成物。

相对 v0.24.0 的两处不兼容 API 变化
1. 移除 httpserver.DecodeFields。改用 github.com/forgeplex/appkit/contract/wire 的 wire.DecodeFields，将字段列表改为 map[string]wire.Rule。
2. httpserver.JSONFields 新增必传的第三个参数 map[string]wire.Rule。传入与解码器相同的规则映射。普通字符串字段拒绝空白值、重复键和未知字段，字符串 "0" 仍有效。

迁移指引
1. 同步升级 AppKit、CLI、lint 和使用中的 cache/redis 到 v0.25.0。按 docs/APPLICATIONS.md 将查询实现改为首字母小写的内部方法，由生成的公开方法执行校验。
2. 备份并核对没有校验记录的旧生成文件。先在未改查询的提交上切换到 appkit gen sqlc，运行 make gen 建立记录，再修改查询。重新生成 SDK 和文档，保留已应用的迁移。
3. 运行 appkit sync、appkit gen app -check、appkit check 和 make verify。独立验证契约、提供域和使用方，再验证组合应用。用一次性数据库复核权限、回滚和重复投递。迁移及回退步骤见 docs/APPLICATIONS.md，独立边界检查见 docs/BOUNDARY.md。
4. 多应用仓库由受保护任务设置 APPKIT_BOUNDARY_PROJECTS，显式列出全部并列的应用子目录。默认仍只接受一个应用。首次接入、移动应用或旧基线无法读取时，需要独立维护者复核完整变更并重新建立基线。

## v0.24.0（2026-12-13）

AppKit v0.24.0 统一生成客户端的 JSON 响应读取，修复独立 Redis 模块使用旧缓存键规则的问题。

实质变更：
v1 和 v2 生成的跨进程单次 JSON 调用都通过 contract.DecodeUnaryResponse 读取响应。成功响应和错误响应最多各 4 MiB，HTTP 透明解压时按解压后字节计。超过上限返回 CONTRACT_RESPONSE_TOO_LARGE（HTTP 502），不会触发框架自动重试。正文读取和关闭失败都保留原因。进程内调用和流式消息的行为不变。

迁移指引
1. 同步升级运行库、CLI、lint 及使用的 cache/redis 至 v0.24.0。在契约模块用新版 appkit gen contract 重新生成并提交客户端，删除二次改写生成物的脚本。运行 appkit gen contract -check，再发布契约模块并更新消费方。只更新运行库无法改变旧生成文件的读取行为。
2. 逐个核对大响应。列表拆页，文件或连续消息使用对应的传输协议。写请求返回超限时服务端可能已经提交，按业务唯一标识查证结果，避免重复写入。
3. 独立引入 cache/redis 时也会使用至少 v0.23.2 的缓存键校验。包含 NUL 的键片段会被拒绝，调用方应传入分开的合法片段。

## v0.23.3（2026-12-13）

AppKit v0.23.3 修复工作区静态检查对权限码与租户表的误判。

appkit viz -lint 从 AppKit 声明中读取可解析的非空权限码，不再假定权限码包含冒号。迁移扫描按 schema 和表名跟踪 ENABLE、FORCE、DISABLE 和 NO FORCE。固定字面量表名数组上的无条件 FOREACH 可以使用 format 和 %I 设置行级安全。其他包的同名声明、被注释的语句、未执行的函数体和其他 schema 下的同名表不提供有效证据。

升级工作区使用的 CLI 后，重新执行 appkit viz -lint -fail-on error。静态结果无法证明权限已注册、策略正确或服务角色实际受限。遇到条件分支、动态名称或复杂 SQL 时，请在一次性 PostgreSQL 中回放迁移并核验实际角色和策略。确认有缺口时追加迁移，保留已应用的文件。

本版只调整工作区检查和显示。运行时、代码生成、清单格式和公开 API 均未改变。

## v0.23.2（2026-12-13）

AppKit v0.23.2 修复嵌入式域增加普通接口时的挂载条件，并让启动预检同时报告已知的总线与运行依赖错误。

在声明 embedded: true 的域中，普通操作统一读取 module.Options 的 Headless bool。启用 Headless 时，生成器不挂载普通 HTTP 路由。专有协议组继续显式声明 unless: Headless。显式选择 Embedded 本地存储时，可使用普通读取，依赖 PostgreSQL 的普通 POST 不会挂载。未选择本地存储时仍要求连接池。权限目录、契约和事件入口保持独立。

Inbox 命令需要 PostgreSQL，关闭 HTTP 不会取消订阅。启动时缺少总线能力的错误会带上已登记的首个运行依赖错误。BuildHandlers 无需订阅，单独迁移仍不要求业务运行配置。

升级时更新 go.mod 和同版本 CLI，执行 appkit sync、make gen、make verify。支持嵌入式存储且声明普通操作的域须提供上述 Headless 字段，核对 api/http.gen.md、目标的实际路由和权限目录，并在独立环境验证事件投递与回滚。本版不提供无数据库写命令的替代入口。

## v0.23.1（2026-12-13）

AppKit v0.23.1 修正独立架构边界检查。专有协议新增路由、切换访问策略、改变启停条件都需要独立核对。只有新增的受权限保护的普通 operations 沿用普通评审流程。公开读取、Inbox 订阅和已有权限变更继续要求独立批准。

独立检查统一接收两份完整的仓库检出目录。工具依据唯一的 .appkit.yml 定位应用，同时核对仓库级工作流和应用目录外的工作区文件。声明缺失、重复或移位时拒绝。应用位于子目录的项目应传入仓库根目录。移动应用目录时须由独立维护者重新建立基线。

受保护检查的维护方应在业务 PR 控制范围外固定本版实现提交，重新核对当前基线与批准摘要。固定工具版本和独立批准的工作流仍需由托管平台维护。候选分支自报检查通过无法提供该保证。

同仓前端使用 pnpm 时，组合项目的本地检查允许 node_modules 里的直接包链接和带作用域的包链接。链接须解析到应用目录内、带常规 package.json 且无 go.mod 的包目录。禁止通过这类路径导入本地 Go 包。独立检查使用干净检出，仍拒绝检出中的链接。受影响的组合项目将 go.mod 及配套工具一起升级后，运行 appkit gen app -check 和 appkit check。

本版不改变 v0.23.0 的运行时、业务声明或生成内容。仅使用独立检查的项目无需更新业务模块即可应用本次检查修正。

## v0.23.0（2026-12-13）

实质变更：PostgreSQL 域的 sqlc 只从 `db/migrations` 生成。移除 `appkit schema-tool`、`appkit schema -mode`、快照 Make 目标和随域复制的独立工具。每个域无需再维护一份命令、测试和第二份 DDL。旧工具、快照或旧输入配置残留会阻止生成或检查，框架不会代删文件。

`appkit schema -check` 对每个启用 PostgreSQL 的域在临时库中执行真实迁移。已有表结构文档的域还会检查文档漂移。无库域无需数据库。文档和 ER 图仍可通过 `appkit schema` 生成，不能用作 sqlc 输入。

升级时先核对迁移齐全并保护手写改动。删除已确认的 `internal/postgres/schematool/`、`db/schema.sql`、`db/schema.lock.json` 及相关 Make 目标和属性规则。将 `sqlc.yaml` 的唯一 schema 设为 `db/migrations`。将 go.mod、CLI、检查器及所用子模块固定到 v0.23.0，运行 `appkit sync`、`make gen`、`make check`，核对生成代码和 go.sum。在可创建临时库的隔离测试实例上设置 TEST_DATABASE_URL，运行 `appkit schema -check` 与完整测试。已有迁移历史保持不变。

## v0.22.5（2026-12-13）

AppKit v0.22.5 支持在同一宿主中使用业务域的契约和事件，无需为其单独开放 HTTP 端口。

组合根可用 `appkit.WithoutHTTP(m)` 排除指定模块的默认和具名路由、Surface 中间件及 HTTP 认证方案。契约守卫、权限目录、迁移、订阅与生命周期仍由同一个 App 管理。修正普通及具名依赖在构造期间的模块归属，嵌套解析结束后恢复调用方。

需要嵌入域的宿主应把被嵌入模块交给同一个 App。没有默认端口时显式设置 `appkit.Headless()`，对外路由和对应的认证方案由宿主的对外模块声明。其余模块在默认面误挂路由仍会启动失败。请将使用方的 AppKit、生成器和检查器固定到同一版本，重新生成并验证所选目标的实际监听面。

## v0.22.4（2026-12-13）

AppKit v0.22.4 让使用协议适配器的租户域在独立维护任务中复用启动时的数据库隔离检查。

维护任务可能使用另一条连接，不会经过服务启动时的 Setup。生成器现在把校验放在 internal/module 的 Options.verifyTenant 方法中。Setup 与离线任务使用同一份登录角色和表声明，每次调用都在当前连接池上核实。该方法只在模块内部使用，未新增公开 API、配置开关或手写校验入口。

升级时将使用方的 AppKit 和工具更新到同一版本，运行 appkit sync、appkit gen app 和项目校验，提交生成的差异。独立任务先调用 opts.verifyTenant(ctx)，失败立即停止，成功后向受管存储传入同一连接池。分别验证受限账号、高权限账号及策略漂移时的行为。已有启动入口自动使用生成的检查。

## v0.22.3（2026-12-13）

AppKit v0.22.3 统一了域配置读取和生成装配的依赖方向。

启用 settings 的服务原本会遇到两项检查互相冲突。现在 internal/module/settings/options.go 中的 Load 直接返回 internal/module 的 Options。配置代码只能在字段、签名或结构体字面量的类型位置引用装配包。反向导入域根包、另开启动入口和手写装配构造调用将被拒绝。生成入口继续负责运行时注入。

HTTP 目录和 sqlc 结构快照的生成结果统一以单个换行结束。修复了测试中 TLS 连接建立占用空闲时间、Go 子进程后台写入干扰临时目录清理的问题。运行时超时和关停行为保持不变。

迁移指引

启用 settings 的域将配置文件中的域根包引用改为 internal/module，使用 module.Options 以及所需的选项类型。其他域无需更改业务方法。将主模块、使用中的子模块和 CLI 同步至 v0.22.3，先运行 appkit sync。PostgreSQL 域执行 appkit schema-tool 更新快照工具。使用 db/schema.sql 的域在一次性数据库中重建快照和锁文件。最后运行 make gen 和 make verify，提交生成物与摘要。跨越 v0.22.0 升级时先完成对应的破坏性迁移。

## v0.22.2（2026-12-13）

AppKit v0.22.2 修复域声明自身契约包后，同仓合法导入被 depguard 拒绝的问题。

精确匹配的本域契约项会遮住项目模块前缀，使装配层无法导入 internal 下的实现。现在生成规则时只保留覆盖本域子树的前缀，对其他域和共享契约仍然逐包精确授权。契约子模块仍禁止反向依赖本域实现。

迁移指引

同步更新 AppKit 主模块、使用中的子模块与 CLI 至 v0.22.2。使用 appkit sync 重新生成规则及工作流，再执行 appkit check 和仓库 CI。已经采用 v0.22.x 的项目无需更改 Go 接口。从 v0.21.x 及更早版本升级的项目仍须完成 v0.22.0 的破坏性迁移。

## v0.22.1（2026-12-13）

AppKit v0.22.1 修复 Host 在关停预算耗尽时偶尔丢失终态错误的问题。

当调用方已经收到 Shutdown 请求取消或超时通知，而最后一个清理回调先于子 Context 取消通知完成时，Wait 现在也保留原请求错误。已有清理错误通过 errors.Join 一并保留。新增固定通知顺序的回归测试。

从 v0.22.0 升级无需修改 Go API。请同步更新主模块、使用中的子模块及生成工具，再运行 appkit sync 和 appkit check。从 v0.21.x 及更早版本升级时，先执行 v0.22.0 的破坏性迁移步骤。

## v0.22.0（2026-12-13）

AppKit v0.22.0 统一域与系统的生成入口、事务写入和跨仓依赖检查。所有使用方都需要迁移源码和生成物。

实质变更：

- 应用声明只接受 `.appkit.yml` 的 `version: 2`。普通 HTTP、权限、专有协议、服务绑定和事件入口共用已解析声明。协议处理器和必需的运行依赖缺失时拒绝装配。只导入契约类型的包无需声明服务。
- 单一进程入口改为生成的 `entry.Main`。多个可执行程序逐一声明 `targets`，装配、协议与存储按精确目录授权，协议与存储必须分包。独立命令不引入数据库运行包。
- 删除事务外自动回退连接池的路径。原子写校验活动事务、连接池、数据库角色和租户作用域。业务写入、审计与 Outbox 必须绑定同一写入事务。支持声明共享表、共享行、父子表和租户批处理。
- 根据 Go 模块的所属路径检查源码、测试、根模块和嵌套契约。精确包授权不扩展到子包。多层组织可声明 `managedPrefix`。受管目录、SQL 和前缀变化进入审批摘要，强制审查需要独立的受保护作业。

破坏性升级与迁移：

1. 同步升级 `github.com/forgeplex/appkit` 和实际使用的 `lint`、`cache/redis` 至 v0.22.0。按 docs/APPLICATIONS.md 迁移项目声明，逐包声明契约和服务实例。API、契约与事件文件保留各自的格式版本。重新生成契约，V2 一元包装和安全客户端显式传入 `TimeoutsV2`。
2. 移除 `bootstrap.Main`、`MainWithSecurity`、`Run`、`RunWithSecurity` 和 `RunOptions`。用 `bootstrap.Options.Security` 声明安全模式。生成的 `entry.Main` 参数由 `Program` 变为 `Invocation`，标准服务使用 `entry.Program`，单次或嵌入程序使用 `entry.Command`。显式传入的配置路径不能为空或缺失。使用离线 OIDC 验签时在 `security.oidc.realms` 配置 Ed25519 公钥。
3. 删除 `pgtx.From`。原子命令使用 `Atomic` 提供的 `*pgtx.Writer`，持久化适配器使用 `pgtx.Bound(tc, pool)` 并传递同一个事务上下文。`outbox.Publish` 只接收受管写入器。独立查询使用 `View`，远端调用安排在事务之外。
4. 运行 `appkit gen app`，域仓再运行 `appkit sync`。使用 `appkit gen app -check`、`appkit check` 和各模块的 `GOWORK=off` 独立构建及测试验证。在一次性数据库中复核应用角色、租户策略、提交、回滚和事件数量。已有数据的迁移与环境切换单独验收。

实现见 #219、#220、#222、#223。相对 v0.21.0，主模块 apidiff 有上述 8 项预期不兼容差异，lint 与 cache/redis 均为 0 项。

## v0.21.0（2026-12-13）

AppKit v0.21.0 收紧受管写入和租户校验，把查询生成、数据保留和升级验证纳入现有工具链。

实质变更：

- v2 普通写入先验证幂等键、当前身份与对象权限，再占键、回放或执行。每个受管 POST 请求只允许一个非空的 `Idempotency-Key` 头，最长 256 字节，禁止首尾空白和控制字符。同一操作重试沿用原键，仍须核对当前权限和输入。必需的租户信息缺失或身份冲突时提前拒绝。Inbox 先核对可信元数据和当次授权。外部操作结果不明时按原业务标识查询，禁止盲目重做。业务、审计与 Outbox 应使用同一受管写事务。参见 [docs/RECOVERY.md](https://github.com/forgeplex/appkit/blob/v0.21.0/docs/RECOVERY.md)。
- v2 租户域进一步核验真实应用角色、租户列、首列索引和分区。启用前确认业务表使用 `tenant_id text NOT NULL` 和以该列开头的完整 B-tree 索引。存在 `db/access.yaml` 时登录身份来自该声明。`appkit db-access verify` 使用 `APPKIT_DB_ACCESS_URL` 做独立只读核验。静态检查不替代真实权限检查。迁移资源必须有效，即使启动时跳过迁移也需提供已声明的文件集。
- v2 PostgreSQL 域统一由 `make gen` 生成装配和 SQL 查询代码。新脚手架使用固定版本 sqlc 和生成记录。改名或删除查询时只回收来源和内容匹配的旧输出，移除最后一份查询同时清理已核对的 sqlc 公共文件，冲突时保留原文件。`appkit check` 仍在干净目录独立重建。
- 缓存仍为实验能力。键分段拒绝 NUL，失效后新请求不再加入旧加载。Redis 单键失效会递增并保留版本标记，前缀按字面值匹配。读取版本失败时回源且跳过回填。前缀扫描无法保护尚未建立索引的首次加载。需要立即生效的控制项直接读取权威来源。

新增能力与边界

- PostgreSQL 域可在 `.appkit.yml` 声明 `retention`。默认全部保留。首次启用追加迁移，按表配置保留窗口，预览并明确批准后才执行分批清理。未解决的死信、进行中或状态未知的记录不按完成结果清除。审计先归档，后续批次验证可恢复性再删除。只追加记录与业务库同库，仍需独立备份。详见 [docs/RETENTION.md](https://github.com/forgeplex/appkit/blob/v0.21.0/docs/RETENTION.md)。
- 框架维护者可对固定提交做隔离升级对照，区分正式依赖、候选替换、原有失败和新增回归。契约矩阵覆盖新旧调用方与服务方在本地及 HTTPS 的组合。普通业务不增加跨仓步骤。详见 [docs/FRAMEWORK_ACCEPTANCE.md](https://github.com/forgeplex/appkit/blob/v0.21.0/docs/FRAMEWORK_ACCEPTANCE.md)。
- 主模块、`lint`、`cache/redis` 同版同提交。相对 v0.20.0 三模块的 apidiff 均无不兼容项。候选支持政策和缓存使用前提见 [docs/STABILITY.md](https://github.com/forgeplex/appkit/blob/v0.21.0/docs/STABILITY.md)。v1.0 仍需真实采纳、运行观察与独立平台验收。

升级与回退

1. 固定原始提交和生成物，在隔离副本升级依赖、CLI 和 lint，按需运行 `appkit sync`。存量 v1 不自动改为 v2。新项目和已迁移目标只走 [docs/APPLICATIONS.md](https://github.com/forgeplex/appkit/blob/v0.21.0/docs/APPLICATIONS.md) 中的声明及生成流程。复核历史 URL、权限、幂等键作用域与未完成请求，先在临时数据库验证追加迁移及低权限登录。
2. 存量 v2 PostgreSQL 域先保持 SQL 输入不变。将 Makefile 的 `gen` 目标中 `$(SQLC) generate --no-remote` 换为 `$(APPKIT) gen sqlc`，移除旧 `SQLC` 变量，保留 `$(APPKIT) gen app`。按构建文件变更审查。运行 `make gen` 建立 `internal/postgres/sqlc.gen.sha256`，再改查询。内容不符时先核对并恢复对应版本的输入和输出。提交生成物并运行 `make verify`。
3. 缓存使用者核对键命名空间、前缀语义和永久版本标记容量。默认数据键不得使用保留前缀 `ver:`，自定义数据、索引和版本键不得重叠。先排空旧读写，隔离不同版本的键。回退时同样处理。未使用缓存的项目无需接入。
4. 租户域首次启用保留策略前，先把同库实例全部升级到能识别保留表、尚未声明 `retention` 的版本（v0.21.0 起），在隔离库验证这份应用可在迁移后启动并留作回退基线。再声明策略并追加迁移。新表会触发 v0.20.0 的租户隔离检查，暂停清理后仍不能直接降回该版本。
5. 回退前暂停清理并核对生效状态，恢复已验证的依赖、构建文件和生成物。保留已应用迁移与归档，使用追加迁移修复差异。应用回退无法找回已清理的去重记录，须依据备份和真实业务结果核对。

## v0.20.0（2026-12-12）

AppKit v0.20.0 将新建领域和组合项目的启动、HTTP 与事件入口收敛到一条可生成、可验证的路径。

实质变更：新建项目默认使用 `.appkit.yml` v2。领域用 `api/http.yaml` v1 声明普通 JSON 操作，框架生成每个服务程序的唯一入口、路由、权限检查、请求映射和用例装配。不同开发者和 Agent 修改同一类接口时，只需维护声明、业务方法和测试。业务规则、对象授权和业务唯一性由领域负责。

**新项目**

- 日常开发执行 `make gen` 和 `make verify`。普通读取使用 GET，PostgreSQL 写入使用带 `Idempotency-Key` 的 POST。当前支持必填字符串输入和显式标量输出。可选的 Inbox 在授权后复用同一写用例。
- 启动前按目标检查必需的具名服务、依赖环、迁移资源和订阅能力。仅引用类型、错误或事件的契约包无需提供 Service。专用无库程序不编译 pgx，包含带库域的组合程序保留所选域的依赖并集。
- 原子写入通过 `pgtx.Transactor.Atomic` 和 `pgtx.Writer` 绑定同一事务、数据源、角色与租户。业务、Outbox 和审计可一起提交或回滚。受管写入会额外核对数据库作用域，升级时请测量实际写入延迟。独立读取使用 `View`。
- 共享 CI 分开验证正式依赖、嵌套契约和本仓候选。契约许可精确到包，覆盖生产与测试源码。新增 `appkit boundary` 比对工具和共享工作流，支持从受保护的基线独立审查授权与规则变化。

**升级说明**

- 已有 v1 项目可继续使用原格式。升级前备份声明与生成物，固定 AppKit、CLI、lint 及使用中的 Redis 子模块为同版。检查 `appkit sync` 产生的差异。已有 Makefile 和自定义工作流需单独核对。选择迁移至 v2 的项目再按新指南生成应用，逐项对照 URL、权限、错误和写入结果。
- 已有手写宿主应把 `Registry.Migrations` 放到 Register 阶段，移除 Setup 中追加的 Setup，清理重复的模块名和目标。仅迁移、嵌入和常规启动分别保留独立语义。
- HTTP 回放前会重新授权。提交后响应丢失时的恢复仍需领域业务标识或唯一约束，外部副作用需单独处理。独立审批需要消费仓固定检查来源并启用合并保护。

[开发指南](https://github.com/forgeplex/appkit/blob/v0.20.0/docs/APPLICATIONS.md) · [独立边界检查](https://github.com/forgeplex/appkit/blob/v0.20.0/docs/BOUNDARY.md) · [ADR-0194](https://github.com/forgeplex/appkit/blob/v0.20.0/docs/adr/0194-single-development-path.md)

## v0.19.1（2026-12-12）

新增受限的出站 HTTP 响应读取与类型化 JSON 调用，减少外部服务接入时重复编写响应限额、关闭响应体和错误处理逻辑。

- outbound.Client.Execute 返回状态码、响应头和完整响应体。非 2xx 状态仍可由调用方按上游协议处理。
- outbound.DoJSON[T] 复用相同的客户端、目标地址检查与观测，支持 JSON 编码和单值解码。非 2xx 或无效 JSON 返回错误并保留已收到的状态码和响应头。
- 新接口未配置响应限额时默认限制为 1 MiB。客户端和请求上下文均未设时限时默认使用 5 秒。仅 GET 和 HEAD 可按客户端策略跟随重定向，并防止写请求在响应丢失后被自动重放。

升级说明：
- 现有 Do、DoWithHostFilter 和内部 contract 客户端保持原有行为，无需迁移。流式读取继续使用 Do 或 DoWithHostFilter。
- 带幂等键的空写请求可能使用 HTTP/1.1 分块传输。写入响应丢失时，上游处理结果仍需调用方确认。

## v0.19.0（2026-12-12）

v0.19.0: 租户隔离严格校验——VerifyTenantRLS 本身即严格校验 + tenant-exempts 迁移生成器

实质变更：VerifyTenantRLS 从「按名点检」收紧为「严格逐项校验」。旧版只查
策略名与 tenant_id 列的存在——同名策略被改成恒真、旁边另挂一条 PERMISSIVE
策略、新建一张没有 tenant_id 的表，三种状态都放行（跨租户泄漏面）；现在
三种都启动即拒。严格校验逐项检查、一次报全：每张表要么带 tenant_id 挂全
两条策略、要么是基础设施表、要么经 TenantExempt 显式豁免；策略与上下文
函数的定义必须是 TenantPolicySQL / TenantScopeSQL 的输出；租户表上不得
再有额外的 PERMISSIVE 策略。

升级影响与迁移指引：下游 45 个租户域调用点源码兼容（签名加变参，调用处
不改），但升级后若有未豁免的无租户业务表会启动即红并逐张点名。迁移路径：
跑 `appkit tenant-exempts -dsn <连接串>` 生成豁免清单初稿（判据与校验
一致：带租户列的不进、结构相符的基础设施表不进），人工确认后粘贴进
module.go 的 VerifyTenantRLS opts。v0.9.x 的裸调用写法（tenant_id = f()）
与当前的子查询写法（tenant_id = (SELECT f())）都认，不需要补迁移。

其余：脚手架生成物调用 VerifyTenantRLS，新域天然走严格校验（模板零改动）；
新增 pgtx.CandidateExemptTables / pgtx.TenantExempt / pgtx.IsolationOption /
pgtx.VerifyTenantIsolation（等价别名）与 appkit tenant-exempts 子命令。

验证：make check / make test-lint 绿；全仓 49 包 DB 测试绿；apidiff 相对
v0.18.5 为一处源码兼容签名变更（变参）+ 四处纯新增。

## v0.18.5（2026-12-12）

v0.18.5: archcheck 放行 appkit/cache/redis 嵌套 module require

本版本为严格向后兼容的增量补丁发版（apidiff 相对 v0.18.4 零破坏性变更）。

1. **archcheck 域仓库 require 铁律放行 appkit/cache/redis**（#191）：
   - 放行清单此前只硬编码 appkit 与 appkit/lint，漏了 appkit/cache/redis
     ——ADR-0049 §一致性与 L2 启动的 Redis 共享锚点适配器是 appkit 自家
     嵌套 module（与 appkit/lint 同类：锁步 tag、独立 go.mod、不污染主
     模块依赖图），域仓库消费它不该算「域仓库互不依赖」违规。
   - Wen review P1 修复：放行不泄漏到嵌套 contract 子模块——给嵌套检查
     传收缩后的集合（契约模块是纯类型包，不该 require 运行时适配器）；
     补反向回归测试。

2. **contract stream 测试**：处理已完成本地流返回的 EOF（#190，CI 稳定性）。

发版动机：psp-merchant 的账户缓存锚点（forgeplex/psp#124）消费 cache/redis
需要本放行；域仓库 CI 按 go.mod 钉的版本跑 appkit 工具，不放行就会误拦。

验证：make check exit 0；archcheck 全量测试（含放行与反向回归用例）绿。

## v0.18.4（2026-12-12）

v0.18.4: 缓存一致性机制落地 —— Redis 共享锚点 + 版本围栏（ADR-0049 二次修订）

本版本为严格向后兼容的增量补丁发版（apidiff 相对 v0.18.3 零破坏性变更）。
主题是把 ADR-0049「一致性与 L2 启动」的决策变成可用的机制件：数据属主层
的共享缓存锚点，以及防回填竞态的版本围栏。

1. **cache/redis/ 嵌套 module —— Redis 共享锚点 Store**（#171 D4，#187）：
   - 第二个嵌套 module（机制位复用 lint/ 的锁步 tag 惯例）：go-redis v9
     依赖只落消费方依赖图，主模块与 cache 机制件保持零驱动；
   - Store.Get：命中返回缓存；fail-open——Redis 故障降级为 miss 回源
     loader，正确性不依赖 Redis 可用性；
   - Store.Invalidate / InvalidatePrefix：写路径快路径失效；前缀清扫经
     SCAN 收集索引（禁 KEYS 全量），逐键 bump 与单键写路径同规；
   - 构造期响亮失败：nil client、TTL ≤ 0 直接 panic——「TTL 是保底，
     失效是快路径」是 API 契约的一部分；
   - 有意不提供跨进程 singleflight（ADR-0049 §5：机制不替域做编排决策）。

2. **版本围栏 —— 防回填竞态**（#171 D5，#188）：
   - 主模块 cache.Version：int64 的类型别名。版本表示纪律焊死在类型层——
     机制里的版本只有 int64；域的天然版本（时间戳/ULID/rowversion）必须在
     域边界换算成单调 int64，机制不接受也不产生 string 版本；
   - cache.VersionChanged 固定比较规则；
   - 适配器 BumpVersion / BumpAndInvalidate（原子 INCR 标记 + DEL 数据，
     写路径首选）/ SetIfVersion（Lua CAS 条件写回）；
   - Store.Get 的 miss 写回自动围栏：版本标记与数据同次往返捕获，加载
     跨越业务变更的读侧不会把（可能陈旧的）值写进缓存，值仍返回调用方；
   - 版本标记存活于数据失效、不设 TTL（标记随数据删除 = 围栏形同虚设），
     1:1 对应写路径触碰的实体键，量级有界。

3. **文档**：ADR-0049 增补 §一致性与 L2 启动（#186）——消费方提出跨副本
   一致性与失效可靠性两条约束后，L2 以「数据属主持有的单一共享锚点」形态
   启动；失效语义为「TTL 是保底、失效是快路径」的双保险；回填竞态用版本
   围栏闭合（先更新 DB 再 DEL 关不掉竞态）。

发版动机：psp 侧缓存落地（forgeplex/psp#124）需要正式版本——域仓库
go.mod 必须 require 正式 appkit 版本，CI 禁止回退 main。

验证：make check exit 0；cache/redis 集成测试 12 用例（env 门控）race
-count=2 全绿；Makefile test-cache-redis 已接入 make ci。

## v0.18.3（2026-12-11）

v0.18.3: cache 组件 L1 补强（jitter / 前缀失效 / 命中率）与依赖升级

本版本为严格向后兼容的增量补丁发版（apidiff 相对 v0.18.2 零破坏性变更）。

1. **cache 组件 L1 补强**（ADR-0049，#171 D2，#184）：
   - `Config.Jitter`：把同批写入的过期时刻展开到 ±Jitter，避免冷启动或前缀
     失效后的同时过期造成 miss 风暴。展开幅度由域给（框架不预设默认值，
     语义归域）；用 clock 纳秒取模展开，注入 `Clock` 时测试仍可确定。
     `Jitter < 0` 或 `>= TTL` 直接 panic；
   - `Cache.InvalidatePrefix(prefix) int`：按实体前缀批量失效并返回移除数。
     单 key 的 `Invalidate` 无法表达「商户 42 的费率变了」这类实体级失效
     （account/currency/rail 切分方式各异）；与 `KeyBuilder` 焊入的租户前缀
     配合即可做租户内清扫。O(entries)，属失效路径而非每请求路径；
   - `Stats.HitRatio()`：命中率派生，避免看板与告警各自重实现
     `hits/(hits+misses)` 造成口径漂移。

   cache 包保持零第三方依赖（本版仅新增标准库 `strings`），已纳入
   `stdlib_only` 守卫机检。L2 Redis 适配器经实测评估后暂缓，触发条件见
   ADR-0049「L2 的取舍修订」（#183）。

2. **依赖升级**（例行，无破坏性）：
   - `shopspring/decimal` v1.4.0 → v1.5.0（money 包基础；Float64 大指数挂起、
     ExpTaylor 数据竞争、RoundCash 低 DivisionPrecision 误算等 bugfix）；
   - `knadh/koanf/v2` v2.3.6 → v2.3.7（config 包基础；Vault Provider panic、
     Slices 丢数据、typed map getter 等 bugfix）；
   - `otelhttp` v0.71.0 → v0.72.0（client metrics 不再包含 server-side Labeler
     属性；appkit 仅用 server 侧 instrumentation，不受该 breaking 影响）；
   - `go.opentelemetry.io/proto/otlp` v1.11.0 → v1.11.1。

3. **规则集**：区分 builtin 适配器组件名与合法域名（#181），`ruleset` 内部
   结构调整，导出 API 无变化。

4. **文档**：ADR-0049 增补「L2 的取舍修订」——perf lab 实测（forgeplex/psp#118）
   显示三个高杠杆缓存候选均落在「变更极少、读极多、可容忍秒级陈旧」象限，
   最优解为 L1 加长 TTL + 事件失效；记录 L2 的三条启动触发条件。

## v0.18.2（2026-12-11）

v0.18.2: 多级缓存组件骨架（cache）与 Go 1.27.5 工具链 / 依赖漏洞修复

本版本为严格向后兼容的增量补丁发版（零破坏性变更、零新增第三方依赖）。

1. **多级缓存组件骨架（`cache`）**（ADR-0049，#171/#173）：
   - 新增纯标准库 `cache` 包：L1 进程内 TTL 缓存；`Get` 内置 singleflight 防击穿
     （并发同 key 只回源一次）；`Invalidate` 失效入口；`Stats` 暴露命中数与
     `OldestEntryAge` 陈旧窗口，使「用旧状态做准入」可见、可关；
   - `KeyBuilder` 从 callctx 自动焊租户前缀，漏租户返回 `ErrNoTenant` 响亮失败，
     无租户须 `WithoutTenant` 显式 opt-in——租户 key 纪律是机制归框架而非各域自觉，
     防止缓存成为绕过 RLS 的读路径；
   - 零第三方依赖（仅标准库与 callctx），已纳入 `stdlib_only` 守卫机检；L2 Redis
     适配器将落嵌套 module `cache/redis/`，失效的传输接线归域侧（组件不 import 任何
     Bus/NATS 实现）；
   - 公开 API 名称/签名留待 #171 实现切片审查冻结，本版本不宣称 cache API 稳定。

2. **Go 1.27.5 工具链与依赖漏洞修复**（#175）：
   - `go.mod` 增加 `toolchain go1.27.5`（`go` 指令保持 1.27.4，不给下游抬依赖下限），
     消除 Go 1.27.4 标准库新公告（GO-2026-7038/7037/7039/7049/7052 等）与
     `golang.org/x/net v0.60.0`（GO-2026-7051）导致的 govulncheck 失败；
   - `golang.org/x/net` 升至 v0.64.0，并随 MVS 同步 crypto/sync/sys/text；
   - Makefile `GO_TOOLCHAIN` 改为优先读取 go.mod 的 `toolchain` 指令（缺省回落
     `go` 指令版本），使 `make ci/check/test-lint/test-rules` 与 CI govulncheck
     步骤一致运行在 go1.27.5，不再停在带已知漏洞的旧工具链。

3. **文档**：ADR-0049（多级缓存组件：机制归框架、语义归域；主模块零依赖骨架 +
   `cache/redis/` 嵌套 module + 失效入口不绑定传输）已评审并 Accepted。

## v0.18.1（2026-12-09）

v0.18.1: 新增具名多 HTTP Surface、出站 SSRF 防护、httpserver 安全中间件与零依赖令牌桶限流

本版本为严格向后兼容的增量补丁发版（零破坏性变更、零新增第三方依赖），提供 4 组通用原语以支撑单进程多监听面（如公网 / 管理面 / OIDC）、安全出站请求与 HTTP 接入治理：

1. **具名 HTTP Surfaces 与 `appkit viz` 多监听面支持**：
   - 根包新增 `Surface(name, addr, opts...)`、`SurfaceRegistry`（`reg.Surface(name)`）及全套按面隔离选项（`SurfaceMiddleware` / `SurfaceSecurityMode` / 超时 / `SurfaceProbes` / `SurfacePprof` / `SurfaceHealth` / `SurfaceAlwaysServe` / `SurfaceFallback` / `SurfaceHTTPServer`），与 `identityBoundary`、路由安全校验和 `Headless()` 语义一致，并具备多监听启动失败原子回滚与 `Routes()` / `SurfaceRoutes()` 路由内省；
   - `internal/viz` 扫描器、统一治理 Lint 与 Studio Web UI 同步支持多 Surface 路由识别、展示与按面校验。

2. **出站 SSRF 防护（`outbound`）**：
   - 新增 `IsPublicAddr`（涵盖 IPv4-mapped 解包、scoped IPv6 拒绝及回环/私网/链路本地/CGNAT/保留与过渡段）、`NewSafeDialer`（连接期 `net.Dialer.Control` 校验 TCP/端口白名单/公网 IP）、`NewSafeClient` / `SafeOptions` / `HostFilter` / `DoWithHostFilter`，并在 `Options` 增量支持 `BlockPrivateNetworks` / `AllowHTTP` / `AllowedPorts` / `MaxRedirects` / `MaxBodyBytes` / `UserAgent`；
   - 强制禁用代理（`Proxy: nil`）、逐跳重定向复检 URL/协议/端口/`HostFilter`、限制响应体大小，并对拦截错误脱敏（不泄露目标 IP 或查询串）。

3. **`httpserver` 安全与接入中间件扩展**：
   - 新增 `SecurityHeaders`、`CORS`（含无条件去重 `Vary: Origin`）、`MaxBodyBytes`、`RedactQuery` / `DefaultSensitiveQueryKeys`、`AccessLogWithOptions`、`ResolveHostTenant`（含 `HostTenantOrigin` 与自定义域名端口规范化）以及 `ClientIPWithOptions`。

4. **零第三方依赖令牌桶限流（`ratelimit`）**：
   - 新增纯标准库 `ratelimit` 包，提供 `Limiter` / `Rule` / `Result` / `Dimension` / `ScriptRunner`、基于 Redis `TIME` 的 `TokenBucketScript`、后端异常 fail-open 策略以及并发安全的内存实现 `MemoryRunner`（`NewMemoryLimiter` / `NewMemoryRunnerWithClock`）。

## v0.18.0（2026-12-09）

v0.18.0: 一等公民外部/API 认证路由安全模型（AuthScheme / MountAuthScheme）与 AppKit Studio 可视化审计

实质变更：
- 根包新增第 5 类 HTTP 路由安全边界 `MountAuthScheme`（`routeAuthScheme`）以及声明式 `AuthScheme` / `AuthPolicies` / `RouteAuthWrapper` / `AuthPrincipal`：
  - 面向商户开放 API（如 HMAC-SHA256 / Ed25519 签名 + 防重放 + IP 白名单）或入站 Webhook 验签等非 SSO 外部路由不再被迫挂载为 `MountPublic`；
  - 启动期强校验：每条 `MountAuthScheme` 路由必须绑定已声明的 `(scheme, policy)` 且能解析唯一明确的 `RouteAuthWrapper`，`buildMux` 自动套用运行时鉴权包装器，杜绝“声明了策略却忘了挂中间件”；
  - `SecurityInternalService` 模式显式拒绝 `MountAuthScheme` 路由；`identityBoundary` 入口强制清空外部伪造的 `AuthPrincipal`；
  - 支持多模块以一致的 `AuthSchemeDecl` 同进程共存并各自绑定独立 `RouteAuthWrapper`（如 `collectiongw` + `payoutgw` 合并网关进程）。
- `appkit check`（`archcheck/routedoc`）与 `appkit viz`（扫描器、统一治理 Lint 与 Studio Web UI）全面支持 `MountAuthScheme`：
  - 新增 `auth-undeclared-scheme`（ERROR）、`auth-undeclared-policy`（ERROR）与 `route-public-api-path`（WARNING，提示外网 `/v1/*` 勿误用 `MountPublic`）；
  - AppKit Studio 路由面板新增独立的青色 `API 鉴权`（`api-auth`）徽章、筛选器、策略列展示与展开后的方案/机制/Scope/安全约束详情卡片。

## v0.17.12（2026-12-09）

v0.17.12: 新增 appkit viz 可视化工作台与统一治理 Lint，archcheck 补齐单仓 @route 注释校验

多仓 AppKit 工作区（组合根 + 数十个业务域与共享域）此前缺少统一的静态架构视角
与跨仓治理入口：排查路由归属与入出参、核对跨仓权限绑定与目录声明一致性、审计
租户表 ENABLE/FORCE RLS 缺口，都需要跨仓库人工翻代码或等服务启动期暴露。

本版本新增零第三方依赖的官方子命令 `appkit viz`（纯标准库 + embed Web UI），
并在 `appkit check` 中补齐单仓 `@route` 路由注释检查：

1. **新增 `appkit viz` 可视化工作台与统一治理 Lint**：
   - `appkit viz -root <ws> -addr 127.0.0.1:4317`：本地 loopback 启动工作台，
     提供拓扑泳道与 5 层下钻、全工作区路由与 Request/Response/枚举展开、权限审计、
     契约与事件拓扑及兼容检查、全量本地与共享域 Schema/RLS 审计、Checks/Plan 与
     Runtime/Outbox 诊断（支持中英双语与暗/亮色主题）。
   - `appkit viz -root <ws> -lint`：一站式汇总权限绑定一致性（含 `$GOMODCACHE`
     共享域权限目录）、租户表 RLS 隔离与 `@route` 注释；每条告警附带 `file:line`
     与可执行 `fix:` 建议；支持 `-changed`（error 级整文件检查，warning/advisory
     按 `git diff` 行级 hunk 过滤，修改大文件零历史噪音）、`-repo`、`-category`、
     `-fail-on <none|error|warning>` 与 `-json`。

2. **`appkit check` 新增单仓 `@route` 注释检查（渐进式不破坏存量）**：
   - 校验 HTTP 路由挂载行或 Handler 上方的 `// @route` 注释：拼错指令名或空摘要
     作为阻断性违规报错；非豁免路由缺少 `// @route <摘要>` 仅输出非阻断建议
     （`建议，不阻断`），`/ping` 与 `MountInternalService` 自动豁免，升级不会卡住
     任何存量仓库。

3. **更新脚手架 `AGENTS.md` 模板**：
   - `appkit new domain` / `appkit new system` 生成的 `AGENTS.md` 同步收录
     `appkit viz -lint -changed -fail-on warning` 与 `// @route` 注释规范。

无导出 API 签名变化，无新增外部依赖（`go.mod` / `go.sum` 无变更）。域仓库与组合根
按需升级即可；不升级也不会引入新的不兼容面。

## v0.17.11（2026-12-07）

v0.17.11: Registry 装配完成后冻结为只读，迟到写入大声失败

Registry 的「贡献只在装配期声明」此前只是注释约定，没有任何守卫：运行期
迟到的 Provide/Mount/Setup/Consumer，或对从未消费过的 Remote 绑定发起的
惰性 Resolve，都会静默写共享状态（binding 的 resolved/inflight/value、
解析栈）——等第一个运行期调用者撞出 data race 才暴露，且现场已是并发损坏。

现在装配完成（全部 Setup 与安全/权限校验之后、HTTP 监听之前）框架将
Registry 冻结为只读：此后的写入 panic 并指明哪个入口、应改到 Register
或 Setup 阶段；对尚未实例化绑定的惰性解析返回错误而不是运行期构造。
冻结后 Resolve 已实例化的绑定仍然安全，这是文档化的运行期读取模式
（Worker/handler 里取启动期装配好的依赖不受影响）。

行为变更：装配完成后写 Registry 的代码现在会失败而不是静默竞态。这正是
修复本身——但如果某段代码此前「靠竞态活着」，升级后会在第一次违反处
暴露：把对应声明挪进 Module.Register 或 Setup 即可，正常写法无需迁移。
框架内部全部写入点已逐一审计，均发生在冻结点之前。

附带（不影响使用方的开发工具改进）：make test 在未配置 TEST_DATABASE_URL
时显性列出 14 个 DB 集成测试被 skip 的包，「make check 全绿」不再隐含
未验证的缺口；make tag 对抬升 minor 号的发版强制要求 tag 正文含
「实质变更：」段落，把 AGENTS.md 的版本号纪律做成机检。

无导出 API 签名变化。域仓库按需升级；不升级也不会因此版本引入新的
不兼容面。

## v0.17.10（2026-12-07）

v0.17.10: 为不可改写的历史迁移提供独立 DDL 审查记录

已发布的迁移不能补写注释：改变原始字节会使已应用该迁移的数据库报 MIGRATION_DRIFT。appkit check 现在可读取 db/migration-reviews/ 下与迁移对应的 JSON 审查记录，用原始 SQL 的 SHA-256、具体行号和书面理由绑定已审查的单表 DROP TABLE。

只接纳该行恰好为一条带 schema 且不含 CASCADE 的单表 DROP TABLE，继续检查其他语句。记录不证明发布来源、审查身份或数据迁移安全性；仍须在 PR 中审查。运行时迁移校验不变。

此功能按需采用。现有域仓库不必随本版本升级。采用时用同版本 CLI 同步规则集，不改写已发布的 SQL。详见 GUIDE「已发布迁移的 DROP TABLE 审查记录」。

## v0.17.9（2026-12-07）

v0.17.9: 测试替身包不再被当成业务包

`internal/files/filestest` 这类包是给其他包测试用的内存假件，只被 `_test.go` 引用。它位于 `internal/<domain>/` 之下，因而命中业务包作用域，`timenow` 便要求这个假件注入时钟——可假件读墙钟正是它的职责（模拟时间流逝）。

`prodfiles` 只能剔除 `_test.go` 文件，剔不掉以普通 `.go` 形式存在的测试替身，所以按包名在 `domainpath` 补一道：末段匹配 `*test`、`testutil`/`testkit`、`fake(s)`、`mock(s)` 的包不计入业务作用域。`postgres` 组件判定不受影响。

影响面：升级后 `domain-files` 的 11 条误报消失；其余仓库实测无变化。

## v0.17.8（2026-12-06）

v0.17.8: 域仓 CI 的 Go 版本改为跟随本仓 go.mod

`domain-ci.yml` 的 `go-version` 之前硬编码默认 `1.26`。域仓库声明 `go 1.27.4` 时，CI 实际用 1.26 跑 gofmt，而 gofmt 的格式规则随 Go 版本变化——`domain-split` 因此被判定「某文件未格式化」，同一 commit 在本地（1.27.4）却干净，且每次重跑都稳定复现，排查成本极高。

现默认值留空，由 `setup-go` 回落到 `go-version-file: go.mod`，与本框架自身 CI 的做法一致。调用方仍可显式传 `go-version` 固定版本。

守护测试同步调整：原断言要求默认值等于框架版本（把硬编码当成正确做法），现改为断言默认值为空且必须包含 `go-version-file: go.mod`。

升级提示：域仓库升级 AppKit 后运行 `appkit sync` 刷新规则集，即可让 CI 使用自己声明的 Go 版本。

## v0.17.7（2026-12-06）

v0.17.7: lint 存量基线、moneyfloat 排除开关，并把检查扩到组合仓库

- **lint 存量基线（棘轮）**：新增 `.appkit-lint-baseline.json` 机制。条目键为 analyzer + 文件 + 消息 + 次数，不含行号（行号会被无关改动推移，基线随即失效，团队就会养成批量刷新，棘轮形同虚设）。同一文件同一消息按登记次数放行，超出照旧报错。生成与检查分别用 `appkit-lint-baseline` 和 `appkit-lint -baseline`。基线是偿还清单，不是免检名单。
- **`-moneyfloat.skip`**：`scope` 只能正向圈定包，而 Go regexp（RE2）不支持负向断言，写不出「除指标包以外」。新增 skip 正则整包排除，优先于 scope，默认为空（现有仓库行为不变）。规则集统一排除指标/遥测/基准包——它们只有延迟、速率、分位数，不是金额。
- **组合仓库可用**：`kind: system` 的仓库此前不跑 `appkit-lint`，金额约束在这层长期无人看守。现在可接入，靠基线冻结存量。

同时修掉两个在实测中暴露的缺陷：基线额度表在并行驱动下有数据竞态（`-race` 实测 DATA RACE），以及同一诊断重复上报会重复扣额度；脚手架 Makefile 里正则值携带引号导致本地排除静默失效而 CI 正常。

升级提示：域仓库升级 AppKit 后运行 `appkit sync` 刷新规则集（`domain-ci.yml` 会带上 `-moneyfloat.skip`），再跑 `make check && make lint && make test`。要接入检查的组合仓库请先生成基线。

## v0.17.6（2026-12-06）

v0.17.6: 域仓 CI 可以拉取同组织其他私有 module

`domain-ci.yml` 之前只对 `$GITHUB_REPOSITORY` 配置认证，而 `GITHUB_TOKEN` 作用域仅限本仓，读不到兄弟私有仓。依赖跨仓私有 module 的域（如 domain-recon 依赖 domain-ledger/contract）会在 `go build` 处失败，且失败发生在所有其他步骤之前，因此这类仓库的 CI 从未跑完过。

reusable workflow 现声明可选 `FORGEPLEX_MODULES_TOKEN`，checkout 后一次性配置 git insteadOf；生成的 ci.yml 附带 `secrets: inherit`，调用方无需逐个接线。未配置该 secret 时保持原行为，只影响不依赖跨仓 module 的域。

升级提示：域仓库升级 AppKit 后运行 `appkit sync`，再跑 `make check && make lint && make test`。依赖跨仓私有 module 的仓库需要配置 `FORGEPLEX_MODULES_TOKEN`（建议用组织级 secret，可见性 All repositories）。

## v0.17.5（2026-12-06）

v0.17.5: 跨 schema 检查不再把 sqlc 宏当成 schema

`appkit check` 的跨 schema 检测把 `IS NOT DISTINCT FROM sqlc.narg(x)` 当成 `FROM sqlc.`，于是使用该 sqlc 惯用法的域仓库会在完全合法的查询上报红。sqlc 不是 Postgres schema，而是生成器的宏命名空间，现已放行。

已在 domain-risk 上确认：pristine main 即有 4 处此类误报。真跨域引用仍会被拦住（有反向用例）。

同时修掉一处流一致性测试的自竞态：该用例让客户端与服务端各自用同一个 MaxDuration 计时，却只接受客户端先到期时的错误形态，负载下会随调度抖动失败。

升级提示：域仓库升级 AppKit 后运行 `appkit sync`，再跑 `make check && make lint && make test`。

## v0.17.4（2026-12-06）

v0.17.4: 进程内契约不再要求两种形态的一致性测试

`mode: inprocess` 的契约只生成进程内 wrapper，没有 remote 绑定。`appkit check` 现在只对存在非 inprocess（或无法判定）契约声明的域要求 apptest.Conform/ConformWithMeta 测试；找不到或解析不了 contract.yaml 时仍按需要处理，规则不能被静默绕过。已有域仓库升级并运行 appkit sync。

## v0.17.3（2026-12-05）

v0.17.3: 契约一致性检查识别 ConformWithMeta

appkit check 现在把 apptest.ConformWithMeta 与 apptest.Conform 等同处理，仍只认可有效 Go 测试入口中对真实 AppKit 包的调用。解决需要显式租户元数据的域被误报的问题。已有域仓库升级并运行 appkit sync；此前为规避该误报添加的 contract-conform 注解可移除。

## v0.17.2（2026-12-05）

v0.17.2: 让域 CI 支持修补后的 Go 工具链

框架与共享 CI 固定 Go 1.27.4；golangci-lint 升至 v2.15.0，自研 lint 的 x/tools 升至 v0.52.0，govulncheck 升至 v1.5.0，保留原检查和失败条件。已有域仓库升级并运行 appkit sync；若 Makefile 仍固定旧 golangci-lint，更新到 v2.15.0。

## v0.17.1（2026-12-05）

v0.17.1: 修复域 CI 的 Go 工具链兼容性

域 CI 默认使用与 AppKit 规则集测试一致的 Go 1.27.1，避免自动选择 Go 1.27.4 后固定版本的 golangci-lint 无法读取编译器导出数据。不改变 lint 规则和门禁。域仓库升级并运行 appkit sync，即可引用修复后的共享工作流。

## v0.17.0（2026-12-05）

v0.17.0: 把域仓库约束交给 lint，提供统一验证入口

- **默认检查变更**：`appkit-lint` 会在 `.appkit.yml` 声明的核心业务包检查直接调用 `errors.New`、`fmt.Errorf` 和 `time.Now()`，并在域的 `internal/postgres` 检查已识别的 pgx 调用中内联拼接的动态 SQL。使用 `apperr` 表达域错误，注入时钟，SQL 值用参数、动态标识符用 `pgx.Identifier.Sanitize()`；必要例外写明理由。
- **契约与架构**：`appkit check` 要求注册契约的域至少有一个调用 `apptest.Conform` 的测试入口；实际绑定覆盖仍由测试保证。顶层 SELECT 的 OFFSET 和超过 400 行的业务/HTTP 文件只给建议。
- **显式幂等**：`idem.ProtectWrite` 为需要回放保护的端点强制要求 `Idempotency-Key`，不改变现有路由与 `idem.Middleware` 的默认行为。
- **降低维护成本**：新域骨架提供 `make verify`，精简 AGENTS.md，并通过测试防止 lint 清单、指南命令引用和框架建表 SQL 漂移。
- **升级提示**：Go 工具链对齐至 1.27.1。域仓库升级 AppKit 后运行 `appkit sync`，再跑 `make check && make lint && make test`；现有仓库的 Makefile 和 AGENTS.md 不会被 sync 覆盖。新检查可能指出已有代码中需处理的用法。

## v0.16.0（2026-12-04）

feat!: remove historical compatibility paths and upgrade helpers

- **`pgmigrate`**: Declare `schema_migrations.checksum text NOT NULL` directly at table creation; remove `ALTER TABLE ... ADD COLUMN IF NOT EXISTS checksum text` and `NULL` checksum backfill (`verifyChecksum` now compares `string` strictly).
- **`idem` / `outbox`**: Remove `MigrationSQLUpgrade` helpers (`idem.MigrationSQLUpgrade`, `outbox.MigrationSQLUpgrade`) and update base migration header templates and documentation.
- **`telemetry` / `bootstrap`**: Remove legacy `telemetry.Init` implicit `OTEL_EXPORTER_OTLP_ENDPOINT` activation; `InitWithExportConfig` is now the sole public entrypoint and missing `telemetry:` YAML blocks initialize logger-only noop exporters.
- **Runtime Security & Consumer Dispatch (`run.go`)**: Remove `SecurityDisabled` exemptions so `HTTPServer` cannot replace the root handler and `identityBoundary` applies uniformly across all modes; fail fast when a `NamedConsumer` is registered on a bus that does not implement `appkit.NamedSubscriber`.
- **`internal/workspace`**: Drop legacy `appkit.dev/workspace-plan/v1alpha1` plan document support; keep `appkit.dev/workspace-plan/v1alpha2` as the canonical format (`PlanAPIVersion`).

## v0.15.1（2026-12-04）

v0.15.1: 修复 contract UNAVAILABLE 重复包装与 bootstrap One-shot 关停超时计时

- **contract**（#132）：
  - `normalize` 在 `ctx.Err() != nil` 时若错误本身已包含 `apperr.CodeUnavailable`，直接返回原 `*apperr.Error`，避免嵌套 `contract.Call` 超时时被重复包装为双层 `UNAVAILABLE`
  - `contract/stream.go` 中各 `localSession.finish(...)` 调用点统一直接传入原始 `err` / `ctx.Err()`，由 `finishWithTimeout` 单次调用 `normalize`，消除流 `MaxDuration` 超时、`IdleTimeout` 超时及根 `ctx` 取消路径上的重复包装
  - 新增回归测试 `TestSingleUnavailableWrappingOnTimeoutAndCancel`
- **bootstrap**（#133）：
  - 修复 `(*Core).Execute` 在执行 `fn` 之前即创建 20s `shutdownCtx` 的问题，改为在 `fn` 返回（或 panic 触发 `defer`）开始关停时才开始计时，并防止正常返回后 `defer` 重复调用 `Shutdown`
  - 新增回归测试 `TestOneShotExecuteShutdownBudgetStartsAfterFn`
- **兼容性**：纯 bugfix，公开 API 零变更，相对 `v0.15.0` 完全向后兼容

## v0.15.0（2026-12-03）

feat!: remove SaaS platform partition isolation in favor of single-schema + RLS

- **`callctx` / `security` / `contract` / `apptest`**: Removed `Meta.Partition`, `HeaderPartition` (`X-Partition`), `KeyPartition`, `ServiceScope.Partition`, `"x-partition"` outbound header stripping, and `Partition` fields from `metaDiff`.
- **`authn` / `bootstrap`**: Removed `OIDCRealm.Partition`, `(*OIDCVerifier).PartitionForIssuer`, `ServiceDelegation.Partition`, JWT `"partition"` claim, and `PartitionDelegations`; `(*OIDCVerifier).Verify` now returns `(appkit.Actor, error)` (retaining `Realms []OIDCRealm`).
- **`pgtx`**: Removed `NewRouted`, `NewRoutedTenant`, `IsRouted`, dynamic `SET LOCAL search_path` routing, and bare DDL helpers (`TenantScopeSQLBare`, `TenantPolicySQLBare`, `EnsurePartitionRLSSQLBare`).
- **`outbox` / `idem` / `audit`**: Removed `MigrationSQLBare*`, `RoutedPublisher`, `RoutedMiddleware`, `WithStoreTTL`, `RoutedRecorder`, `busEventPayload.Partition`, `ArchiveRecord.Partition`, and `audit_archive.events.partition_key`.
- **Tooling / CLI / Scaffold / Checkers**: Removed `-partitioned`, `partitioned: true`, `logical-template` schema mode, `module_partitioned*.go.tmpl`, `authheader` `X-Partition` rule, and flipped `archcheck` SQL rules to enforce explicit `<domain>.` schema prefixes uniformly.

- Row-level merchant isolation (`callctx.Meta.TenantID`, `pgtx.NewTenant`, `pgtx.VerifyTenantRLS`, `tx.WithReadAllTenants`, `TenantScopeSQL`, `TenantPolicySQL`, `-tenant` scaffold).
- PostgreSQL native table partitioning (`pgpartition/`, `pgtx.EnsurePartitionRLSSQL(schema)`, daily `RANGE`-partitioned `audit.ArchiveMigrationSQL`, and `relispartition` catalog guards).
- `natsbus` topic routing and `examples/refsorder`.

1. Remove `partitioned: true` from `.appkit.yml` and replace `Options.Schemas` / `routePartition` with fixed `const Schema = "<domain>"`.
2. Switch `pgtx.NewRoutedTenant` -> `pgtx.NewTenant` (and `NewRouted` -> `pgtx.New`), `outbox.NewRoutedPublisher` -> `outbox.NewPublisher(pool, Schema)`, `InboxWithTransactor(..., "", ...)` -> `InboxWithTransactor(..., Schema, ...)`.
3. Qualify domain migrations (`CREATE SCHEMA IF NOT EXISTS "<domain>";` + `"<domain>".` DDL) and `db/queries/*.sql` with `<domain>.`, then re-run `sqlc generate`, `appkit schema-tool`, and `appkit sync`.
4. Update `OIDCVerifier.Verify` callers for `(appkit.Actor, error)` and remove `ServiceDelegation.Partition` / `partition` config keys.

## v0.14.0（2026-11-30）

v0.14.0：KMS 信封加密与轮换 + Broker 无关的命名消费者隔离与死信机制

- **kms**：新增可插拔信封加密与零停机密钥轮换支持（#127）。
- **根包（appkit）**：新增 `ConsumerOptions`、`NamedSubscriber` 与 `Registry.NamedConsumer`，支持同进程内按消费组名隔离并发、重试与消费进度（NATS 映射独立 Durable，Kafka 映射独立 ConsumerGroup），未实现 `NamedSubscriber` 的总线自动回退 `Subscribe`。
- **outbox**：新增 `Permanent(err)` / `IsPermanent(err)` 不可重试错误标记、`MetaEventKey` / `WithEventKey` 分区保序键约定，以及 `DirectBus.SubscribeNamed` 与 `SetDeadLetterHandler`。
- **natsbus**：按 `NamedConsumer` 创建独立 JetStream Durable（`<ConsumerGroup>_<name>`）与独立并发信号量；遇到 `Permanent` 错误或耗尽 `MaxDeliver` 时自动 `Term` 并写入 `DeadLetterPrefix` / 触发 `OnDeadLetter` 回调。

## v0.13.1（2026-11-29）

v0.13.1: OIDC 验签支持 RFC 6761 *.localhost 回环子域与开发环境显式 HTTP JWKS

- **OIDC 本地多租户与容器内联调支持**：
  - `authn.NewOIDCVerifier` 与 `internal/archcheck.CheckConfigs` 的 loopback 判断支持 RFC 6761 `*.localhost` 子域（如 `http://dev.localhost:8081/.well-known/jwks.json`），同时继续拒绝伪装主机名（如 `notlocalhost`）
  - `authn.OIDCVerifierOptions` 新增显式 opt-in 字段 `AllowInsecureHTTP`，`bootstrap` 声明式配置 `security.oidc` 新增 `allow_insecure_http`（仅 `env=dev` 允许，非 `dev` 环境由 `bootstrap` 启动期校验与 `archcheck` 静态检查双重拒绝），方便本地 Kiri / Docker Compose 容器内直接拉取明文 JWKS，无需额外部署自签代理
- **兼容性**：纯加法变更，相对 `v0.13.0` 公开 API 零 incompatible，非 `dev` 环境默认安全策略不变

## v0.13.0（2026-11-29）

v0.13.0: 沉淀多域运行时增强、PG 分区管理、审计归档与独立 NATS 总线子模块

- **核心运行时与配置**：
  - 根包新增 `ErrNotProvided` 与可选依赖解析 `ResolveOptional[T]` / `ResolveOptionalNamed[T]`
  - `config` 支持 YAML AST 级 `${VAR}` / `${VAR:-default}` 环境变量展开（含嵌套切片与映射）
  - `bootstrap` 新增 `ProfileOptions.DisableEnvOverride`、`Database.{DirectURL,MaxConns,QueryExecMode}` 及 `Deps.LockPool` / `ProfileDeps.LockPool`
- **服务间安全通信与鉴权**：
  - `contract.SecureClientOptions` 新增 `AllowInsecureHTTP`（集群内明文 HTTP 显式 opt-in，保留 origin 锁定、禁重定向、`Firewall` 与强制服务 JWT）
  - `authn` 新增 `ServiceDelegationAuthorizer`、`ServiceDelegationAuthorizerFunc`、`ParseServicePublicKey`、`ParseEd25519PrivateKeyPEM`、`LoadEd25519PrivateKey` 与 `CachingServiceCredentialProvider`
  - `bootstrap` 新增声明式 `security.service.partition_delegations` 与 `SecurityOptions.ServiceDelegationAuthorizer`
- **PostgreSQL 事务、RLS 与分区治理**：
  - `pgtx` 优化 `applyScope` 为单次 RTT 批量设置，新增 `WithQueryExecMode` / `ParseQueryExecMode`
  - `pgtx.VerifyTenantRLS` 兼容分区父表（`relkind IN ('r', 'p')`），新增 `EnsurePartitionRLSSQL` / `EnsurePartitionRLSSQLBare`
  - 新增 `pgpartition` 通用 PostgreSQL 按日 RANGE 分区管理器与 `PropagateTenantRLS`、`NewModule`
- **Outbox、幂等与审计归档**：
  - `outbox` 新增 `RoutedPublisher`、`WithConcurrency` 与 `WithDeleteOnPublish`
  - `idem` 新增 `WithRequired`、`WithStoreTTL` 与 `RoutedMiddleware`
  - `audit` 新增 `Sink`、`RoutedRecorder`、`NoopSink`、`BusSink`、`PGArchiveSink`、`FileArchiveSink`、`Batcher`、`NewArchiveHandler` 与 `ArchiveMigrationSQL`
- **独立嵌套子模块 `natsbus/`**：
  - 新增独立 Go module `github.com/forgeplex/appkit/natsbus`（`natsbus/v0.13.0`），基于 NATS JetStream 实现 `outbox.Bus` / `appkit.ManagedSubscriber` 并支持多 Stream 路由及 subject 重叠校验，根 `go.mod` 保持零 NATS 依赖

## v0.12.0（2026-11-27）

v0.12.0: 清理旧兼容 API、补齐 lint/archcheck/CI 静态门禁并上提公共 money 原语

- **破坏性清理（0.x 兼容面收口）**：
  - 移除已废弃的 `money/pgxmoney` 包（NUMERIC 持久化统一走 `decimal.Decimal` 原生编解码）
  - 移除旧版静态 Ed25519 用户验签（`authn.Middleware` / `authn.MultiIssuer` / `authn.Issuer` / `authn.HeaderStepUp`）与 `bootstrap` 旧字段（`Options.AuthnPublicKey` / `AuthnIssuer`、`SecurityOptions.UserIssuers`、`ProfileOptions.AuthnPublicKey` / `AuthnIssuer`）；用户面统一走 OIDC（`security.oidc` / `authn.NewOIDCVerifier` / `SecurityOptions.UserVerifier`）
  - 移除未分类根路由挂载 `(*appkit.Registry).Mount`（根路由分类升至编译器级，改用 `MountPublic` / `MountAuthenticated` / `MountPermission` / `MountInternalService`），并移除已冗余的 `lint/rawmount`
  - 移除旧 `outbox.Inbox`（统一走 `outbox.InboxWithTransactor`）
  - 移除无界 `httpserver.NewWebSocketHub`（统一走 `httpserver.NewWebSocketHubWithLimits`）
  - 契约代码生成仅保留 `NewSecureClient` / `NewSecureClientV2`，移除无认证 `NewClient` / `NewClientV2`
- **新增 lint、archcheck、框架自检与 CI 门禁**：
  - `ruleset`（golangci-lint 模板）启用 `bidichk`、`bodyclose`、`contextcheck`、`durationcheck`、`errchkjson`、`errorlint`、`exhaustive`、`fatcontext`、`gosec`、`modernize`、`nilerr`、`nilnil`、`noctx`、`rowserrcheck`、`sloglint`、`sqlclosecheck`，扩展 `forbidigo` 禁裸 ticker/HTTP/Exit/ListenAndServe/signal
  - `internal/archcheck` 新增目录结构守卫（`layout`）、高危 DDL 检查（禁 `CREATE INDEX CONCURRENTLY`、浮点金额列、无默认值的 `ADD COLUMN ... NOT NULL`、`ALTER COLUMN TYPE`、`DROP TABLE`/`TRUNCATE`）、高危查询检查（禁 `SELECT *`、缺顶层 `WHERE` 的 `UPDATE`/`DELETE`）以及非 dev 配置安全检查（禁 PEM 私钥、`disabled`、`user_facing+pprof`、非 loopback HTTP OIDC）
  - `lint/`（`appkit-lint`）新增统一豁免指令 `//appkit:ignore <name> -- <reason>` 及 9 个新 analyzer：`nogoroutine`、`authheader`、`errcmp`、`pgtxbypass`、`jsonany`、`timenow`（opt-in）、`canonicalmoney`、`txparam`、`callctxwrite`
  - 新增 `stdlib_only_test.go` 守卫根包与 `tx` 包零第三方依赖；`ci.yml` 0.x 阶段将 `apidiff` 调整为非阻断变更报告；`domain-ci.yml` 新增 PR 迁移不可变检查并钉版 `govulncheck@v1.1.4`
- **上提公共金额原语到 `money`**：
  - 新增 `CodeInvalidAssetCode`、`CodeScaleExceeded`、`ParseCanonicalDecimal`、`ParsePositiveDecimal`、`ParseNonNegativeDecimal`、`ValidCurrency`、`ValidateCurrency`、`ValidAssetCode`、`ValidateAssetCode`、`CheckScale`、`FormatAmount`，供各业务域直接复用

## v0.11.0（2026-11-25）

v0.11.0: 新增多 Realm OIDC 用户令牌验签器（OIDCVerifier / security.oidc）

- authn 新增多 Realm OIDC/OAuth2 访问令牌验签器 `authn.OIDCVerifier`（`NewOIDCVerifier` / `OIDCRealm` / `OIDCVerifierOptions`），支持 RS256/ES256/EdDSA JWKS 自动拉取缓存与静态公钥、org_id 租户映射、Partition 绑定与 MFA step-up（`auth_time` 边界校验 + `amr`/`acr`）、非 loopback 禁止明文 HTTP JWKS；保留既有 `Middleware` / `MultiIssuer` / `Issuer` / `HeaderStepUp`（标记 Deprecated）保证 100% 向后兼容
- bootstrap 新增声明式 `security.oidc` 配置与 `SecurityOptions.UserVerifier`（同时支持 `RunWithSecurity` 与可组合 `NewCore` Profile，非 dev 环境禁止 HTTP JWKS），与既有 `UserIssuers` / `AuthnPublicKey` 互斥并严格 fail closed

## v0.10.1（2026-11-25）

v0.10.1: 修复私有域仓库嵌套 contract/go.mod 的 domain-ci.yml

- domain-ci.yml 嵌套 contract 工作区改用 `go work init .` + `go work edit -replace "${cmod}=./contract"`，并隔离 `contract/` 独立检查（`GOWORK=off`），避免 CI 拉取未发布或私有远端契约
- `go.mod 整洁检查` 清理 `go.work.sum` 并仅针对当前仓库注入 `GOPRIVATE` 与 `GIT_CONFIG_*` `GITHUB_TOKEN` 认证头（保持 `contents: read` 最小权限）

## v0.10.0（2026-11-25）

v0.10.0 — nested contract submodules, in-process contracts, and outbound client foundation

This minor release adds first-class support for single-repo nested `contract/go.mod` submodules and in-process contract generation, alongside controlled outbound HTTP clients, YAML-configured telemetry exporters, and shared ARC CI runner updates since `v0.9.9`.

- Support single-repo nested `contract/go.mod` submodules across `archcheck`, `appkit dev`, and reusable `domain-ci.yml`: allow `github.com/forgeplex/<repo>/contract` imports/requires while keeping `contract/go.mod` isolated from root domain packages, `pgx`, and `gin`.
- Update `.go-arch-lint.yml` template (`ruleset`) from `workdir: internal` to repository-root analysis with `root` and `contract` components (reserving `contract` and `root` domain names) so nested `*/contract` submodules pass `go-arch-lint` cleanly.
- Add optional `mode: inprocess` to V1 `contract.yaml` code generation (`appkit gen contract`), generating only `service.gen.go` and `wrap.gen.go` without unused HTTP client/server/OpenAPI artifacts, checking for unexpected RPC files on `-check`, and preserving upgrade compatibility (`inprocess -> full`).
- Add controlled outbound HTTP client foundation and streaming conformance/acceptance coverage (`#97`, `#99`, `#103`, `#106`), YAML-configured OTLP telemetry exporters (`#101`), dependency updates, and ARC CI PostgreSQL runner checks.

Migration note: After upgrading to `v0.10.0`, run `appkit sync` in downstream domain repositories to refresh `.go-arch-lint.yml` (which moves from `workdir: internal` to repository root with `root` and `contract` components) and `.github/workflows/ci.yml`.

## v0.9.9（2026-09-25）

v0.9.9 — stability policy candidate and documentation corrections

This release records the candidate v1.0 stability surface and clarifies the
distinction between stable candidates and experimental capabilities. It also
adds API compatibility coverage for the nested lint module.

- Add a candidate stability and version-support policy. Support duration and
  deprecation windows remain undecided pending maintainer ownership under #43;
  this release is not a v1.0 Go/No-Go decision.
- Correct the GUIDE WebSocket hub example to use the configured limits API.
- Extend CI API compatibility checks to the nested lint module.
- Keep Streaming, Headless, and Contribution APIs explicitly experimental; no
  cross-project runtime acceptance or promotion to stable is claimed.

No public API, runtime behavior, or database migration changed.

## v0.9.8（2026-09-25）

v0.9.8 — reproducible framework checks in CI

This corrective release makes AppKit's framework checks a required CI aggregate and pins local Go and gofmt behavior to the version declared by go.mod. This prevents a newer host formatter from rejecting code that passes with the repository's declared toolchain.

- Add `make ci`, requiring a disposable PostgreSQL URL and running the framework check with race detection, nested lint-module checks, and the ruleset end-to-end test.
- Configure GitHub Actions to use the Go version from go.mod and invoke the same `make ci` entry point.
- Add regression coverage for the CI wiring and toolchain pin.

No public API, runtime behavior, or database migrations changed.

## v0.9.7（2026-09-24）

v0.9.7 — bounded streaming and observability

This patch adds bounded WebSocket admission and per-connection rate controls, alongside stream and managed-service observability.

- Add local-stream lifecycle/message/backpressure metrics, SSE/WebSocket transport frame and byte metrics, and ManagedService state gauges.
- Bound WebSocket Hub pending+active connections and per-connection inbound/outbound application frame and payload-byte rates, with paced backpressure.
- Strengthen remote-stream conformance and cancellation/handler-leak coverage.

Migration note: `NewWebSocketHub()` remains constructible for source compatibility, but an unconfigured Hub cannot start or accept upgrades. Configure finite connection and inbound/outbound rate and burst limits with `NewWebSocketHubWithLimits(...)`.

No database migrations are included.

## v0.9.6（2026-09-24）

v0.9.6 — disposable domain CI databases

This patch aligns the reusable domain workflow with integration tests that require an explicitly disposable PostgreSQL target, while preserving the existing TCP endpoint used by pinned CI fixtures.

- Run a PostgreSQL 18.6 container per job, pin the image digest, and bind its TCP port to runner loopback only.
- Add a random host-mounted Unix socket for webhook tests that create roles and write an audit schema; preserve their explicit disposable opt-in and socket-path guard.
- Preload and create pg_stat_statements for server-side statement evidence.
- Stop and remove the container on every job outcome and remove only the validated temporary socket directory.
- Add regression coverage for the shared workflow's database isolation contract.

No public Go API or database migration changes are included.

## v0.9.5（2026-09-17）

v0.9.5 — declarative database access manifests

This patch adds an opt-in, fail-closed workflow for declaring and reviewing
PostgreSQL service-role access without changing existing application APIs or
automatically modifying downstream databases.

- Add a strict `db/access.yaml` contract for login and permission roles,
  memberships, schema/table/column/sequence/function grants, forbidden role
  attributes, forbidden privileges, and forbidden table mutations.
- Add `appkit db-access validate`, `render`, and `check` commands. Rendering is
  deterministic and produces an append-only migration; checking detects byte
  drift between the manifest and the generated artifact.
- Reconcile permission roles and negative ACLs, including historical column
  privileges, while keeping login-role credentials and secrets outside the
  manifest.
- Require exact RLS policy contracts. Generated migrations lock each managed
  table and reject missing, unexpected, or definition-drifted policies before
  enabling and forcing row-level security; policy DDL remains in an earlier
  schema migration.
- Publish generated migration files through an anchored directory descriptor
  on Darwin/Linux, rejecting symlink and directory-replacement races, existing
  output files, partial writes, and unsupported safe `-out` platforms.
- Cover deterministic generation, validation failures, concurrent publication,
  role creation, ACL reconciliation, RLS rollback, dependency ordering, and
  exact policy conflicts, including race-enabled tests against disposable
  PostgreSQL.

The merged implementation passed Go 1.26 formatting, vet, build and unit tests,
lint-module tests, materialized rules, the public API compatibility gate, and
real PostgreSQL integration tests. No production or development database was
changed by this release. Downstream repositories adopt the feature explicitly
by authoring a reviewed manifest, generating a new migration, and validating
the resulting catalog and low-privilege behavior before deployment.

## v0.9.4（2026-09-16）

v0.9.4 — harden transaction, idempotency, and relay boundaries

This patch closes correctness gaps at the transaction, Inbox, HTTP idempotency,
cleanup, and audit relay boundaries while preserving the v0.9.3 public API
compatibility contract.

- Route Inbox handling through pgtx.Transactor.Do so Inbox and service writes
  share one transaction, with same-scope nested calls using savepoints. Add
  explicit tenant, routed, and routed+tenant coverage; routed Inbox requires an
  empty schema and uses the transaction search_path.
- Make oversized or failed HTTP idempotency responses terminal `executed`
  results. They return a stable 409 with
  `IDEMPOTENCY_RESULT_UNAVAILABLE`, never replay a truncated body, and never
  re-execute the handler.
- Fence audit relay claim completion, retry, dead-letter, and release updates
  with a per-claim token so a previous lease owner cannot mutate a takeover.
- Give database rollback and other cleanup operations cancellation isolation
  with a bounded five-second deadline.
- Add forward-only outbox and idempotency upgrade SQL, update scaffold output,
  and document migration ordering and cooperative contract.Call timeouts.
- Make CI prefetch the complete Go module graph before offline scaffold checks,
  avoiding dependence on an incidental runner cache.

Validation passed in CI on the merged implementation: Go 1.26 formatting,
vet, build, race tests with disposable PostgreSQL, lint, materialized rules,
and the v0.9.3 API compatibility gate. Existing domains must apply the new
forward migrations before using the new relay/idempotency paths; no production
or development database migration is included in this tag.

## v0.9.3（2026-09-06）

v0.9.3 — optional sqlc schema snapshots and nested transaction isolation

This patch adds an opt-in schema snapshot workflow for reusable domains and closes a nested-transaction isolation gap. It retains all v0.9.2 references, service authentication, strict HTTP boundaries, and version-pinned workflow behavior.

- Add appkit schema-tool to install a self-contained generator into domain repositories. It replays trusted migrations in a newly created scratch database and produces db/schema.sql plus db/schema.lock.json for sqlc and review. The generator offers offline source checks and database replay checks; snapshots are not deployment backups.
- Keep migration-based sqlc input as the scaffold default. Domains adopt snapshots explicitly. Existing multi-entry, multi-input, non-PostgreSQL, and legacy sqlc configurations are not subject to snapshot-only restrictions before adoption. Snapshot adoption remains strict, including YAML aliases, merges, relative paths, and partial artifact removal.
- Share sqlc configuration validation between command-line checks and adopted-repository tests. Database and offline checks reject unsupported or reverted inputs before connecting; first generation still supports the documented migration-to-snapshot bootstrap.
- Bind each pgtx.Do transaction scope to its exact transaction/savepoint handle, tenant mode and ID, read-all setting, and resolved route schema. Nested calls that rebind scope or substitute a transaction handle are rejected before opening a savepoint or running the callback. Same-scope nesting across pgtx.Transactor instances remains supported.
- Preserve public API signatures. Security behavior is intentionally stricter: callers that manually inject a raw pgx.Tx with tx.With and then invoke pgtx.Do must instead let the outermost pgtx.Do create the transaction and pass its callback context to nested calls. Change tenant or route only between separate transactions.

Validated with framework checks, lint-module tests, materialized-rule integration tests, whole-repository race tests on disposable PostgreSQL 18.6, four scaffold adoption/compilation paths against published v0.9.2, and the public API compatibility gate. No production or existing development database was migrated.

Upgrade AppKit and appkit-lint together to v0.9.3 and run the version-pinned appkit sync. Existing domains do not need schema changes to upgrade. Install/adopt schema snapshots only where desired; the installer does not rewrite existing domain dependencies, migrations, sqlc configuration, or Makefiles.

## v0.9.2（2026-09-05）

v0.9.2 — optional resource references for reusable domains

This release adds an opt-in refs capability so reusable domains can represent project-specific external references without importing another domain or forcing merchant fields into every resource.

- Add refs.Values: detached single-valued reference snapshots, deterministic JSON, bounded inputs, and strict rejection of duplicate keys, null values, malformed Unicode and ambiguous JSON.
- Add versioned refs.Spec and refs.Schema: declared reference roles, explicit opaque/UUID ID formats, required references, immutable updates and partial-filter validation. Validation is structural; target existence, ownership, authorization and concurrency control remain explicit domain responsibilities.
- Add contract.yaml type: refs, generating refs.Values in requests, replies, named DTOs and arrays, plus OpenAPI object schemas. Requests containing refs use bounded, unambiguous JSON decoding. Contracts without refs retain their existing generated output.
- Add a runnable order example for PSP merchant/account/channel references and a separate no-merchant project, with API, storage and security guidance.
- Preserve public API compatibility with v0.9.1. No database migration, automatic BaseModel field, identity propagation, JSONB driver adapter, SQL/index generator or event-YAML refs type is introduced.

Verified with full framework checks, race tests against disposable PostgreSQL, lint and materialized-rule integration tests, generated HTTP round trips, fuzz testing and the public API compatibility gate.

Upgrade AppKit and the appkit-lint module together to v0.9.2, then run the version-pinned appkit sync to refresh generated CI/rules. Existing domains can upgrade without adding refs to their tables; adopt resource schemas only where the domain needs extensible references.

## v0.9.1（2026-09-05）

服务身份、安全远程契约与业务接入收尾

补齐 v0.9.0 明确保留的服务 JWT 机制和接入代码。本次只交付代码、测试与框架版本，不执行部署或现有业务数据库迁移。

新增与修复：

- authn.ServiceVerifier / ServiceSigner：Ed25519 短期服务 JWT，静态 issuer + kid + subject 信任表，精确单一 audience，必填 exp/iat，固定类型/用途，最长 5 分钟。
- tenant / merchant / partition 委托须显式授权；未配置策略拒绝非空范围。Caller 从已验证服务 subject 重建，拒绝签名声明与身份头冲突，mixed 中两份凭证范围必须一致。
- bootstrap 支持 security.service 声明式公钥和精确委托规则，以及 MainWithSecurity / RunWithSecurity 的 ServiceVerifier 和多用户签发方注入；缺失或无效配置仍在数据库/模块装配/监听前失败。
- 迁移专用路径完全跳过 HTTP 安全配置加载与验证器构造，避免无关认证配置阻断迁移命令。
- 生成 NewSecureClient 和 contract.NewSecureHTTPClient：强制 HTTPS、凭证 provider 与 audience，锁定 origin，禁止重定向、跳过 TLS 验证、cookie jar 和 HTTP trailer；每次尝试获取凭证，不转发用户或上一跳的令牌。
- 用户签发方配置深拷贝，拒绝重复 Authorization 与 service/step-up 令牌冒充用户访问令牌。
- apptest.ConformWithMeta 支持业务合法的租户/分区测试标识，并检查分区传播；保留原 Conform 签名与默认行为。
- 域/组合脚手架 Makefile 使用按依赖版本固定的独立 CLI module，修复只读业务依赖图被工具依赖污染的问题；更新安全装配示例与文档。

升级提示：

- 现有用户访问令牌的 purpose 仅允许省略或 access；step-up 仍使用独立 X-Step-Up。服务凭证使用 X-Service-Authorization，不替代用户 Actor。
- 旧 NewClient 保留兼容，但不提供服务认证；生产内部契约请重新生成并显式使用 NewSecureClient，接收端路由使用 MountInternalService。
- 空租户/分区不是“全部”。业务入口仍须校验资源归属与请求范围；账本 ID、全局表或后台任务不能被机械改成 tenant。
- v0.9.0 的显式安全模式、Partition/TenantID 分离和既有 RLS 升级要求继续适用；有数据的项目仍需自己的新增迁移和升级演练，不能改历史 SQL。

边界：服务 JWT 是短期 bearer token，不是一次性凭证；本版不提供在线吊销、自动 JWKS、mTLS/SPIFFE 或生产密钥托管。签发策略和组合根仍是受信代码。原有业务仓库的代码修复不等于这些仓库已经发布或上线。

验证：

- make check、隔离 PostgreSQL 18.6 全框架 race、独立 lint module、真实规则检查器 E2E、五形态脚手架编译/check 全部通过；go mod tidy 无漂移，相对 v0.9.0 公开 API 零 incompatible。
- 四项目最终源码副本完整 build/隔离 DB race：email 135、notification 78、RBAC 376、ledger 504 个 test/subtest 通过，均无失败；ledger 仅两个可选性能播种测试未启用。
- 业务代码补齐签名服务入口、RBAC 分区与原权限语义、认证/授权先于幂等缓存、ledger 重放前资源归属复核、email HMAC 渠道与回执联合匹配；未修改历史 DDL，也未操作现有数据库。

文档：
- [服务认证与轮换](https://github.com/forgeplex/appkit/blob/v0.9.1/docs/SERVICE_AUTH.md)
- [框架与业务代码验收](https://github.com/forgeplex/appkit/blob/v0.9.1/docs/FRAMEWORK_ACCEPTANCE.md)

## v0.9.0（2026-09-05）

模块复用、Agent 工作流与显式安全边界

面向多个独立 Go 项目复用模块，以及 Agent 可审查、可恢复的代码生成流程。
本版整合 v0.7.2 之后的框架功能与安全修复；v0.8.0 历史版本号不复用。

新增与修复：

- 按 Go 类型与名称精确绑定实例；保留无名绑定，不跨名称回退。实例名称不是租户或授权边界。
- plan/apply/replay、输入输出快照、冲突检查和恢复日志；支持规则、契约、事件、错误码、wrapper、脚手架与 schema 文档。
- 独立 Partition 与 TenantID、多签发方用户验签、分区＋行级隔离、显式只读跨租户及五种脚手架。
- 分区域 schema 逻辑模板、目录成员 guard、契约生成漂移与保守模型兼容检查。
- 不可变 workflow SHA、显式离线 -workflow-ref；自动来源解析支持取消，在工作区锁外执行，不把下游 HEAD 当作框架来源。
- 修复 SkipMigrations 配置传递，接入受管 Broker 的启动、停机排空与失败关闭；CI 的 Action、工具与数据库镜像固定来源。
- 修复 CHANGELOG 生成器的 shell 变量边界，确保不同 shell 下保留完整版本标题，并增加真实 make/tag 回归。

升级必读：

- 默认启动行为改变。App.Run 必须声明 Security；bootstrap 必须配置 security.mode。严格模式拒绝旧 Mount 的未分类根路由，须按实际语义分类，不能把业务端点统一改为 Public。
- 严格 HTTP 边界不再信任外部 Actor/ServicePrincipal、身份上下文及 unsigned partition/tenant/caller 头，须由已验证凭证重建身份。
- 无数据库不再隐式降级；零依赖试跑仅允许 dev 显式 -minimal。
- 拆分 target 默认拒绝隐式 DirectBus；须通过 NewBus 配置外部 Broker，或用 AllowDirectBusForSplit 明确承担仅进程内投递的例外。无订阅者返回 ErrNoSubscriber，outbox 保留事件重试，不再把无人消费确认为投递成功。
- 曾借 TenantID 路由 schema 的项目须迁至 Partition，并检查调用方、事件生产/消费与组合根映射。
- 旧 RLS 必须新增迁移：先用 TenantScopeSQL 刷新上下文函数，再为各表更新 TenantPolicySQL 两条策略；分区域使用对应 Bare 版本，勿改历史迁移。用非 superuser/BYPASSRLS 角色验收。

已知边界：

- 标准 service JWT 验证器尚未交付；bootstrap 的 internal_service/mixed 仍拒绝启动，不宣称已完成生产级服务间认证。
- 跨租户能力只显式开放读取，须事先授权、在外层事务前设置且不跨契约/事件传播；没有“写全部”模式。
- schema 规划会在临时数据库执行可信 SQL，不是沙箱；逻辑模板不检查运行分区。apply 不执行业务迁移、部署或下游升级。
- 文件提交可恢复，但不是对所有外部读者原子可见的事务；计划摘要只绑定选定输入输出，不是完整仓库证明或制品签名。
- 公开 API 相对 v0.7.2 的 apidiff 零 incompatible，仅证明声明兼容，不代表旧应用无需调整即可启动。

验收：本地 make check、PostgreSQL 18.6 全仓 race、lint module、真实规则 E2E、五形态编译/check、真实 CLI 离线与超时回归均通过。四业务源码副本均编译及真实数据库 race 通过；仅 ledger 两项性能播种 skip。业务仓库原有 go.sum/规则漂移单列，不冒充所有业务工程门禁或生产升级已完成。

详细说明：
- [升级清单](https://github.com/forgeplex/appkit/blob/v0.9.0/docs/RELEASE_CANDIDATE.md)
- [Agent 工作流](https://github.com/forgeplex/appkit/blob/v0.9.0/docs/AGENT_WORKFLOW.md)
- [验收范围与限制](https://github.com/forgeplex/appkit/blob/v0.9.0/docs/FRAMEWORK_ACCEPTANCE.md)

## v0.7.2（2026-09-03）

page 包：列表端点的分页机制件

为什么：分页此前每个端点自己发明——limit 解析、游标编码、响应
信封各写各的，一个仓库里很快两三种格式并存（ledger 已实证：两种
手写游标编码 + 手写 limit 裁剪，解析函数 ~25 行纯机制代码）。其余
域还没有列表端点，一个域验证了形态、其余尚未发明，正是收编窗口；
等各家发明完再收，迁移成本翻几倍。切分同权限（v0.6.0）/租户
（v0.7.0）的既有模式：机制归框架，语义归域。

这一版干了什么：

- page.Parse：?limit 缺省 50、上限 200（防 ?limit=1000000 拖库的
  DoS 面），畸形值一律 422 而非静默裁剪——被悄悄压成 50 条时客户端
  以为拿到了全部，响亮失败才看得见；宽窄行列表用 WithDefault/
  WithMax 定制值域。?cursor 原样透传。
- page.Encode/Decode[T]：游标编解码，JSON → base64url（可直接进
  query）。对客户端是不透明契约：只回传、不解析、不构造。不签名——
  伪造游标最多翻到别的页（keyset WHERE 照样全量过滤），不是安全
  边界，不值得密钥管理成本。
- page.List[T] 信封：items + next_cursor，字段缺席即最后一页。
- page.Trim：落实「limit+1 多取一行判下一页」技巧，游标锚点 =
  返回的末行（不是被截的那行——keyset (排序键) < 游标 从末行
  之后继续）。
- 文档：DESIGN §7 对照表诚实标约定级（用不用在域，自写手翻页无
  机检）；GUIDE 新章给 handler 全链骨架、sqlc keyset 标准形与
  tiebreaker 纪律（时间戳做键必加 id 兜住同刻并列）、为何不 offset
  （深翻页线性变慢 + 页间漂移）。

留在域里的（语义）：cursor 结构体定义（排序键每表不同）、sqlc 里
的 keyset WHERE 子句（框架不碰 SQL 拼接）、要不要 total。明确不做：
offset/page 码 API、双向翻页、游标签名、total/COUNT。

影响面：纯加法新包，apidiff 相对 v0.7.1 零 incompatible；不用它的
仓库行为不变。已有列表端点（如 ledger 的旧游标串）不必迁移——旧
格式继续工作，新端点用框架。

## v0.7.1（2026-09-02）

pgtx 修缮：事务收尾兜住 Goexit + DB 对齐 sqlc 批处理

为什么：两处都是框架该兜的底，而不是该让下游立规矩绕行的坑。
其一，Do 用 recover 兜异常退出，但 runtime.Goexit 不是 panic（testing
的 t.Fatal/FailNow 即此实现）——recover 拿到 nil，回滚分支不执行，
事务既不提交也不回滚，连接被占住直到进程退出；集成测试里「事务内
断言失败」是高频写法，一旦这么写，泄漏的是真连接且测试本体可能
还是绿的，极难归因。其二，DB 接口缺 SendBatch——sqlc 只要见到任一
条批处理注解（:batchexec/:batchmany/:copyfrom 等）就会给整包共享的
DBTX 加上该方法，pgtx.From 的返回值进不了 sqlc.New，事务感知的
调用链断掉，下游只能自造一份 dbtxFrom 复制语义绕开——两份逻辑
并存，pgtx 修了语义下游感知不到。

这一版干了什么：

- Do 收尾挪进无条件 defer（committed 标记区分提交/回滚），recover
  整个删掉：defer 在返回、panic、Goexit 三种退出路径下都执行，连接
  必归还；panic 原样穿出不再经 recover 转手。回滚失败仍并进返回
  错误（ErrTxClosed 无害忽略），错误/panic 的既有语义不变。
- DB 补 SendBatch：pgx v5 里 *pgxpool.Pool 与 pgx.Tx 的签名完全一致，
  接口的实现断言两行不用动。测试含编译期形状断言（复刻 sqlc 批处理
  生成的 DBTX）与 From().SendBatch 在事务内提交的集成冒烟。
- 回归反证：Goexit 测试（单连接池让泄漏显形——Goexit 后第二次 Do
  必须还拿得到连接）在旧代码上挂死、新代码 0.02s 通过。make check /
  test-lint / test-db -race 真库全绿。

影响面：apidiff 相对 v0.7.0 计一行 incompatible——pgtx.DB 加方法对
接口的实现方是形式上的破坏，但 DB 全仓只有框架自身返回、下游只消费
不实现，实际是修「与 sqlc 批处理 DBTX 不兼容」这个 bug 而非改语义，
故 patch 而非 minor。用 sqlc 批处理的仓库升级后可删自造的 dbtxFrom，
直接把 pgtx.From(ctx, pool) 喂给 sqlc.New；在事务内写 t.Fatal 的
测试从此合法且不再泄漏连接。

Fixes #1
Fixes #2

## v0.7.0（2026-09-02）

租户机制归框架：authn 焊 callctx + 单 schema 域 RLS 强制 + 第三种域形态 -tenant

为什么：租户此前框架只收了「传播」（callctx 三路径自动），没收「解析
入口」（租户身份从请求哪里来、谁可信）与「存储强制」（单 schema 域的
跨租户过滤）——每个域自己实现，风格漂移只是表象，漏一条租户 WHERE 是
静默跨租户泄漏。这版与权限抽象（v0.6.0）同构切分：机制归框架（身份
来源唯一化 + RLS 存储强制），语义归域（租户模型/层级/生命周期/目录表，
归各域与 rbac/identity）。域形态从此三选一：默认 plain（单租户）/
-tenant（行级 RLS）/ -partitioned（schema 隔离），互斥、生成时选定。

这一版干了什么：

- authn → callctx 焊接（身份来源唯一化）：验过的令牌 tid 焊进
  callctx——有值覆盖入站头带来的值、无值清零，「无租户令牌 + 伪造的
  X-Tenant-Id」不能成立。头只在未认证入口存活（那是内部东西向的合法
  形态：Transport 注入 → Extract 读出）；边缘剥头归网关，框架不越位。
  业务代码取租户唯一入口 `callctx.From(ctx).TenantID`。
- pgtx 机制件（DDL 库函数是唯一事实源）：`NewTenant(pool)` 每次 Do 开
  事务后把租户落成事务级 GUC `app.tenant_id`（set_config 事务级，连接
  归池即净；无租户不设——基础设施表的 relay/claim 不带租户，不能被
  卡死）。`TenantScopeSQL` 建策略函数（GUC 缺失 RAISE 42501 而非匹配
  零行——事务外直查业务表响亮失败，「查询成功但什么都看不见」才是
  危险形态）。`TenantPolicySQL` 三件套：ENABLE + **FORCE**（表主通常
  就是应用角色，不 FORCE 则 RLS 是装饰）+ 策略（USING/WITH CHECK 都
  比对 tenant_id，拦住「把别家的租户写进去」）。
- `pgtx.VerifyTenantRLS` 启动期守卫（Setup 期调用，晚于迁移，看到的是
  终态）：有 tenant_id 列的表必须三件套齐，且连接角色不得 superuser/
  BYPASSRLS（否则 RLS 静默不生效）——缺一样拒绝启动，点名全部问题表
  并附修复 SQL。
- schemadoc 补 RLS 渲染（此前直接 unsupported 报错，租户域进不了
  schema 工作流）：策略三件套如实渲染进 db/schema/<表>.sql，策略被删/
  FORCE 被摘即漂移检查变红；未 ENABLE 的「装饰态」点名标注而非装作
  没有。
- 脚手架 -tenant 形态（与 -partitioned 互斥）：module.go 走 NewTenant +
  Setup 首行 VerifyTenantRLS；0001 基础迁移追加策略函数；0002 样例迁移
  （tenant_id 列 + 租户打头索引 + 三件套 + COMMENT）建真表照抄；生成
  仓库的 AGENTS/README 教 RLS 写法与数据库角色要求（非 superuser、
  NOBYPASSRLS）。
- 文档：DESIGN §5.5 租户隔离（三形态表 + 诚实标注的洞：未认证入口信
  头、superuser 绕过靠启动校验兜住）+ §7 两行；GUIDE §3.2 租户域章节
  （含逃生舱：跨租户批处理逐租户 callctx.With + Do；迁移内回填先回填
  后挂 policy）+ 鉴权章节租户身份小段 + §4 幂等键作用域示例改为
  callctx 取租户。

影响面：一处**行为变化**——authn 认证请求中 callctx.TenantID 由令牌
决定（头值被覆盖/清零）。既有「令牌无 tid + 依赖 X-Tenant-Id 头租户」
的部署升级后头不再生效，须在令牌里签发 tid 或改造为东西向内部调用；
其余纯加法，apidiff 相对 v0.6.0 零 incompatible，不生成 -tenant 域、
不挂 RLS 的仓库行为不变。0.x 期间号是节拍：这版改了一条既有语义并
新增框架面（租户子系统），值得每个多租户部署读一遍 GUIDE §3.2，故
minor 而非 patch。

## v0.6.0（2026-09-02）

权限抽象进框架：声明 / 绑定 / 判定 / step-up

为什么：给系统接鉴权时，每个域要各复制一份约 90 行的 JWT 验签 + 权限
判定样板，且设计上有两个结构性洞——端点绑码拼错要到运行时 403 才暴露
（绑定字符串不在任何校验视野里）；权限目录的完整性靠组合根记得手工
全量注入，漏了启动失败。这版把**机制**收进框架（声明收集、绑定校验、
判定矩阵、证明验签），**语义**留给可插拔的提供方域（角色模型、通配
匹配、令牌签发、MFA 挑战——如 rbac）：换提供方，业务域与框架代码
零改动。

这一版干了什么：

- 根包 permission.go（零第三方类型，守根包依赖纯净）：模块在 Register
  阶段用 `reg.Permissions` 声明权限码（迟到声明 panic，Setup 期汇总即被
  提供方消费）；`reg.PermissionDecls()` 输出全应用目录（提供方 Setup 期
  同步落库，组合根手工注入环节退役）；`reg.Require(code, h)` 端点绑码，
  判定矩阵统一在框架——401 UNAUTHENTICATED / 403 PERMISSION_DENIED /
  403 STEP_UP_REQUIRED；全部 Setup 之后校验**绑定 ⊆ 声明**，拼错的码
  在监听之前曝光并点名模块与码（★ 装配期硬失败）。
- Actor 主体快照：`{UserID, TenantID, Perms, StepUpAt}`。判定永远是
  集合包含——通配等匹配语义归提供方，在签发侧展开为精确码；权限变更
  随令牌过期生效，判定零远程调用、零每请求查库。
- 新 authn 包（机制件，引入 golang-jwt/v5）：`authn.Middleware(pub,
  issuer)` 验 Bearer 令牌与 X-Step-Up 证明——EdDSA 算法白名单（防算法
  混淆攻击）+ iss + exp 必查验签，注入 Actor。无 Authorization 头放行
  （判公开与否是 Require 的职责）；有头验不过 401——坏凭证是攻击不是
  匿名。claims 布局即框架与提供方之间的契约（iss/sub/exp/tid/perms；
  step-up 另有 purpose/iat，sub 须与访问令牌一致），照此签发即可写出
  第二个提供方。
- step-up 分工：提供方验挑战动作并签 step-up 令牌；框架验证明（签名/
  iss/sub/purpose/exp，取 iat）；Require 验策略（Challenge 标记 + 5 分钟
  新鲜度）。消费方是客户端：403 STEP_UP_REQUIRED → 完成 MFA → 带
  X-Step-Up 重试，无广播、无消费注册。
- apperr 补 `STEP_UP_REQUIRED` 码与 `Unauthenticated`/`PermissionDenied`
  构造捷径。
- bootstrap 两行接入：`AuthnPublicKey` / `AuthnIssuer`（配钥不配 iss
  启动报错——没有 iss 约束的验签会接受任何持私钥者签的令牌）。
- 脚手架两种域形态（普通/分区域）的 module.go 带权限声明样例与教学
  注释；DESIGN §5.4 设计节 + §7 约束表三行、GUIDE 新增鉴权接入章节
  （声明 → 绑码 → 组合根两行 → step-up 客户端流程 → 提供方契约）。

影响面：纯加法，apidiff 相对 v0.5.5 零 incompatible；不配置
AuthnPublicKey 的系统行为不变。0.x 期间号是节拍：这版是新框架面
（权限子系统），域仓库的接入方式（声明 + 绑码 + 组合根挂验签）值得
每个升级者读一遍 GUIDE 鉴权章节，故 minor 而非 patch。

## v0.5.5（2026-09-02）

分区域域 CI 解锁

为什么：rbac 是第一个分区域域（partitioned: true），它的 CI 首跑暴露了
共享 workflow（domain-ci.yml，经 @main 被全部域仓复用）里的两个死锁——
单 schema 域从未踩到，分区域域踩上就是永红，且域仓库侧无解。

这一版修了什么：

- `appkit schema -check` 对分区域域改为 ::notice 后退出 0。schema 文档
  对分区域域是「永远不可能启用」（没有单一 schema 可画），共享 CI 步骤
  对它硬失败等于让所有分区域域 CI 永红；与「未启用」同等处理。非 -check
  路径行为不变：明确拒绝并指向 introspect。
- domain-ci.yml 统一解析 APPKIT_TOOL（域仓 go.mod 钉的 appkit 版本，
  go.work 联调退 @main），四处 go run appkit 工具（check / sync --check /
  schema -check / appkit-lint）全部钉 @版本。不带版本会用域仓的 go.sum
  编译 appkit cmd，而 go mod tidy 会剥掉域仓 import 图之外的 sums——
  「appkit check 能跑」与「go.mod 整洁检查」两头必红一头。

影响面：分区域域 CI 从永红变可绿；单 schema 域行为不变。

## v0.5.4（2026-09-02）

真实客户端 IP 边缘解析 + MIT License

为什么：取真实客户端 IP 是限流、风控、审计的普遍前置需求。让各模块
各自解析 X-Forwarded-For，等于把信任决策（哪些代理网段可信）散落到
业务代码里——伪造头一路通行。信任决策必须在 HTTP 边缘做一次，
模块经 ctx 只读，不可能重算、也不可能被伪造头骗到。

这一版加了什么：

- `httpserver.ClientIP(trusted ...netip.Prefix)`：根中间件，在链上
  解析一次真实客户端 IP 存进 ctx。对端不在可信网段：直接用 TCP 对端
  地址，请求头一律不信；对端在可信网段：依次信 X-Client-IP、
  X-Forwarded-For 从右往左第一个不可信地址（可信代理逐跳追加，
  伪造注入永远在最左，走不到答案）；全链可信时取最左。零个可信
  网段 = 永远用对端，是安全默认：直连部署直接可用，前面有代理时
  组合根把网段配上。
- `callctx.WithClientIP` / `callctx.ClientIP`：ctx 内存取。刻意不进
  Meta 白名单——防火墙剥掉它是有意为之：下游域看到的「对端 IP」
  是上一跳地址，与「原始客户端 IP」语义不同；真有跨边界需求
  （审计链路把起点 IP 带进异步事件）时业务可自行写入 Event.Meta。
- MIT License：repo 已从 private 翻为 public，公开前先定授权——
  无 license 的公开代码在法律上不可被使用。

纯加法，apidiff 相对 v0.5.3 零 incompatible。

## v0.5.3（2026-09-01）

分区域域（partitioned domain）：一套代码、N 份数据分区，schema 由调用方确定

为什么：psp 的商户/运营/代理商是三套独立用户体系，要共用同一份 rbac 域代码，
但数据要强隔离——体系 A 的查询根本看不到体系 B 的表，漏过滤的失败形态是
「表不存在」而不是「数据泄露」。此前 schema 名烧死在迁移文件、const Schema、
sqlc 前缀与 .appkit.yml 四处，运行时无法改。

这一版加了什么：

- `pgtx.NewRouted(pool, route)`：路由 Transactor。每次 Do 开启事务后调用
  route（通常从 callctx.Meta.TenantID 查组合根注入的分区映射）并
  SET LOCAL search_path；事务结束自动还原，连接归还池时不带走设置。
  查无分区即回滚失败，绝不静默落到默认 search_path。
- `outbox` / `idem` / `audit` 各加 `MigrationSQLBare()`：无 schema 前缀的
  基础设施表 DDL，供分区域域的迁移使用；带前缀版不变，两版列定义一致。
- `pgmigrate`：应用每个迁移文件前 SET LOCAL search_path 到该 set 的
  schema——同一份无前缀 FS 可注册到 N 个分区（reg.Migrations 每分区一次），
  schema 不存在时自动建。存量带前缀迁移不受影响（显式限定名不参与
  search_path 解析）。新分区 = 组合根映射加一条 + 重启，零代码零手写 SQL。
- `appkit new domain <name> -partitioned`：生成无前缀世界骨架——专用 module
  模板（Options.Schemas 注入、路由 Transactor、routed Publisher、每分区
  outbox relay）、无前缀基础迁移、`.appkit.yml` 写 `partitioned: true`。
- 分区映射的定义放组合根自己的配置文件（koanf 支持 map[string]string），
  经 module.Options.Schemas 注入——框架不暗读全局配置。
- `archcheck`：partitioned 域的 SQL 前缀规则翻转，任何 schema 前缀都是违规；
  与 sqlc 编译器的「带前缀/无前缀两个世界各自封闭」互为冗余，跨域访问的
  静态保证从前缀扫描转移为编译解析，强度不降级。
- `appkit schema` 对分区域域明确报错暂不支持（分区映射由组合根注入，域仓库
  无从枚举），已在 DESIGN §7 记 ✗ 待补。

硬纪律：分区域的查询必须经 tx.Do——事务外 pgtx.From 落在默认 search_path
上，无前缀表不存在即报错（失败响亮，不静默读写错误分区）。

兼容性：公开 API 纯新增（NewRouted、三个 MigrationSQLBare、
ruleset.AppConfig.Partitioned），apidiff 相对 v0.5.2 零 incompatible；
Transactor 保持可比较（路由函数收在指针后）。既有单 schema 域零感知，
不需要任何改动。

详见 docs/DESIGN.md §8「分区域域」与 docs/GUIDE.md §3.1。

## v0.5.2（2026-09-01）

v0.5.2: 契约流水线落地——contract.yaml 一次生成五件套，零破坏性、零必做动作

这版全是纯加法：apidiff 相对 v0.5.1 零 incompatible，已有代码的默认行为
一概未动，升级不需要任何动作。

★ appkit gen contract：契约包的创作入口从「接口手写 + gen wrap」换成
contract.yaml 先行（与 events.yaml 同风格的 yaml 事实源），一次产出
五份生成物——service.gen.go（Service 接口 + 传值 DTO）、wrap.gen.go
（进程内 wrapper，复用既有 wrap 链路）、client.gen.go（HTTP client，
实现同一接口）、server.gen.go（NewHTTPHandler）、openapi.yaml
（OpenAPI 3.1 派生导出，供文档与 oasdiff 门禁）。DESIGN §3 的方向
就此反转并记录在案：契约的核心语义（粗粒度方法形态、幂等声明、
错误身份 = 错误码）在 OpenAPI 里只能靠扩展字段旁挂，所以事实是
contract.yaml → OpenAPI，不是反过来。

生成 client 焊掉了两种静默失效形态：NewClient 复制传入的
http.Client 并焊上 callctx.Transport（忘了装 Transport 的形态不
存在）；标了 idempotent 的方法对可用性故障做有界重试（3 次、
100ms 起步线性退避，遇 ctx 取消立即收手）。生成 server 的 serve
兜底把请求头里的 callctx 合并回 ctx——裸挂 handler 不经
httpserver 中间件也不丢元数据，挂在中间件后面时是幂等重放。

终证在 internal/gen/genfixture：同一份 contract.yaml 的本地
wrapper 与「生成 client 打生成 server」的真 HTTP 回环，过同一批
apptest.Conform 用例——「部署形态是启动参数」在生成物上成立。
examples/greeter 的 greetapi 已改为全生成，是这条链路的最小实例。

另有两件小事：pprof 排障端点收进配置开关（默认关闭，开了才挂
/debug/pprof）；make tag 现在同时打 lint/vX.Y.Z 路标——lint 是
嵌套 module，下游以伪版本引用时需要同节拍的路标 tag。

## v0.5.1（2026-08-31）

v0.5.1: 三个安静的注入口——池选项透传、死信放回、测试样板收敛

- bootstrap：Options.PoolOptions 透传给生产连接池。域要给池装 otelpgx
  tracer 或会话级 GUC（statement_timeout 等）时，此前只能整个自建池
  绕开 bootstrap——迁移/outbox/幂等装配全部重写一遍；现在
  pgtx.PoolOption 直接挂在 Options 上，例外路径消失。
- outbox：死信有了恢复通道。relay 重试达上限（failed_at 置位）的事件
  原先没有任何出路，只能手写 SQL 改表；outbox.DeadLetters 与
  `appkit outbox` 子命令补上「列出失败原因 → 修好消费方 → 按事件 ID
  （或 -all）放回」，attempts 归零、立即到期，bug 没修好则按完整
  重试预算再次死信，放回只动死信态的行。
- 测试：「env 守卫 + 随机 schema + DROP CASCADE」七处样板收进
  internal/dbtest，标识符转义统一 pgx.Identifier。

零默认行为变更，纯加法与内部收敛，故 patch（分寸见 AGENTS.md 发版节）。

## v0.5.0（2026-08-31）

v0.5.0: 金额边界焊死——decimal 持久化、decjson 机检、幂等指纹可注入

三件事一条线：金额/幂等在边界上的字节形态不再是约定。

money：NUMERIC 持久化走 decimal.Decimal（脚手架 sqlc 全局 override），
Money 定位领域值对象不落库；币种放宽 3-6 位（USDT/USDC/WBTC）；
ParseCanonical 入站只收规范形态（拒 "+80"/"080"/"8e1"/负零）；
pgxmoney 标记 Deprecated。

lint：decjson 检查器——decimal 类型禁止上 JSON 面；appkit-lint 正式接进
域仓库 make lint 与 CI（版本随 go.mod 钉的 appkit 走）。

idem：WithCanonicalizer 让领域规范化口径接进中间件指纹，"80"/"80.00"
的重试拿到回放而非 422；WithKeyScope 作用域键隔离键空间（跨作用域碰撞
不可拼造），替代手拼 "{tenant}:" 前缀。

全部为加法：apidiff 相对 v0.4.0 零 incompatible。

## v0.4.0（2026-08-31）

v0.4.0: schema 设计从「在脑子里重放迁移历史」变成一份可 review 的生成物

迁移是不可变的追加日志，一张表的真实形状散在 N 个文件里：0003 建表、0007 加列、
0012 改默认值。这个版本新增 appkit schema，把它捞出来。

把 db/migrations 应用到一次性临时库（复用生产的 pgmigrate.Runner）再读回
pg_catalog，产出：

  db/SCHEMA.md          表清单 + 按外键连通分量分组的 Mermaid ER 图（人的入口）
  db/schema/<表>.sql    DDL 形态（agent 写迁移时 grep）
  db/schema/<表>.md     表格 + 反向引用 + 1 跳邻域图（人 review 时读）
  db/schema/_appkit/    框架表隔离，不进业务 ER 图

产出是 db/migrations 的纯函数，与本地库被谁手工 ALTER 过无关；换一台 Postgres
实例重跑 -check 零漂移。渲染不了的特性（分区、生成列、RLS、继承、排他约束…）
点名报错，绝不静默输出残缺 DDL——有人会读它并当真。

框架自己的四张基础设施表补上 COMMENT ON TABLE，并加了从 pg_catalog 读回来验的
机检。缺说明的表在 db/SCHEMA.md 里标 ⚠，框架得先守自己立的规矩。

公开 API 无签名变化，apidiff 相对 v0.3.1 零 incompatible。升级后既有代码无需
改动。

CI 那一步是自动的：domain-ci.yml 经 @main 共享，appkit schema -check 会随之
出现。但**启用门**让它在 db/SCHEMA.md 与 db/schema/ 都不存在时打一条 notice
后退出 0——所以什么都不做，CI 也不会变红。

想启用，注意 Makefile 与 .gitattributes 是 appkit new domain 的模板产物，
appkit sync 不管它们（sync 只物化 .golangci.yml / .go-arch-lint.yml /
.github/workflows/ci.yml），得手工补两处：

  # Makefile
  schema: dev-db
  	$(GO) run github.com/forgeplex/appkit/cmd/appkit schema -dsn '$(DEV_DB_URL)'

  # .gitattributes —— 生成物在 PR diff 里折叠，让「有人手改了它」更打眼
  db/SCHEMA.md             linguist-generated=true
  db/schema/**             linguist-generated=true

然后 make schema，提交产出。跑过这一次，drift check 就对该仓库永久转严。

产出禁止手改（有 drift check，缺失 / 内容漂移 / 删表后的残留都算）。改表结构
照旧新开迁移文件，建表时顺手写 COMMENT ON TABLE——表的用途属于 schema 设计，
写在迁移里才会跟着表一起演进。

## v0.3.1（2026-08-31）

fix: apptest 元数据传播检查不再多跑非幂等调用

## v0.3.0（2026-08-31）

v0.3.0: 出站 callctx 白名单从「纯约定」走到「装配一次 + 验得到」

两项新增能力，都是把 DESIGN §7 表末那条 ✗ 往左移：

- callctx.Transport：http.RoundTripper，装进 client 一次即可，出站请求自动
  带上白名单。漏点从「每个调用点」收敛到「一处装配」。Caller 做成显式字段，
  出站该写自己的服务名而不是透传上一跳。
- apptest.Binding.SeenMeta：填了它，Conform 就验得到白名单真的穿过了每一种
  绑定——那条走请求头，返回值里看不见。不比 Caller（出站改写它是对的）。

公开 API 仅新增，apidiff 零 incompatible。下游升级后无需改动既有代码；
要用新能力则：出站 client 装 Transport，契约测试的 Binding 填 SeenMeta。

## v0.2.2（2026-08-30）

v0.2.2: 规则集端到端测试——物化规则首次被真正消费

不改任何规则（规则本身在 v0.2.1 已修正），本版把那次事故的教训固化：

- ruleset 层结构测试：每个组件必须把自己列进 mayDependOn（零成本、常驻）
- scaffold 层端到端测试：生成带子包的域仓库，真跑钉版本的 golangci-lint
  与 go-arch-lint，既要求零误报、也要求已知违规必须被报出（opt-in，CI 常跑）
- make test-rules + CI 步骤 + AGENTS.md 验证清单

下游无需动作：公开 API 与规则模板与 v0.2.1 完全一致。

## v0.2.1（2026-08-30）

fix(ruleset): 让物化的 lint 规则容得下有子包的域

## v0.2.0（2026-08-30）

v0.2.0 —— 五项框架托底能力 + 物化规则真正在 CI 执行

相对 v0.1.1 全部为新增，apidiff 零 incompatible。

新增能力
- callctx：穿过 contract ctx 防火墙的元数据白名单（request/tenant/caller），
  HTTP 入站、契约调用、事件 meta 三条路径自动传播。
- Registry.Worker + job.Every：托管长驻任务与周期任务（advisory lock，多副本不重跑）。
- App.Migrate / -migrate / SkipMigrations：迁移施加时机变成部署决策。
- RED 指标自动埋点：契约调用、outbox 投递与死信、周期任务、DB 查询。
- apptest.Conform：同一批用例跑过 local 与 remote 绑定，证明拆分部署行为不变。
- bootstrap：收拢总线/迁移器/遥测装配，生成物里不再出现。

收紧
- contract.Call 进 fn 前查 ctx.Err()，已死的 ctx 返回 CodeUnavailable。

工具链
- domain-ci.yml 在规则集漂移检查之后真跑 golangci-lint 与 go-arch-lint；
  版本由 ruleset.GolangciLintVersion / ArchLintVersion 单点定义。

升级须知
下游域仓库需各跑一次 `appkit sync`：.golangci.yml 与 .go-arch-lint.yml 内容有变，
否则 CI 的漂移检查会红。

## v0.1.1（2026-08-30）

v0.1.1 —— AI agent 操作规程

生成的域仓库/组合仓库自带 AGENTS.md + CLAUDE.md：仓库地图、三条方向性约束、
加功能的固定六步、惯用法与完成的定义。appkit 仓库根部落一份维护者视角的规程。

公开 API 零变更（apidiff 相对 v0.1.0 零 incompatible）。

## v0.1.0（2026-08-30）

appkit v0.1.0：首个发布版本

稳定核心（Module/Registry/Provide/Resolve/Run，仅依赖标准库）、
数据面（tx/pgtx/money/pgmigrate/outbox/idem/audit）、契约边界（contract）、
工具链（doctor/new/sync/dev/check/gen + ruleset + appkit-lint）。
自此公开 API 按 SemVer 演进，CI apidiff 门禁保证向后兼容。

