# 受管应用完整规范（AI Agent 契约版）

本页是面向 **AI Agent** 的 v2 受管应用精确规范与可机检 YAML 范例（由 `internal/acceptance/managed_test.go` 直接解析校验）。
人类开发者快速阅读请看 [docs/APPLICATIONS.md](../APPLICATIONS.md)。

## 1. 基础操作：读取、创建与 Inbox

- 普通读写操作在域内声明，生成器产出 `gen/dto/`、`gen/http/`、`gen/operation/` 与装配入口；业务侧只在 `internal/<domain>/` 实现 `usecase_<op>.go` 及同名 `_test.go`。
- 写命令自动绑定受管事务 `*pgtx.Writer`、幂等占键/回放（`idem`）与同事务 Inbox/Outbox。

```yaml
version: 1
operations:
  - name: GetItem
    resource: catalog/v1/items
    action: read
    input: {id: path.id}
    output: [id, title]
    permission: catalog:read
  - name: CreateItem
    resource: catalog/v1/items
    action: create
    input: {id: body.key, title: body.title, code: query.code}
    output: [id, title]
    permission: catalog:create
    inbox: catalog.item.create.v1
```

## 2. 特殊执行语义（平台控制 / 认证挑战 / 外部变更 / 平台作用域）

### 平台即时控制与外部权威服务（`dispatch`）
- `action: dispatch` 不提供本地数据库写入器，先核验身份、范围与目标权限，再强制逐笔确认；拒绝缓存与自动重试。

```yaml
  - name: DispatchPause
    resource: catalog/v1/pauses
    action: dispatch
    scope: platform
    permission: catalog:manage
    confirmation: pause
    input: {reason: body.reason}
    output: [receipt]
    rules: {reason: {max_length: 200}, receipt: {max_length: 128}}
```

### 用户认证挑战（`handshake`）
- 仅供非嵌入式租户域使用；绑定实时用户会话并核对操作、主体与租户，不生成数据库写入器。

```yaml
- name: HandshakeStart
  resource: catalog/v1/starts
  action: handshake
  permission: catalog:manage
  input: {purpose: body.purpose}
  output: [challenge_id, challenge]
  rules: {purpose: {max_length: 32}, challenge_id: {max_length: 128}, challenge: {max_length: 128}}
- name: HandshakeFinish
  resource: catalog/v1/finishes
  action: handshake
  permission: catalog:manage
  input: {challenge_id: body.challenge_id, proof: body.proof}
  output: [confirmation_id]
  rules: {challenge_id: {max_length: 128}, proof: {max_length: 512, sensitive: true}, confirmation_id: {max_length: 128}}
```

### 外部服务持有结果的变更（`dispatch` + 敏感回执）
- 敏感回执要求必填 UUID 命令编号和有界字符串，生成类型整体脱敏，响应仅单次交付。

```yaml
- name: DispatchRecall
  resource: catalog/v1/recalls
  action: dispatch
  permission: catalog:manage
  confirmation: recall
  input: {shipment: body.shipment}
  output: [receipt]
  rules:
    shipment: {max_length: 128}
    receipt: {max_length: 128}
```

### 平台专属作用域（`scope: platform`）
- 固定为平台主体（空租户）；无目标写入共享表，声明 `tenantFrom` 时仅写入指定目标租户并要求额外代办权限。

```yaml
- name: ReadPipeline
  resource: catalog/v1/pipelines
  action: read
  scope: platform
  permission: catalog:inspect_pipeline
  input: {id: path.id}
  output: [status]
```

## 3. 域专有协议与存活探针

- 非普通 JSON 操作（文件流、导出、自定义协议）通过 `protocols` / `@protocol` 显式声明每条路由的 HTTP 方法、路径和访问策略；`Liveness` 固定公开 `GET /<domain>/ping`（204）。

```yaml
version: 1
operations: []
protocols:
  - name: Export
    routes:
      - pattern: GET /catalog/protocol/v1/items/{id}/export
        permission: catalog:export
  - name: Liveness
    unless: Headless
    routes: [{pattern: "GET /catalog/ping", public: true}]
```

## 4. 清单声明（`.appkit.yml` v2）

### Domain 清单（逐包授权）
- `packages` 必须精确到完整 Go 包路径；模块许可不授予包，包许可不自动装配服务。

```yaml
version: 2
kind: domain
domain: catalog
module: github.com/forgeplex/catalog
postgres: true
contracts: github.com/forgeplex/sample-contracts/go
packages:
  - path: github.com/forgeplex/sample-contracts/go/labels
  - path: github.com/forgeplex/domain-stock/contract/stockv1
    consumes:
      - {type: Service, name: primary, field: Stock}
      - {type: Service, name: backup, field: BackupStock, optional: true}
    remotes:
      - {type: Service, name: primary, config: west}
```

### System 清单（组合模块与远程绑定）
- 组合仓在 `modules` 声明已发布域根模块并在 `go.mod` 固定版本；远程调用的唯一凭据适配点是 `internal/remote/provider.go` 中的 `Lookup`。

```yaml
version: 2
kind: system
system: shop
module: github.com/forgeplex/shop
modules:
  - {path: github.com/forgeplex/catalog, postgres: true}
  - {path: github.com/forgeplex/domain-stock, postgres: true}
  - {path: github.com/forgeplex/labels}
```

### 当前身份投影（`action: current`）
- 不接受输入字段，按当前已验证身份投影可见字段并执行 `PermissionDecl.Authorize`。

```yaml
version: 1
operations:
  - name: ReadCurrent
    resource: shop/v1/session
    action: current
    input: {}
    output: [user_id]
    permission: shop:session
```

### 多程序 System（`applications`）
- 每个 `applications` 键对应一个独立可启动程序（生成 `cmd/<name>/main.go`），在相邻 `program.go` 提供宿主配置；详见 [docs/SYSTEM.md](../SYSTEM.md)。

```yaml
version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop:
    requestGuard: true
    exposure: {shop.ReadCurrent: {audience: user}}
  export: {mode: command}
adapters:
  composition: [internal/assembly]
  transport: [internal/web]
  storage: [internal/store]
  sql: [db/ddl]
```

## 5. 字段规则、外部能力调用、生命周期与 V2 RPC

### 标量校验规则（`rules`）
- 输入与输出同名字段共用同一条标量规则（`uuid`、`decimal`、`integer`、`utc`、`max_bytes` 等）；新项目优先直接在 `.appkit` DSL 使用 Go struct tag（见 [docs/DSL.md](../DSL.md)）。

```yaml
rules:
  id: {format: uuid}
  at: {format: utc}
  amount: {format: decimal, precision: 18, scale: 2, min: "0.01"}
  sequence: {format: integer, min: "0", max: "9007199254740993"}
  title: {min_length: 1, max_length: 50}
  phase: {enum: [pending, done]}
```

### 外部能力调用（`action: invoke`）
- 租户域的 `invoke` 复用本域 V2 请求和响应，生成固定 POST 路径和权限，拒绝继承事务。

```yaml
version: 1
operations:
  - name: InvokePreview
    resource: catalog/v1/previews
    action: invoke
    permission: catalog:invoke
```

### 聚合状态机生命周期（`state.yaml`）
- 在聚合 `aggregate.go` 同目录声明 `state.yaml`，约束合法状态与迁移边。

```yaml
axes:
  - {name: Order, initial: Open, codes: [Open, Done], terminal: [Done]}
  - {name: Shipment, initial: Held, codes: [Held, Sent], terminal: [Sent]}
steps:
  - {action: Finish, guard: Paid, from: [Open, Held], to: [Done, Sent]}
```

### V2 单次能力契约（`contract/<pkg>/contract.yaml`）
- 复用固定名称的 Go DTO，生成服务端、客户端与本地包装；拒绝自动重试，请求走 `wire.ReadInvocation` 严格解码。

```yaml
version: 2
package: catalogv2
system: catalog
types:
  - name: PreviewRequest
    fields: [{name: parts, type: "[]Part"}]
  - name: Part
    fields: [{name: text, type: string}]
  - name: PreviewResponse
    fields: [{name: summary, type: string}]
methods:
  - name: Preview
    path: /v2/preview
    doc: Generate a preview
    kind: unary
    internalRPC: service
    invokeMiB: 2
```

## 6. 嵌入式宿主的部署角色（Deployment Profiles）

- 通过 `deployments` 为同一套模块生成类型化的本地模块与远程构造器，按运行角色（`all` / `gateway` / `worker`）切换组合而无需手写分支装配。

```yaml
version: 2
kind: system
system: shop
module: github.com/forgeplex/shop
applications: {shop: {mode: embedded}}
adapters: {composition: [internal/assembly]}
modules:
- path: github.com/forgeplex/domain-users
- path: github.com/forgeplex/domain-orders
packages:
- path: github.com/forgeplex/domain-users/contract/users
- path: github.com/forgeplex/domain-orders/contract/orders
deployment:
  target: shop
  modules:
    - {path: github.com/forgeplex/domain-users, field: users, role: control}
    - {path: github.com/forgeplex/domain-orders, field: orders, role: worker}
  clients:
    - {package: github.com/forgeplex/domain-users/contract/users, field: users, type: ServiceV2}
    - {package: github.com/forgeplex/domain-orders/contract/orders, field: orders, type: ServiceV2}
```

## 7. Agent 执行与验证清单

```sh
appkit gen app -fmt -check
appkit gen app
appkit gen app -check -report json
appkit check -json
make verify
```

- 核对入口保护与业务中间件：路由匹配前保护用 `requestGuard`，路由/权限之后用 DSL `@middleware(...)`。
- 核对业务上下文与响应：通过 `AdmissionKey` 传递私有值、`SetResponseHeader` 写受限头、`AfterResponse` 观测结果。
- 禁止为绕过检查扩大 `exposure` 或权限上限；发现边界变更须走 [独立边界审批](../reference/SECURITY.md#独立边界批准boundary)。
