# 安全、服务认证、多租户与边界审批

本页汇总 AppKit 的三大安全与隔离机制：服务间认证（Service Auth）、多租户与 RLS 隔离、独立边界批准（Boundary）。

---

## 1. 服务间认证（Service Auth）

- **短期服务 JWT + 显式委托**：跨服务 RPC 调用使用短期签发的服务 JWT；禁止隐式透传终端用户凭证或绕过 `authn`。
- **接收端验签与权限**：`internalRPC` / `MountInternalService` 先验签、校验签发方与精确委托权限，再独立构造 `Actor` 并执行 `Require`；写操作按签发方、主体、租户与商户隔离幂等重放。
- **HTTPS 契约客户端**：出站客户端通过 `NewSecureHTTPClient` / `NewSecureClientV2` 创建，自动接入 `outbound.InstrumentTransport`（OTel 观测）与连接预算；远程凭据唯一适配点为 System 内的 `internal/remote/provider.go`（`Lookup`）。
- **用户令牌交换**：OIDC 验签器默认不保留原始凭证；仅配置同一 `SubjectExchange` 的身份适配器可在原请求内为当前用户交换下游令牌，拒绝服务主体、跨租户与已有事务。

---

## 2. 多租户隔离与数据库权限（Tenants & RLS）

### 租户上下文与运行时守卫
- **受保护租户入口**：开启 `tenant: true` 后，生成的 HTTP handler 调用 `appkit.RequireVerifiedTenant(ctx)` 强制校验已验证租户；Inbox 投递校验投递租户与记录范围一致。
- **平台与代办作用域**：
  - `scope: platform`：固定平台主体（空租户），无目标写入共享表；声明 `tenantFrom` 时写入指定目标租户并要求额外代办权限。
  - `tenantFrom.lookup`：由对象授权返回目标主键并纳入重放指纹。
  - `sharedWhen`：按二选一查询字段与额外权限决定写入租户表或共享表。
  - `tenantBatch`：多租户原子命令，同一事务内经 `BatchScope` 逐个切换作用域，禁止混用 `tenantFrom`/`sharedWhen`/公开/Inbox。

### 数据库最小权限与 RLS
- 每域在 `db/access.yaml` 声明应用角色所需表级权限，并通过 `appkit db-access verify` 与 `pgtx.VerifyRole` 在启动/迁移时核验。
- 表归属在 `.appkit.yml` 显式区分 `sharedTables`、`sharedRows` 与 `tenantChildren`；租户表强制配置 PostgreSQL RLS 策略，迁移由独立所有者角色执行，运行时应用角色只持有最小读写权限。
- 预检权限与 RLS 覆盖可执行：`appkit viz -lint`。

---

## 3. 独立边界批准（Boundary）

`appkit boundary` 用于在受保护的合并流程中对照 PR 基线与候选提交，防止未经审批的权限扩张或边界漂移。

### 哪些改动无需额外批准 vs 必须独立批准
- **自动放行**：用例与测试代码、既有权限下的普通新操作、普通 sqlc 查询生成物。
- **必须独立批准**：新增公开读取/入口、新增专有协议路由或 Inbox 订阅、修改已有路由的权限/`challenge`/适配器/`when`/`unless` 条件、变更 `.appkit.yml` / `.appkit-errors.json` / CI workflow 版本 / 远程适配器。

### 受信检查流程
1. 独立维护的必需工作流（`.github/workflows/boundary.yml`）通过组织级变量 `APPKIT_BOUNDARY_TOOL_SHA` 固定工具版本，仅静态解析文件，不执行候选仓库脚本。
2. 维护者复核规范化差异后，在受保护变量 `APPKIT_APPROVED_BOUNDARY` 写入本次差异摘要并重跑检查；仓库、基线提交、工具提交或边界状态任一变化都会使旧摘要失效。
3. 本地复现命令：

```sh
appkit boundary -repository "$REPO" -base "$BASE" -base-commit "$BASE_SHA" \
  -tool-commit "$TOOL_SHA" -candidate "$CANDIDATE"
```
