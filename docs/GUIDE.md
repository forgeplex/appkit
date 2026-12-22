# appkit 使用手册

> 以 SSO 的域划分为例。使用 v2 声明的项目从[受管应用开发](APPLICATIONS.md)开始。
> 所有应用必须迁到 v2。普通接口使用 operations，文件、流和签名回调按[专有协议](APPLICATIONS.md#需要专有协议的接口)装配。架构与检查强度见 [DESIGN.md](DESIGN.md)。

## 0. 你最终会得到什么

```
github.com/forgeplex/
├── sso-contracts        # 合约仓库：跨域接口 + DTO + 事件 + 错误码（唯一事实源）
├── identity             # 域仓库：用户与组织目录
├── authn                # 域仓库：认证、会话、令牌签发
├── clients              # 域仓库：接入应用（RP/OAuth client）注册
└── sso                  # 组合仓库：wiring + 配置 + 部署，零业务逻辑
```

同一个 sso 二进制：`-target=all` 是单体，`-target=authn` 是微服务——
部署形态是启动参数，不是架构决策。

## 1. 前置条件（私有仓库必读，跳过必翻车）

forgeplex 全部仓库是私有的。Go 工具链拉取私有模块需要**两件事都配好**，
缺一件就会得到两种典型报错：

```sh
# ① 让 go 跳过公共代理与校验库（否则 sum.golang.org 对私有模块必然 404）
go env -w GOPRIVATE='github.com/forgeplex/*'

# ② 让 git 对 forgeplex 走 SSH 而不是匿名 https
#   （否则 "fatal: could not read Username for 'https://github.com'"）
git config --global url."git@github.com:forgeplex/".insteadOf "https://github.com/forgeplex/"
```

CI 环境（无 SSH key）用令牌变体，二选一替代 ②：

```sh
# GitHub Actions 等：写 ~/.netrc
printf 'machine github.com\nlogin x-access-token\npassword %s\n' "$GITHUB_TOKEN" >> ~/.netrc
```

配完跑一次体检（每台新机器、每条新 CI 流水线都值得跑）：

```sh
appkit doctor
```

它会检查 Go 版本、GOPRIVATE 覆盖面、git 凭据、docker，以及——在仓库目录里——
是否处于 go.work 工作区（go.mod 尚未 require appkit 发版版本、或要联调本地
未发布改动时，编译**必须**在工作区内，否则 go 会去远程解析 appkit 版本）。
任何 ✗ 都附带可直接复制的修复命令。

**故障对照表：**

| 你看到的报错 | 缺了什么 |
|---|---|
| `reading https://sum.golang.org/lookup/...: 404 Not Found` | ① GOPRIVATE |
| `fatal: could not read Username for 'https://github.com'` | ② git SSH 重写 / 令牌 |
| `go: finding module for package github.com/forgeplex/appkit/...`（本地开发时） | 不在 go.work 工作区：仓库目录跑 `appkit dev` |

安装 CLI（appkit 自 v0.1.0 起按 SemVer 发版）：

```sh
go install github.com/forgeplex/appkit/cmd/appkit@latest
```

要用未发布的最新改动时才需要源码构建：`git clone` 后
`go build -o ~/bin/appkit ./cmd/appkit`。

本地数据库不用提前准备：域仓库骨架自带 `make dev-db`（一次性 docker Postgres，
端口 54329）与 `make run-db`。只有跑组合仓库或自建库时才需要自己起一个
Postgres——注意选端口前先确认没被占用（`lsof -iTCP:<端口> -sTCP:LISTEN`）。

## 2. 第一步：拆域（最重要的决定，先想清楚再敲命令）

一个域 = 一个仓库 = 一个 Go module = 一个独占的 Postgres schema。拆分依据：

- **有独立的业务不变量和数据属主**才算一个域，不是"按名词拆表"；
- **宁少勿多**：边界拿不准就先合并，appkit 的模块化让日后拆出去是机械工作，
  而拆错了合回来要跨仓库搬代码；
- 域之间只有两种交互：**同步契约调用**（可失败、须幂等）或 **outbox 事件**。
  如果你发现两个"域"之间需要共享事务或频繁互调，它们其实是一个域。

SSO 的合理起点是三个域：

| 域 | 职责 | 独立成域的理由 |
|---|---|---|
| `identity` | 用户/组织目录、凭据存储 | 数据属主清晰；可被未来其他系统复用 |
| `authn` | 登录、会话、OIDC/OAuth2 令牌签发 | 高频热路径，未来最可能独立扩容 |
| `clients` | 接入应用注册、redirect URI、密钥 | 低频管理面，变更节奏与 authn 完全不同 |

## 3. 第二步：生成域仓库

```sh
mkdir sso-system && cd sso-system
appkit new domain identity -dir identity   # -module 可自定义 module path，默认 github.com/forgeplex/<name>
appkit new domain authn    -dir authn
appkit new domain clients  -dir clients
```

`appkit new domain` 生成 v2 声明、应用文件、规则和 CI 入口。新域可用 `-no-db` 创建无库程序。

| 位置 | 谁来改 |
|---|---|
| `.appkit.yml` | 维护者声明域名、资源能力、契约包与实例。变更后刷新规则并审查边界差异 |
| `contract/<域名>.appkit` | [新域的类型、权限和操作](DSL.md)，用户 HTTP 入口由宿主在 `http/*.appkit` 绑定 |
| `contract/contract.yaml` | 已使用独立 YAML 契约的项目保留此源，与领域 DSL 互斥 |
| `internal/identity/` | 开发者按功能提供用例、输出类型、对象授权和消费方接口。Service 定义、输入与写入入口由框架生成 |
| `db/migrations/`、`db/queries/` | 开发者追加业务迁移和查询。基础迁移由 AppKit 生成 |
| `internal/postgres/` | 开发者实现查询和写入方法。框架提供只读回调与绑定的写执行器，sqlc 生成查询 |
| `cmd/`、域根入口、`internal/module/`、`internal/http/`、`internal/inbox/` | 框架生成。新增用例不手动挂载 |
| `config/` | 宿主环境配置，私密配置由运行环境提供 |

使用正式版 CLI 新建域仓库后，在本仓初始化依赖并提交 `go.mod` 和 `go.sum`。已有仓库检出后可直接验证。

```sh
cd identity
make gen
GOWORK=off go mod tidy  # 仅首次初始化或调整依赖后
make verify             # 检查架构、lint，分别测试根模块和已有嵌套契约
```

需要试跑时，`make run-minimal` 启动最小模式，`make run-db` 会通过 Docker 启动开发用 PostgreSQL。
只有主动联调未发布的代码才运行 `appkit dev`。此时 `make test` 使用当前工作区。
源码版 CLI 生成的域尚未固定 AppKit 版本，须先联调，待固定正式依赖后再做独立验证。

旧版域骨架没有 `verify` 目标时，执行 `make check && make lint && make test` 即可。
`appkit sync` 只刷新 lint/CI 配置，不覆盖业务仓的 Makefile 或 AGENTS.md。

### 三条方向性约束（写代码前记住，工具会替你把关）

1. `internal/identity` **零 infra import**——禁 pgx/gin/net/http；
2. **pgx/sqlc 只准出现在 `internal/postgres`**（cmd/ 与 internal/module 的装配代码除外）；
3. `internal/http`、`internal/inbox` **禁止 import `internal/postgres`**——必须经业务包接口。

违规不是靠自觉发现的：`appkit check` 和物化的 lint 在本地与 CI 都会拦下来。

### 3.1 变体：租户域（单 schema、行级隔离）

当**多个租户共享同一份数据模型**、量级单库可容时（大多数 SaaS 的订单/文档/
配置类域），用 `-tenant` 生成租户域：

```sh
appkit new domain docs -tenant -dir docs
```

这里全部租户共表，靠 `tenant_id` 和行级安全（RLS）在存储层隔开。
业务代码沿用同一套 Store 和 Writes 接口。SQL 带 schema 前缀。写入要求当前租户，
跨租户读取能力只用于经过授权的独立读取。

机制四件（生成物里都已就位，读懂即可，不必重写）：

1. **租户身份的来源唯一**：严格 HTTP 身份边界先删除 `X-Tenant-Id`、
   清空 ctx 的 tenant；`authn` 再把验过签的令牌 `tid` 焊进
   `callctx.From(ctx).TenantID`。无 `tid` 就保持空，网络请求无法用 unsigned
   header 补上。业务代码取租户只有一个入口：`callctx.From(ctx).TenantID`。
2. **事务自动带租户**：`pgtx.NewTenant(pool)` 的 `Do` 开事务后把租户身份落成
   事务级 GUC `app.tenant_id`（连接归池即净）。基础设施表（outbox/幂等/审计）
   无租户、不受影响。
3. **RLS 策略**：建租户表的迁移里，`tenant_id text NOT NULL` 列 + 以
   tenant_id 打头的索引 + `pgtx.TenantPolicySQL` 的输出（ENABLE + **FORCE** +
   隔离策略 + 读全部策略）——生成物 `db/migrations/0002_demo_notes.sql` 就是
   照抄模板。含义：SQL 里漏写租户 WHERE，只会**查不到**别的租户的行；把
   别家的 tenant_id 写进去，直接被拒。漏挂的表，服务启动时被
   `pgtx.VerifyTenantRLS` 点名拒绝（module.go 的 Setup，错误信息附修复 SQL）。
   输出可重复应用：升级 appkit 后在新迁移里对每张租户表再调一次
   `TenantScopeSQL` + `TenantPolicySQL` 即刷新（旧形态只有隔离策略的表，
   verify 会点名要求补）。策略**原样照抄，不手改**——见下面的严格校验。
4. **角色要求**：连接角色必须是**非 superuser 且不带 BYPASSRLS**——否则 RLS
   静默不生效，verify 同样会拦。一条 SQL 的事：

   ```sql
   CREATE ROLE docs_app LOGIN PASSWORD '...';
   GRANT USAGE ON SCHEMA docs TO docs_app;
   GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA docs TO docs_app;
   ```

**严格校验**：v0.19.0 起 `VerifyTenantRLS` 本身就是严格校验（与
`pgtx.VerifyTenantIsolation` 等价，两个名字是同一校验的别名）。它不再只按策略
名点检：同名策略被改成恒真、旁边另挂一条 PERMISSIVE 策略（同类策略取并集，
多一条就是放宽）、域里新建一张没有 `tenant_id` 的表——这三件都启动即拒。
v2 [租户域](APPLICATIONS.md#租户域的数据库验收)由生成器传入 `TenantTarget`，同时核验连接身份、列和索引。
以下示例仅供旧手写宿主维护既有的跨租户共用表。v2 不手改受管模块。

```go
// 旧宿主的 Setup
if err := pgtx.VerifyTenantRLS(ctx, m.opts.Pool, Schema,
    // 全部租户共用、故意不带 tenant_id 的表在这里显式列出。
    pgtx.TenantExempt("rates", "providers"),
); err != nil {
    return err
}
```

严格校验逐项校验、一次报全：

- **覆盖面**：schema 里每张表要么带 `tenant_id` 并挂全策略，要么列在
  `TenantExempt` 里。没有 `tenant_id` 的表不受 RLS 约束、任何查询都读得到
  全部行，所以「故意不隔离」必须写出来，否则与「忘了加列」无从分辨。appkit
  的基础设施表（outbox / inbox / 幂等 / 审计 / 迁移历史）不必列——按表名加
  核心列的结构识别，域自己建的同名表（比如一张装用户消息的 `inbox`）不算，
  照常要列；带 `tenant_id` 的表不能豁免；清单里出现不存在的表名同样报错。
- **策略定义**：两条策略必须是 `TenantPolicySQL` 的输出——命令、PERMISSIVE、
  TO PUBLIC、表达式、引用的函数就是本 schema 的上下文函数（按目录里的 OID
  认，不按名字认）。
- **没有额外的宽策略**：租户表上除这两条外不得再有 PERMISSIVE 策略；要额外
  收紧就建 RESTRICTIVE 策略，它只会收紧，允许。
- **上下文函数的定义**：`appkit_current_tenant()` / `appkit_read_all_tenants()`
  必须是 `TenantScopeSQL` 的输出。

存量域切过去**不需要补迁移**：v0.9.x 生成的裸调用写法（`tenant_id = f()`）
与当前的子查询包裹写法（`tenant_id = (SELECT f())`）都认，要做的只是把无
租户的业务表列进 `TenantExempt`。跑 `appkit tenant-exempts -dsn <连接串>`
生成候选清单初稿——判据与校验完全一致（带租户列的不进、结构相符的基础设施
表不进、与基础设施表同名但结构不符的进），人工确认后填入即可；第一次启动
的报错也会把它们逐张点出来。想顺手拿到子查询包裹的好处（策略条件落成逐行
过滤时不再逐行调 plpgsql），在新迁移里对每张租户表重跑一次 `TenantPolicySQL`。

唯一认可的手写改动：某张表不该参与读全部模式（凭据、密文，连平台运营也
不该跨租户读），把它的读全部策略写成恒假——这是收紧，严格校验放行：

```sql
DROP POLICY IF EXISTS tenant_isolation_read_all ON "docs"."credentials";
CREATE POLICY tenant_isolation_read_all ON "docs"."credentials" FOR SELECT
    USING (false);
```

边界：两个校验都只在启动期看一眼目录，启动之后再改策略要到下次启动才
发现；原生分区表的父表与每个分区各自需要策略；视图不在校验视野内。

**嵌套事务的范围固定**：最外层 `pgtx.Do` 确定 tenant 模式、tenant ID、
read-all 与实际路由 schema，内层只能沿用同一范围和原 callback ctx。
内层切换 tenant/schema、切换普通/隔离事务模式或替换事务句柄会在开启 savepoint
前拒绝，外层可以处理该错误后继续。不同 Transactor 的同范围嵌套仍可用。
不要手工 `tx.With(ctx, rawPgxTx)` 后调用 `pgtx.Do`：无法验证的外部事务会被拒绝，
应改为让最外层 `pgtx.Do` 创建事务。需要切租户时，结束当前事务后再开新事务。
此守卫防止框架嵌套误用；它不阻止受信代码直接执行 `SET LOCAL` SQL。

跨租户读取要求领域先核验专用权限。受管 GET 在用例内将读取标记交给 Store，
由适配器使用 `s.read` 和同一 Context 查询。标记不经契约防火墙或事件传播。

```go
func (s *Service) AllOrders(ctx context.Context, in AllOrdersInput) (AllOrdersOutput, error) {
    // 对应操作声明 permission 为 order:read_all，并在这里完成必要的对象授权。
    return s.store.AllOrders(tx.WithReadAllTenants(ctx), in)
}
```

受管租户写入必须有唯一的当前租户。`Atomic` 不接受跨租户读取标记，跨租户批处理
需逐租户验证身份并单独提交。旧仓原有的 `Do` 行为保留。

schema 文档支持本形态：RLS 如实渲染进 `db/schema/<表>.sql`，策略被删或
FORCE 被摘，CI 漂移检查跟着变红。租户模型本身（层级、生命周期、目录表）
是业务语义，归各域与 rbac/identity——框架只管「身份从哪来、存储怎么隔」。

两种形态怎么选：域本身就是独占的 → 默认；租户共模型、量级可容 → `-tenant`。
需要跨平台/跨实体物理隔离时，通过独立部署实例与独立数据库承担，不再在同一进程内用
SaaS schema partition 路由。多个 `-tenant` 域怎么拼成「运营平台 + 多商户」的完整系统
（租户身份分层、跨租户管理、组合根拆分），见进阶教程
[TENANTS.md](TENANTS.md)。

## 4. 第三步：写第一个用例

自由命名的字符串标签可以在操作的 `rules` 中声明 `labels: {string_map_bytes: 4096}`。
生成类型为 `map[string]string`，上限取 1 到 65536，按解码后所有键和值的 UTF-8 字节总和计算。
允许空字符串和空对象。拒绝重复键、NUL、null、非字符串值及超限内容。顶层正文输入可加
`optional: true`，省略时为 nil，显式传入 `{}` 则保留空字典。OpenAPI 的
`x-appkit-string-map-bytes` 记录上限，服务端执行最终校验。业务字段和身份仍须独立声明，
禁止通过标签传入权限、身份或代替结构化请求。

新建 `identity` 域后，按[领域与宿主示例](DSL.md)在 `contract/identity.appkit` 声明 `GetUser`，在宿主的 `http/*.appkit` 绑定路径
`GET /identity/v1/users/{id}`，权限为 `identity:read`。运行 `make add OPERATION=GetUser`，在 `internal/identity/usecase_getuser.go`
补齐读取实现和 `AuthorizeGetUser`。用例从本域 `Store` 查询，按当前身份判断能否查看该用户。

新建 CreateUser 时运行 `make add OPERATION=CreateUser`，补齐 usecase_createuser.go 和对应测试。框架生成写入入口，业务实现 `AuthorizeCreateUser` 和
`createUser(ctx, w, in)`。授权在回放前执行。写入时从受管的 `Writes` 调用持久化方法，
对应实现通过 `sqlc.New(w.db)` 使用当前事务。在同一事务中保护业务唯一性、写入结果、记录审计和事件。
身份数据和密码摘要不进入公开响应。完整的一读、一写、一次事件投递示例见
[受管应用开发](APPLICATIONS.md#一个读取和一个创建操作)。

```sh
make gen
make verify
```

改迁移后还要更新 schema 文档，见下一节。
模块配置总线时，Outbox relay 在提交后投递已记录的事件。业务是否需要发事件由领域测试确认。
达到重试上限的事件进入死信。修复消费方后由运维核对并重投。

```sh
appkit outbox -schema <域> -dsn <...>          # 列出死信：ID、失败原因、失败时间
appkit outbox -schema <域> -dsn <...> <ID>…    # 按事件 ID 放回（-all 全放）
```

敏感变更由持久化适配器调用 `audit.Record(ctx, w.db, schema, entry)`。
金额的 NUMERIC 列由 sqlc 映射为 `decimal.Decimal`。领域层需要币种与金额时使用 `money.Money`，
数据库另列存币种，JSON 边界用字符串。

### 4.1 看清整个域的 schema（`make schema`）

迁移是不可变的追加日志，所以一张表的真实形状会散落在 `0003` 建表、`0007` 加列、
`0012` 改默认值里。想知道"这个域现在长什么样"，不该靠在脑子里重放整条历史。

```sh
make schema      # = appkit schema -dsn "$DEV_DB_URL"（需 docker，会先起开发库）
```

它把 `db/migrations` 应用到一个**一次性临时库**（用的就是服务启动时的那个迁移
runner），读回 catalog，然后删库。开发库本身不受影响，产出是 `db/migrations` 的
纯函数——和你本地有没有手工 `ALTER` 过无关。产出这些：

```
db/SCHEMA.md              总览：表清单 + 按外键分簇的 ER 图     ← 人的入口
db/schema/users.sql       DDL 形态                              ← 写迁移前先读它
db/schema/users.md        表格 + 反向引用 + 一跳邻域图          ← review 时读
db/schema/_appkit/        outbox/inbox/幂等/审计等框架表，隔离摆放
```

等 identity 长出 credentials 与 login_attempts，`db/SCHEMA.md` 的正文是这样：

````markdown
## 表清单

| 表 | 列 | 说明 |
| --- | --- | --- |
| [`credentials`](schema/credentials.md) | 5 | 一个用户可以挂多种凭据；secret 按 kind 解释。 |
| [`login_attempts`](schema/login_attempts.md) | 4 | ⚠ 缺说明 |
| [`users`](schema/users.md) | 4 | 登录主体：email 唯一，密码只存 argon2id 摘要。 |

## 关系图

### 簇 1 · 3 张表

```mermaid
erDiagram
    users ||--o{ credentials : "user_id"
    users ||--o{ login_attempts : "user_id"
```

## 枚举类型

| 类型 | 取值 |
| --- | --- |
| `credential_kind` | `password` · `totp` · `webauthn` |
````

三件事值得注意：

- **⚠ 缺说明** 是 `login_attempts` 的建表迁移里漏了 `COMMENT ON TABLE`。这是软约束：
  只标注、不阻断 CI（存量仓库不会因此突然变红），但 review 时看得见。
- **上百张表怎么看**：全局图按外键连通分量分簇，一簇一张；某一簇仍然挤到看不动时，
  点表名进它自己的页面看**一跳邻域图**（该表 + 直接外键邻居）。
- 图是 **Mermaid**：GitHub 原生渲染，且在 git diff 里读得懂——PNG 做不到这一点。

每张表的 `.sql` 是完整 DDL，给写下一个迁移的人（和 agent）读：

```sql
-- db/schema/credentials.sql
-- Code generated by appkit schema. DO NOT EDIT.
-- 一个用户可以挂多种凭据；secret 按 kind 解释。
CREATE TABLE identity.credentials (
    id         bigint                   GENERATED ALWAYS AS IDENTITY NOT NULL,
    user_id    uuid                     NOT NULL,
    kind       identity.credential_kind NOT NULL,
    secret     bytea                    NOT NULL,
    created_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT credentials_pkey PRIMARY KEY (id),
    CONSTRAINT credentials_user_id_fkey FOREIGN KEY (user_id) REFERENCES identity.users(id)
);

CREATE INDEX credentials_user_idx ON identity.credentials USING btree (user_id);

COMMENT ON TABLE identity.credentials IS '一个用户可以挂多种凭据；secret 按 kind 解释。';
COMMENT ON COLUMN identity.credentials.secret IS '密文，明文永不落库。';
```

**产出禁手改**：`appkit schema -check` 在 CI 里比对，缺文件、被手改、以及删表之后
残留的陈旧文件都算漂移。文档展示表级 RLS、FORCE 和策略、排他约束以及生成列的表达式与存储方式。

单层原生分区按逻辑表生成文档和 ER 图。父表的 SQL 保留 `PARTITION BY` 和分区键。
按日创建或回收物理分区不会改变文档。子分区的边界、索引、约束和策略需要单独核验，
尤其要逐个检查子分区的租户隔离。回放父表 SQL 不会创建可供写入的物理分区。
多级分区、跨 schema 分区和普通表继承会触发错误，命令会指出具体的表。

PostgreSQL 域的 CI 每次都在临时库里回放迁移。表结构文档可选。
`db/SCHEMA.md` 或 `db/schema/` 中任一存在就会核对整套文档。两者均不存在时只验迁移回放。
需要先审查再改文件时，使用 `appkit plan schema -allow-temp-db`，`-timeout 2m`
控制回放期限；流程与可信 SQL/临时库权限边界见 [AGENT_WORKFLOW.md](AGENT_WORKFLOW.md)。

启用之后，缺 `COMMENT ON TABLE` 的业务表有两处会被点名：生成文档里的 ⚠ 缺说明，
以及 CI 里 `appkit schema -check` 逐表打的 `::warning` 注解（GitHub 摘要与 PR
里可见，但不阻断合并）——两处用的是同一条谓词，标了 ⚠ 的就是被注解的。

## 5. 第四步：契约仓库（域间协作的唯一通道）

域仓库**永不互相 require**（`appkit check` 第一条就查这个）。authn 要校验
identity 的凭据？两边共同依赖合约仓库：

```sh
mkdir sso-contracts && cd sso-contracts && go mod init github.com/forgeplex/sso-contracts/go
mkdir identityv1
```

**域的每个发布包只维护一份声明。** 新域的普通业务操作在 `contract/*.appkit` 声明。已有独立 YAML 契约的项目在 `contract/contract.yaml` 声明操作与协议。
独立 RPC、流和纯类型包使用 `contract/<包名>/contract.yaml`，包名与目录一致。
`api` 和 `catalog` 由框架保留。域根目录执行 `appkit gen app` 即可生成所有包，
`appkit gen app -check` 和 `appkit check` 核对受管产物。独立模块仍需单独运行测试。

从旧目录升级时，先备份并核对旧生成物，把同包 codes.yaml 的 codes 列表改名为 errors，
把 events.yaml 的 events 列表一并放入 version 1 的 contract.yaml。移出旧声明及旧生成物，
保留手写辅助代码。新工具按文件路径与内容摘要保护修改，拒绝直接覆盖旧文件。
移除 Makefile 中逐包生成和比对的命令。

完整的单次调用契约生成五份基础文件——`service.gen.go`（Service
接口 + 传值 DTO）、`wrap.gen.go`（进程内 wrapper）、`client.gen.go`（HTTP
client，实现同一接口）、`server.gen.go`（`NewHTTPHandler`）、`openapi.yaml`
（派生导出，用于文档和调用核验）：

```yaml
# contract/identityv1/contract.yaml
version: 1
package: identityv1
system: identity
errors:
  - { code: IDENTITY_USER_NOT_FOUND, status: 404, message: user not found }
  - { code: IDENTITY_INVALID_CREDENTIAL, status: 401, message: invalid credential }
events:
  - name: UserCreated
    topic: identity.user.created.v1
    fields:
      - { name: user_id, type: string, required: true }
      - { name: email, type: string, required: true }
methods:
  - name: VerifyCredential
    path: /verify-credential
    doc: 校验用户凭据；凭据错误返回 IDENTITY_INVALID_CREDENTIAL。
    idempotent: true
    request:
      - { name: email,    type: string, required: true }
      - { name: password, type: string, required: true }
    response:
      - { name: user_id, type: string }
      - { name: ok,      type: bool }
```

```sh
appkit gen app
appkit gen app -check
```

方法形态被钉死在"ctx + 至多一个请求 DTO → 至多一个响应 + error"的粗粒度上
（空 request 即无参，空 response 即仅 error）——契约按网络边界设计
（DESIGN §5.3）。`idempotent: true` 的方法，生成 client 会对可用性故障做
有界重试；`doc` 必填——契约是给别的团队读的。

在 version 1 的 contract.yaml 顶层声明 errors 和 events，生成同包的 contract_errors.gen.go 与 contract_events.gen.go。错误状态码限定在 400 至 599，事件名称和主题分别唯一。没有服务方法时仅生成声明对应的文件。删除声明后再次生成会清理相应受管文件，缺少生成标记时拒绝删除。不要在同一个包中重复生成相同符号。

纯类型契约只需在 contract.yaml 中声明 version 1、package 和非空 types。省略 methods、mode 与 system，生成器只输出 types.gen.go。消费者直接引用该包，无需绑定 Service。生成和检查仍使用 gen app。

### 域探针

公开的 GET /<domain>/ping 只能绑定生成的探针。原有 Ping 适配器需要迁移。
仅检查进程存活的入口声明 Liveness，固定返回 204。需要检查依赖的入口声明 Readiness，
域的 *Service 实现 `Ping(context.Context) error`。生成代码从注册表取得该服务，
每次请求调用 Ping。成功返回 204，依赖失败返回 503 和不含内部细节的 problem+json。
未声明协议及内部 RPC 的独立域由框架自动选择探针，有 PostgreSQL 时检查依赖，无库时只判断存活。最小模式只报告存活。
显式声明时，两者都可用 `unless: Headless` 关闭，同一路径只能声明一次。

### 域内单次调用 RPC

具备受管协议装配的 PostgreSQL 域在 .appkit.yml 的 packages 中提供本域契约包的无名
Service（version 2 使用 ServiceV2）。要开放其中一个方法，在该方法的 path 旁显式写 `internalRPC: service`。
调用必须带已验证的服务身份。需要租户委托时写 `internalRPC: tenant`，签名租户必须非空、
与当前调用上下文一致，查询里的每一个 tenant 或 tenant_id 也必须匹配。宿主负责服务签名验证和委托授权。

V1 的 `mode: inprocess` 方法可直接声明本域 `permission`。例如在 `system: catalog` 下为删除方法声明 `permission: catalog:remove`。此模式禁止 `internalRPC`，不生成网络路由、客户端或 OpenAPI。进程内调用仍经过 WrapService，调用方须提供与租户和权限匹配的有效委托。新增、删除或更改权限都需要同步迁移调用方。

允许远程访问的受保护单次调用在 `internalRPC: tenant` 旁声明本域 `permission`，例如 `catalog:manage`。两版契约均由接收方生成的 WrapService 边界检查。远程调用和本地服务身份都需要接收方核验过的租户、有效期与权限。带商户限制的委托不能提升为租户权限。宿主在进程内适配已验证的 API 时，须核对该路由的方案、策略和作用域，将当前操作所需权限映射到同主体同租户的 Actor。使用 `authn.OIDCVerifier` 的请求中间件时，框架从已验证的访问令牌记录原始 exp。验签时钟容差不会延长委托期限，宿主仍须校验操作权限。只调用 Verify 返回 Actor 时不写入请求上下文。使用其他认证来源时，宿主适配器必须从已验证的凭据读取真实到期时间，并调用 `appkit.WithIdentityExpiry` 绑定到本次调用。缺失或过期时拒绝委托，调用截止时间不能晚于身份到期时间。仅有租户、调用方名称或用户 Actor 不足以获得操作权限。禁止将内部 RPC 的裸实现交给 HTTP 处理器。

省略 internalRPC 时，框架不会为这个方法挂载 HTTP 路由。只允许 version 1 的完整契约或 version 2 的 unary 方法使用。
升级时同时重新生成服务端和客户端。V1 和 V2 的单次调用请求仅接受一个 JSON 对象，
上限为 1 MiB、64 层。字段名与契约完全一致，拒绝未知字段、重复键、null 和尾随文档。
无请求参数的方法必须发送空正文。生成客户端省略请求中的 nil 切片字段（含共享类型），显式空切片编码为空数组。
响应中共享类型的 nil 切片仍为 null。格式错误统一返回
422 和 INVALID_ARGUMENT，不回显请求值。服务端仍需验证业务语义。

server_stream 与 bidi_stream 独立配置流控和连接生命周期，不能声明 internalRPC。
支持嵌入且发布单次调用的域，在模块 Options 增加 `RPCMux *appkit.EmbeddedRPC`。
独立运行时留空，通过 Registry 挂载。嵌入宿主用 `appkit.NewEmbeddedRPC(verifier.Middleware)`
创建一个内部入口，只传给本目标选中的域。宿主负责监听，必须在装配成功后才开始服务。
此时域仅挂载契约选中的单次调用，探针、公开路由和流式协议均不随之挂载。
宿主可以用 `appkit.Headless()` 关闭框架监听。域选项 `Headless: true` 表示该域完全
不挂载 HTTP，与传入 RPCMux 互斥。每次构造宿主都创建新的入口，装配失败后丢弃。
入口先清空传入的身份和未签名身份头，再执行宿主验签并检查服务身份，最后检查方法声明的租户委托。
运行 `appkit gen app` 后，框架挂载对应的精确 POST 路径，并从注册表取得已包装的 Service。
删除旧 protocols 中的重复声明、前缀路由和 ports.go 中手写的服务端绑定。
业务代码仍负责提供实现和对象授权。应用启动前检查工厂和路由冲突，签名验证需要运行时测试。

### Streaming Contract v2

V1 永远表示 Unary。需要描述流时使用 `version: 2`，每个方法必须显式声明
`kind: unary|server_stream|bidi_stream`。Streaming 接口单独生成为
`StreamingServiceV2`，不会向 V1 `Service` 增加方法。V2 产物使用独立文件名，
需要同时发布两种协议时分别声明在两个包中。原包切换版本会清理旧产物。

```yaml
version: 2
package: feedv2
system: feed
methods:
  - name: Watch
    path: /v2/watch
    doc: 按顺序返回更新。
    kind: server_stream
    request:
      - {name: topic, type: string, required: true}
    response:
      - {name: event_id, type: string}
      - {name: payload, type: string}
    cursor_field: event_id
    terminal_event: feed.completed
  - name: Chat
    path: /v2/chat
    doc: 双向传送消息。
    kind: bidi_stream
    request:
      - {name: text, type: string, required: true}
    response:
      - {name: text, type: string}
```

`server_stream` 的 `request` 是一次性命令，`response` 是事件 DTO；若无 `request`
字段，SSE 的 POST body 仍须发送 `{}`，而 Local opener 不带请求参数。`bidi_stream`
的 `request/response` 分别是客户端与服务端消息。`cursor_field` 只能引用
`response` 中的 string 字段，生成的 SSE adapter 会把它作为 opaque SSE `id`；
`terminal_event` 是应用拥有的稳定终态标识，框架不解释它，但兼容检查会拒绝修改。
Stream 方法不能声明 `idempotent`，框架不会自动重试流。

```sh
appkit gen app
appkit gen app -check
```

V2 会生成 `service_v2.gen.go`、`client_v2.gen.go`、`server_v2.gen.go` 和
`openapi_v2.yaml`。V2 Unary 有独立的 `ServiceV2`、HTTP client/server 与
`WrapServiceV2`；Server Stream 生成 Local opener、`New<Method>SSEHandlerV2`
和 `Dial<Method>SSEV2`，后者返回 `contract.ServerStream[httpserver.SSEEvent[Response]]`；
Bidi 生成 transport-neutral 接口、Local opener、`New<Method>WebSocketHandlerV2`
和 `Dial<Method>WebSocketV2`。OpenAPI 用 `x-appkit-call-shape` /
`x-appkit-stream` 扩展表达流形态；不生成 AsyncAPI。V1 五份生成文件与 OpenAPI
保持 API 与调用语义兼容；重新生成后 Unary client 自动接入共享出站观测。
V1 schema 仍拒绝 V2 流形态字段。

### Local 双向 Stream

`contract.OpenLocal` 是独立于 Unary `contract.Call` 的双向流入口；它不继承
Unary 的 5 秒默认超时。调用方必须明确给出最大时长、Close 等待预算和每个方向
的有界队列容量；`IdleTimeout: 0` 表示禁用 idle 检查，`QueueSize: 0` 表示发送端
与接收端 rendezvous、没有缓冲。`Send`、`Recv`、`CloseSend` 的操作 Context 只取消当前操作等待，
可在操作取消后重试；Open 使用的根 Context 或 `Close` 才结束整条流。

```go
import (
    "context"
    "errors"
    "io"
    "time"

    "github.com/forgeplex/appkit/contract"
)

type Request struct{ Text string }
type Reply struct{ Text string }

func streamGreeting(ctx context.Context) (retErr error) {
    stream, err := contract.OpenLocal(ctx, "greeter", "GreetStream",
        contract.StreamConfig{
            MaxDuration:  2 * time.Minute,
            IdleTimeout:  30 * time.Second,
            CloseTimeout: 3 * time.Second,
            QueueSize:    16,
        },
        func(streamCtx context.Context, peer contract.Stream[Reply, Request]) error {
            request, err := peer.Recv(streamCtx)
            if err != nil {
                return err
            }
            return peer.Send(streamCtx, Reply{Text: request.Text})
        },
    )
    if err != nil { return err } // 同步错误表示尚未建立 Stream
    defer func() { retErr = errors.Join(retErr, stream.Close()) }()

    if err := stream.Send(ctx, Request{Text: "hello"}); err != nil { return err }
    if err := stream.CloseSend(ctx); err != nil { return err }
    for {
        reply, err := stream.Recv(ctx)
        if errors.Is(err, io.EOF) { break }
        if err != nil { return err }
        _ = reply // 应用终态仍应是 Reply 等 DTO，不与 EOF 混同
    }
    return nil
}
```

建立后的生产错误会以稳定的 `*apperr.Error` 由 `Recv` 返回；正常结束是
`io.EOF`，不能把 EOF 当成业务终态。每条流最多一个并发 `Send` 和一个并发
`Recv`，两者可重叠；满队列会背压，不会丢弃事件。`contract/streamtest` 提供
可复用的 Adapter conformance suite；本地实现由 `OpenLocal` 驱动，secure WSS
Remote Client 也用同一 suite 验证跨传输语义。精确队列阻塞、进程内 error cause
链和远端 handler 的关闭预算由各 Transport 的专项测试验证。该 suite 不自动让
应用契约生成器支持 Streaming。按 ADR-0047 §8，Streaming 新 API 在被显式提升前
保持实验性；其他 API 的稳定面与支持候选政策见 [STABILITY.md](STABILITY.md)。

`contract.Call` 的 timeout 是协作式的：deadline 会传给实现，已经启动的同步
实现若忽略 ctx 仍可能迟到返回，框架不会强杀 goroutine。涉及写入时，超时后的
结果应按成功或未知结果处理，并用幂等键、查询或对账确认。

### 远程双向 Stream：WSS

V2 Bidi 的远程 Transport 使用 `httpserver` 子包；公开类型不会进入根包。
服务器必须把 `WebSocketHub` 注册为 Host `ManagedService`，这样 Host 才能停止
新连接、发送 GoingAway 并在关停预算耗尽时关闭 hijacked socket：
Hub 不提供可用于生产接入的隐式默认预算，必须显式设置连接数以及双向帧/字节速率和突发上限。
下面的数值仅用于展示配置方式，部署前应按实际负载与容量测试调整；`MaxConnections`
只约束这个 Hub，不是进程级或跨副本配额。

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
    WriteTimeout: 10 * time.Second,
    OriginPatterns: []string{"https://console.example.test"},
    Hub: hub,
}, chatService)
if err != nil { return err }
reg.MountAuthenticated("GET /v2/chat", handler)
```
`WebSocketConfig.MaxMessageBytes` 必须不大于 Inbound 和 Outbound 的 `ByteBurst`；超出时
handler 创建会 fail-fast。上例的 1 MiB `ByteBurst` 与 1 MiB `MaxMessageBytes` 相匹配。

按具体授权模型选择 `MountAuthenticated`、`MountPermission` 或
`MountInternalService`；认证和路由分类在 Upgrade 前执行。生成 Handler 默认从
已验签的 Actor / ServicePrincipal 重建身份，可通过 `IdentityResolver` 适配自定义
认证器。它不从 query、URL 参数或消息帧读取身份。跨 Origin 浏览器只允许显式
配置的 Origin pattern；缺少 Origin 的非浏览器客户端仍必须经过认证路由。
同源判断同时比较 scheme 与 host。若 TLS 在反向代理终止、appkit 收到的是明文
HTTP，请显式配置浏览器外部 Origin 的完整 scheme（例如 `https://console.example.test`）；
appkit 不信任任意 `X-Forwarded-Proto` 来推断外部 scheme。
认证主体保留在连接根 Context 中用于连接安全与到期管理；进入 Streaming Contract
实现时仍经过 `contract.OpenLocal` 的 Context Firewall，因此 Actor、ServicePrincipal
和任意 Context value 不会越过契约边界，只有 trace、deadline/cancellation 与白名单
`callctx.Meta` 会传递。不要把连接认证误当成跨模块身份委托。

服务客户端只接受 WSS，并通过现有 secure credential provider 在握手时获取一次
短期服务凭证：

```go
stream, err := chatv2.DialChatWebSocketV2(ctx, "wss://chat.example.test/v2/chat",
    httpserver.WebSocketConfig{
        Stream: contract.StreamConfig{
            MaxDuration: 10 * time.Minute, IdleTimeout: time.Minute,
            CloseTimeout: 5 * time.Second, QueueSize: 16,
        },
        MaxMessageBytes: 1 << 20, HandshakeTimeout: 5 * time.Second,
        WriteTimeout: 10 * time.Second,
    },
    contract.SecureClientOptions{Audience: "chat-service", Credentials: credentialProvider},
)
if err != nil { return err }
defer stream.Close()
```

凭证过期后不刷新；客户端或服务端已提供的 expiry 到期即停止应用帧收发并结束
连接。协议使用 `appkit.contract.bidi.v1` 子协议和 JSON text frame：`data` 携带
契约 DTO，客户端以 `half_close` 结束发送方向，服务端以 `end` 或仅含稳定错误码的
`error` 终结；Upgrade 前错误仍是 `application/problem+json`。队列按 Stream 的帧数
容量和单帧字节上限共同约束，满队列会阻塞适配器而不是丢帧。该 Transport 不提供
自动重连、cursor/replay、Session 或业务终态；调用方仍负责这些领域语义。

### HTTP Server Streaming：POST + SSE

`httpserver.NewSSEHandler` 把一次 JSON `POST` 和同一个响应中的 SSE 输出接到
`contract.OpenLocal`。它面向 `fetch` 等普通 HTTP 客户端，不兼容浏览器原生
`EventSource`，也不创建第二阶段的 GET 资源。请求体必须恰好包含一个 JSON 值，
大小受 `MaxRequestBodyBytes` 限制；输出按序列化后的 JSON 写入 `data` frame。

```go
import (
    "context"
    "time"

    "github.com/forgeplex/appkit"
    "github.com/forgeplex/appkit/contract"
    "github.com/forgeplex/appkit/httpserver"
)

type StreamRequest struct{ Prompt string }
type StreamEvent struct{ Text string }

func registerEventRoute(reg *appkit.Registry) error {
    streamHandler, err := httpserver.NewSSEHandler[StreamRequest, StreamEvent](
        httpserver.SSEConfig{
            System: "assistant",
            Method: "Generate",
            Stream: contract.StreamConfig{
                MaxDuration:  2 * time.Minute,
                IdleTimeout:  30 * time.Second,
                CloseTimeout: 3 * time.Second,
                QueueSize:    16,
            },
            MaxRequestBodyBytes: 1 << 20,
            WriteTimeout:        10 * time.Second,
            HeartbeatInterval:   15 * time.Second,
        },
        func(ctx context.Context, cursor string, peer contract.Stream[httpserver.SSEEvent[StreamEvent], StreamRequest]) error {
            request, err := peer.Recv(ctx)
            if err != nil {
                return err
            }
            // cursor 是原样透传的 Last-Event-ID；重放和 cursor 语义由应用实现。
            _ = cursor
            return peer.Send(ctx, httpserver.SSEEvent[StreamEvent]{
                ID:   "application-cursor-1",
                Data: StreamEvent{Text: request.Prompt},
            })
        },
    )
    if err != nil {
        return err
    }

    // 在 AppKit Module 的 Register/Setup 中使用分类路由；不要用裸 Mount。
    reg.MountAuthenticated("/events", streamHandler)
    return nil
}
```

路由仍经过 AppKit 的 identity boundary 与认证/权限守卫。`Last-Event-ID` 不由框架
解释、保存或 replay，事件 ID 也必须由应用提供。首个 SSE frame 提交前的错误仍是
`problem+json`；提交后只发送固定 `error` 事件，JSON data 仅含稳定错误码，不含
message、cause 或身份信息。正常 `io.EOF` 关闭响应，不生成错误事件；业务完成状态
应由应用 DTO 表达。

若要让错误方法也由 Adapter 返回结构化 `problem+json`，路由 pattern 使用路径形式
（如 `"/events"`），而不是 `"POST /events"`；后者会由 `http.ServeMux` 在进入
Adapter 前直接拒绝。

`Stream.QueueSize` 限制流内的有界事件队列，HTTP 写入受背压；单个 DTO 的尺寸仍应由
应用控制。`WriteTimeout` 是每个 frame 的写入预算，不改变普通 HTTP Server 的默认
60 秒超时。heartbeat 是不影响应用 idle 计时的 SSE 注释。响应会附加
`X-Accel-Buffering: no`，但部署时仍需检查每一层代理/网关是否缓冲并配置其 flush
策略。客户端断开会取消生产 Context；Host Shutdown 先 drain 在途请求，到达预算后
强制关闭。可运行的 API 形态示例见 `httpserver/sse_example_test.go`。

客户端使用 `httpserver.DialSecureSSE[Request, Event](ctx, address, cfg, secure, request)`，
生成契约则使用 `Dial<Method>SSEV2`。`address` 是完整 HTTPS 路由；`secure` 是与
Unary/WSS 共用的 `contract.SecureClientOptions`，服务凭证由 provider 提供。
`SSEClientConfig` 包含固定 `System`/`Method`、`Stream`、正数
`MaxRequestBodyBytes`/`MaxEventBytes` 和可选 `LastEventID`。例如：

```go
stream, err := httpserver.DialSecureSSE[StreamRequest, StreamEvent](
    ctx, endpoint,
    httpserver.SSEClientConfig{
        System: "feed", Method: "Watch",
        Stream: contract.StreamConfig{
            MaxDuration: 10 * time.Minute, IdleTimeout: time.Minute,
            CloseTimeout: time.Second, QueueSize: 4,
        },
        MaxRequestBodyBytes: 64 << 10, MaxEventBytes: 256 << 10,
        LastEventID: cursor,
    },
    secure, request,
)
if err != nil {
    return err
}
defer stream.Close()
for {
    event, err := stream.Recv(ctx)
    if errors.Is(err, io.EOF) {
        return nil
    }
    if err != nil {
        return err
    }
    consume(event.Data, event.ID)
}
```

`contract.ServerStream[T]` 只提供 `Recv/Close`；SSE 开流时只发送一次 JSON POST，
没有 `Send/CloseSend`。V2 无 request 字段的方法不带 `request` 参数，生成器自动发送
`{}`。WSS 保持 `contract.ClientStream[Send, Receive]` 的双向能力。
开流前错误同步返回；流建立后的 `error` 事件只恢复稳定错误码，远端 message 不进错误链。
逐次 `Recv` 的操作取消不关闭整条流，根取消或 `Close` 才关闭连接；客户端还限制
最大时长、应用 idle、关闭等待和凭证有效期。注释心跳不延长应用 idle。

解析器支持分行 JSON data、LF/CRLF/CR、注释和 opaque id；`MaxEventBytes` 限制包括
注释在内的每个事件块；以 CR 派发时允许紧随其后的一个 LF framing 字节，派发不会等待
该字节。无 id 的事件继承上一个 id，空 id 清除 cursor。只识别
AppKit 的默认 message 与 error 事件，不实现浏览器 EventSource、自动重连或 replay。
完整帧边界的 EOF 表示响应结束；未完成 data 帧或网络读取失败返回 `UNAVAILABLE`。
由于 wire 协议没有独立的完成标记，完整帧之后的干净断流不能证明业务完成，业务应使用
DTO 中的终态。共享一致性套件 `streamtest.VerifyServer` 覆盖 Local/SSE/WSS 的接收
能力，`streamtest.Verify` 单独覆盖 Local/WSS 双向能力。

普通 v2 域在 `.appkit.yml` 声明 `contracts: github.com/forgeplex/sso-contracts/go` 和
`packages[].path`。提供方用 `provides` 指明服务，消费方用 `consumes` 获得 `s.deps` 里的
类型化字段。包装器、依赖注册和解析均由框架生成。事务内发起跨域调用会返回 `TX_BOUNDARY`。
声明 `inbox` 时，去重记录与命令共用外层事务。详见[跨域调用与组合](APPLICATIONS.md#跨域调用与组合)。

### 给契约加一条一致性测试（`apptest`）

上面那句"进程内和远程语义一致"是框架的承诺，但**承诺归承诺，装配归装配**。
client 指向了错的环境、实现没走 `ProvideContract` 那条链路、领域错误在
problem+json 往返后换了码——这些都只在真正拆分部署的那天才炸，而那天你多半正在
救别的火。`apptest.Conform` 让同一批用例分别跑过两个绑定，当场比对。

测试写在**提供方的域仓库**里（这里是 identity）：只有它同时拿得到真实实现和真实
的 HTTP handler，把 client 指向 `httptest.Server` 就得到了一条真跑网络的绑定。

```go
func TestIdentityConformance(t *testing.T) {
    impl := identityv1.WrapService(newContractImpl(svc), 0)
    srv := httptest.NewServer(identityv1.NewHTTPHandler(impl))
    t.Cleanup(srv.Close)

    cli, err := identityv1.NewSecureClient(srv.URL, contract.SecureClientOptions{
        Audience:           "identity",
        AllowInsecureHTTP:  true, // 仅限测试 loopback
        CredentialProvider: testCredProvider,
    })
    if err != nil {
        t.Fatal(err)
    }

    apptest.Conform(t,
        []apptest.Binding[identityv1.Service]{
            {Name: "local", Service: impl},
            {Name: "remote", Service: cli},
        },
        []apptest.Case[identityv1.Service]{
            {Name: "凭据正确", Do: verify("a@b.c", "right"),
                Want: identityv1.VerifyCredentialReply{UserID: "u-1", OK: true},
                Idempotent: true},
            {Name: "凭据错误", Do: verify("a@b.c", "wrong"),
                WantCode: identityv1.CodeBadCredential},
        })
}

func verify(email, pw string) func(context.Context, identityv1.Service) (any, error) {
    return func(ctx context.Context, s identityv1.Service) (any, error) {
        return s.VerifyCredential(ctx, identityv1.VerifyCredentialRequest{Email: email, Password: pw})
    }
}
```

每条用例除了你写的期望，还自动附带四条不用写的断言：**返回值跨形态 DeepEqual**、
**事务内调用被拒**（`TX_BOUNDARY`）、**ctx 已取消时不落到实现上**（`UNAVAILABLE`）、
以及标了 `Idempotent` 的连调两次结果一致。少于两个绑定 `Conform` 直接失败——
只跑一个形态的不叫一致性测试。

## 6. 第五步：组合仓库

```sh
appkit new system sso -dir sso
cd sso
```

在 `go.mod` 固定各域已发布版本，在 `.appkit.yml` 声明模块和能力。此处三个域均使用 PostgreSQL。

```yaml
version: 2
kind: system
system: sso
module: github.com/forgeplex/sso
modules:
  - {path: github.com/forgeplex/identity, postgres: true}
  - {path: github.com/forgeplex/authn, postgres: true}
  - {path: github.com/forgeplex/clients, postgres: true}
```

```sh
make gen
GOWORK=off go mod tidy
make verify
```

`cmd/sso/main.go` 由框架生成。普通组合仓不能加入业务路由、SQL 或用例。需要多个程序或嵌入运行时的宿主请按[多程序宿主](APPLICATIONS.md#多程序宿主)声明程序和适配器。开发期联调未发布代码时再用
`appkit dev -root ..`。生产验证复用固定版本。装配远程服务见[跨域调用与组合](APPLICATIONS.md#跨域调用与组合)。

`-target=all` 启用全部选中模块。运行时缩小目标范围不会重编译程序。带库域的分进程投递依赖经过验证的
外部总线适配能力。当前受管模板提供进程内总线，缺少跨进程能力时保留启动拒绝。以下是框架集成方接入
Broker 时需要保持的生命周期。

持久化 Broker 应实现 `appkit.ManagedSubscriber`。框架在监听端口前调用 `Connect`，
以受管 Worker 运行 `Run` 消费循环，将 `Ready` 接入
`/readyz`；消费循环异常会触发整个应用关停。关停时保持消费循环存活，先用关停
预算执行 `Drain`（停止拉取并等待在途消费），随后取消并等待消费循环退出，最后
`Close` 连接；即使 `Connect` 部分初始化后失败也会执行 `Close`。生产者只有在 Broker 返回 durable ack 后才能让
`Publish` 成功；任何 nack、超时或断连都必须返回错误，使 outbox 保持未发布并重试。

投递语义仍是至少一次：发布成功只表示 Broker 已持久确认，不表示消费者业务已经
生效；消费端继续用 inbox 与业务唯一约束保证幂等生效。

#### 嵌入式 Host 与 ManagedService

若宿主只通过契约和事件使用一个域，在组合根用 `appkit.WithoutHTTP(domain.Module(opts))`
声明该模块的边界。宿主继续用同一个 App 管理依赖、迁移、订阅与关停，无需额外端口。
此选择覆盖该模块的默认路由、具名路由、Surface 中间件与 HTTP 认证方案，保留权限目录
和契约守卫。需要公开的路由及其认证方案由对外模块声明。若进程只提供具名 Surface
或完全没有 HTTP，再用 `appkit.Headless()` 关闭默认监听。其他模块在默认面挂路由仍会报错。


当 AppKit 运行在另一个进程或宿主内，而不是由它直接拥有 main 生命周期时，可用
`App.Start(ctx)`。它不注册 SIGINT/SIGTERM；`Start` 同步完成装配并等待所有受管服务
Ready 后返回 `*RunningApp`。传入 Context 同时覆盖启动期与运行期，取消会发起优雅
关停；调用方也可通过 `Shutdown(ctx)` 主动关停，`Wait()` 可安全重复或并发调用。
`Shutdown` 的 Context 限制关停预算；预算耗尽后它返回超时，但 Host 仍继续尝试后续
清理。`App` 是单次使用实例：`Run`、`Start`、`Migrate` 任一入口开始后都不能复用。

```go
host, err := app.Start(ctx) // ctx 取消会关停；Start 不接管 OS Signal
if err != nil {
    return err
}
return host.Wait() // 多个调用方可同时 Wait；显式关停可从其他协程调用 Shutdown
```

模块需要让 Host 同时拥有资源与服务循环时，在 Register 阶段声明
`Registry.ManagedService(name, policy, factory)`。Factory 在依赖解析和 Setup 后执行，
不应在构造时取得外部资源；资源在 `Start` 中创建，`Run` 执行循环，`Ready` 同时作为
启动门和运行期 readiness 检查。默认 `ServiceCritical`：Ready 后 Run 意外返回会触发
Host 关停；`ServiceOptional` 只记录退出错误，不自动重启，也不触发关停。关停顺序为
反序 Drain 全部服务、取消 Run Context、等待全部 Run 退出、反序 Close。Drain 期间
Run Context 仍有效；只要 Start 被调用过，即使 Start 返回错误也会 Close 一次。

简单任务继续用现有 `reg.Worker(name, run)`；仅当组件需要由 Host 统一管理资源、就绪、
Drain 和 Close 时才使用 ManagedService。它不替代 `ManagedSubscriber` 的 Broker 发布/
订阅语义。

### Bootstrap Core 与工作负载 Profile

`bootstrap.NewCore` 负责嵌入式宿主的资源生命周期。生成的独立服务入口统一使用 `entry.Main`。
宿主能力用 `ProfileOptions` 与
`Capabilities` 表达，不能通过放宽 `-minimal` 来启动生产 Headless：

```go
func runEmbedded(ctx context.Context) error {
    core, err := bootstrap.NewCore(ctx, bootstrap.ProfileOptions{
        Service: "relay",
        Modules: func(bootstrap.ProfileDeps) ([]appkit.Module, error) {
            return []appkit.Module{relay.Module()}, nil
        },
        // 零值表示无业务 HTTP、PostgreSQL、Bus 和迁移能力。
    })
    if err != nil {
        return err
    }
    running, err := core.Start(ctx) // Embedded：调用方管理 Host；不接管 OS Signal
    if err != nil {
        return err
    }
    return running.Wait()
}
```

入口边界：

- `core.Start(ctx)` 启动后返回 `RunningProfile`，用于 Embedded；调用方通过
  `Shutdown(ctx)` 主动关停，或取消启动时传入的 Context。它不注册 OS Signal。
- 进程入口使用 `bootstrap.NewRunner(options).Run(ctx)`：负责一次性注册 SIGINT/SIGTERM
  并桥接到 Host；Runner 内部调用 Core，不要再叠加 `App.Run` 或第二个框架 Signal Handler。
- `core.Execute(ctx, fn)` 用于 One-shot：Host Ready 后执行一次 `fn`，无业务 HTTP / Probe
  Listener，不注册 OS Signal，函数返回后即关停。
- `Capabilities.BusinessHTTP` 只有设为 true 才装配业务 HTTP，也只有此时要求并校验
  `security.mode`；HTTP 启用后仍须分类路由并满足既有身份边界。
- `Probe: &bootstrap.ProbeOptions{}` 是独立 Probe-only Listener，默认绑定
  `127.0.0.1:8081`，仅提供精确的 `/healthz` 与 `/readyz`。非 loopback 地址必须同时显式确认
  网络边界并提供认证中间件。设置非 `all` 的 `Target` 时，内部 Probe 模块仍会随所选业务
  Target 启动，不会因此启用未选中的业务模块。它不会关闭 Headless 应用的出站凭证或其他
  Service 自身认证。
- PostgreSQL、Bus、Migrations 均为显式 capability。未启用迁移却声明 migration、未启用
  Bus 却声明 Consumer、未启用业务 HTTP 却声明 route/pprof 时，启动会 fail-fast。
  正式 no-HTTP/no-DB/no-Bus 组合不属于 `-minimal`，也不应把无池误判为已启用数据面。
- Core 先初始化日志/Telemetry，再创建可选基础设施；关停时逆序清理，Telemetry 最后 flush。
  清理错误使用 `errors.Join` 保留，配置与数据库初始化错误不得回显 DSN/秘密。

### 配置驱动的 traces 与 metrics

`bootstrap` 自动读取服务配置并创建/flush OTLP HTTP exporter；业务模块不调用
`telemetry.InitWithExportConfig` 或设置全局 OTel provider。每个已启用 signal 使用完整 endpoint URL：

```yaml
log:
  level: info
  format: json

telemetry:
  traces:
    enabled: true
    endpoint: http://otel-collector:4318/v1/traces
  metrics:
    enabled: true
    endpoint: http://otel-collector:4318/v1/metrics
```

`telemetry` 块出现后，`traces.enabled`、`metrics.enabled` 各自决定是否导出；未设置
的开关按 `false` 处理，现有服务前缀环境变量覆盖层仍可覆盖任一配置项。已启用
signal 必须能解析出 endpoint，否则启动 fail-fast。地址优先级为
`OTEL_EXPORTER_OTLP_<SIGNAL>_ENDPOINT`、通用
`OTEL_EXPORTER_OTLP_ENDPOINT`、服务前缀环境变量（如
`IDENTITYD_TELEMETRY__TRACES__ENDPOINT`）、YAML endpoint。标准 OTEL endpoint 环境变量
只覆盖地址，不会重新启用 YAML 已禁用的 signal；空值等价于未设置。认证 headers、token、
证书私料放在环境变量或 secret store，不写入普通 YAML。

若配置中缺少 `telemetry` 块，traces 与 metrics 保持关闭（noop），即使设置了
`OTEL_EXPORTER_OTLP_ENDPOINT` 也不会隐式开启导出。
日志仍由 `log.level` / `log.format` 控制并输出到 stdout；当前不提供 OTLP log exporter。

## 7. 第六步：跑起来

单个域仓库（identity 目录内）：

```sh
make run-minimal # 显式最小模式：零依赖，仅允许 env=dev
curl -i localhost:8080/identity/ping          # → 204（最小模式）

make run-db     # 完整模式：自动起一次性 Postgres + 迁移 + relay
curl localhost:8080/readyz                 # → {"status":"ready"}
curl -i localhost:8080/identity/ping       # → 204（占位用例走了真实事务边界）
```

组合仓库（sso 目录内，`config/dev.yaml` 填好 database.url 后）：

```sh
make run                                   # -target=all 单体
curl localhost:8080/healthz                # 存活探针
curl localhost:8080/readyz                 # 就绪探针（含各域 postgres 检查）
curl -i localhost:8080/identity/ping        # 完整模式通过域 Service 探测连接
```

端口被占时不用改文件：`SSO_ADDR=:18080 make run`（域仓库同理，
`IDENTITYD_ADDR=...`）——任意配置键都能这样覆盖。

正常启动缺少 `database.url` 会直接失败，即使组合根声明了 `Options.Minimal` 也
不会自动降级。最小模式只用于本地占位验证，必须显式传 `-minimal`（生成仓库的
`make run-minimal`），且 `staging` / `prod` 会拒绝该模式。

业务单元测试不要求外部环境。数据库集成测试使用单独的 `TEST_DATABASE_URL`，
只能指向可丢弃的测试数据库。

```sh
TEST_DATABASE_URL='postgres://postgres:dev@127.0.0.1:54329/identity_dev?sslmode=disable' make test
```

## 8. 第七步：上线前要知道的四件事

这四件事在单实例本地跑不出问题，一上多副本就全是坑。框架都接好了，
你只需要知道开关在哪。

### ① 迁移什么时候跑

默认随进程启动。多副本同时起来也安全（同 schema 经 advisory lock 串行），
但 N 个副本轮流改 schema 不是你想要的部署方式。规模上来后改成两步：

```sh
./identityd -migrate -config=config/prod.yaml   # initContainer / Job：应用完迁移即退出
./identityd -target=all -config=config/prod.yaml
```

`-migrate` 用的是与正常启动同一份模块声明，不存在"迁移清单和服务清单不是同一份"。
配了 `-migrate` 却没有 `database.url` 会直接报错——空转成功比失败更危险。
服务副本要显式声明迁移由外部施加时，加 `appkit.SkipMigrations()`：

```go
AppOptions: func(bootstrap.Deps) []appkit.Option {
    return []appkit.Option{appkit.SkipMigrations()}
},
```

连接池要装 per-connection 钩子或调容量时，**不要自建池绕开 bootstrap**——那会把
迁移/outbox/幂等的装配全部重写一遍。`PoolOptions` 直接透传给生产池：

```go
PoolOptions: []pgtx.PoolOption{
    pgtx.WithAfterConnect(func(ctx context.Context, c *pgx.Conn) error {
        _, err := c.Exec(ctx, "SET statement_timeout = '5s'") // 会话级 GUC
        return err
    }),
},
```

**已应用的迁移不可再改**：历史表记着每个文件的 sha256，改动已应用的文件会让服务
以 `MIGRATION_DRIFT` 拒绝启动，错误里带修复方法。要改结构就新增一个迁移文件——
改老文件不会让库跟着变，只会让库和代码静默分叉，通常到生产才暴露。

### ② 后台任务与宿主生命周期

v2 项目的 Relay、Inbox 和[保留任务](RETENTION.md)由生成器装配。下列 `reg.Worker` 和 `job.Every` 示例只用于维护旧版手写宿主。v2 业务代码不注册任务或另起定时器。

```go
reg.Worker("reconcile", myLoop)   // 框架起 goroutine、关停等它退出、崩了报上来
```

自己 `go func()` 的三种写法每次都要重写一遍，且每次都容易漏：关停不等它（数据半路
截断）、`OnStop` 里没 `select` ctx（关停预算耗尽也不放手，进程吊死）、run 崩了没人管
（探针依然绿着，事件却已停摆）。这三件都收在 `Worker` 里了。

### ③ 周期任务必须跨副本互斥

"每小时清理一次过期数据"在两个副本上就是每小时跑两遍。多数时候只是浪费，
偶尔是重复入账、重复发通知：

```go
reg.Worker("cleanup", job.Every(m.opts.Pool, job.Task{
    Name:     "identity.cleanup",   // 集群内唯一，带域前缀
    Interval: time.Hour,
    Run:      svc.CleanupExpired,
}))
```

锁是 Postgres 的 session 级 advisory lock：不建表、不留垃圾，副本被 `kill -9`
连接一断就自动放锁。抢不到锁的副本跳过本轮（不排队——周期任务迟一轮无所谓，
排队积压才是事故）。只想加锁不要循环时用 `job.WithLock(ctx, pool, name, fn)`。

### ④ 指标已经有了，别自己埋

框架自动产出这些（业务代码一行不写；未配 OTLP 端点时全局 provider 是 noop，近乎零成本）：

| 指标 | 标签 | 看它做什么 |
|---|---|---|
| `appkit.contract.call.duration` | system, method, outcome, error_code | 跨模块调用的 RED——进程内与远程同口径 |
| `appkit.outbox.delivery.duration` | topic, outcome | 投递速率与失败率 |
| `appkit.outbox.relay.events` | stage, outcome | 按事件区分总线调用、确认、持有租约的收尾和失去租约。按[投递排障说明](RELAY_DIAGNOSTICS.md)分别核对生产方和 Inbox 的提交 |
| `appkit.outbox.dead` | topic | 进死信的事件数，非零就该有人看：`appkit outbox` 列出失败原因，修好后按 ID 放回 |
| `appkit.outbox.pending` / `.oldest_pending.age` | schema | **告警看年龄不看条数**：积压 1000 条 200ms 清掉是正常的，积压 3 条最老的躺了 20 分钟说明投递停了 |
| `appkit.job.run.duration` | job, outcome（ok/error/skipped） | 任务悄悄停了（曲线归零）比任务报错更难发现 |
| `appkit.job.execution` | source, stage, outcome | 按[任务排障说明](JOB_DIAGNOSTICS.md)区分同步首发、后台查证、人工恢复和实际保存结果。只统计阶段，不带任务键 |
| `appkit.db.query.duration` | db.operation, outcome | 最常见的故障源，也最常没埋点 |

HTTP 入站不在此列：`otelhttp` 已经产出 `http.server.request.duration`（带正确的
`http.route`），再埋一遍就是双重计数。

标签集由框架钉死、业务加不进去，这是故意的：指标的成本在基数不在采集，
一个把 URL、错误消息或用户 id 当标签的埋点足以打爆后端存储。`db.operation`
只取白名单内的 SQL 动词，认不出的一律塌缩成 `other`。

需要自己加指标时用 `otel.Meter("你的域名")` 自建，别往框架标签上挂维度。

### ⑤ 线上排障：pprof 端点

性能问题（CPU 尖刺、goroutine 泄漏、锁竞争）光靠指标看不出所以然，
需要 profile。框架把标准 pprof 端点收进配置开关：

```yaml
debug:
  pprof: true    # 主端口挂 /debug/pprof/*（goroutine/heap/profile/trace…）
```

**默认关闭**——pprof 暴露进程内部信息（goroutine 栈、堆采样可能含
敏感数据）。严格模式下它不再只靠网络约定保护：`user_facing`
直接拒绝启动；`internal_service` / `mixed` 中每个 pprof handler 都包上
服务主体守卫，没有验证过的 `ServicePrincipal` 返回 401。bootstrap
只在 `env=dev` 允许 `disabled`，此时 pprof 无守卫，只用于本地调试。
直接构造 App 的测试也可显式选 `SecurityDisabled`。开关走配置而不是代码：
排障改 configmap 重启即生效，不必发版。

```sh
kubectl port-forward deploy/ledger 8080 &
go tool pprof -http=:6060 http://127.0.0.1:8080/debug/pprof/heap
go tool pprof -http=:6060 "http://127.0.0.1:8080/debug/pprof/profile?seconds=30"
```

bootstrap 的 `internal_service` / `mixed` 需要有效服务验签器。上述 pprof 请求
还须由受信工具附带有效的 `X-Service-Authorization`，单纯端口转发不能绕过
认证；令牌不要放入会被记录的 URL。不要为了打开 pprof 把生产改成 `disabled`。

### 附：跨服务的 request id 是怎么串起来的

`contract` 的 ctx 防火墙会剥掉 ctx 里的一切值（进程内调用不该比跨网络调用能多传
东西），但 `callctx.Meta` 的三个字段例外——request id、tenant id、caller。
它们在已建立信任的边界内这样流转：

- HTTP 入站：严格模式只保留用于追踪的 request id；unsigned tenant/caller
  header 与 ctx 预置值先被最外层边界清空，随后只能由验证过的凭证重建；
- 契约调用（进程内）：防火墙剥值后把它放回（自动）；
- 事件：outbox 发布时快照进 `Event.Meta`，relay 投递前还原进 ctx——异步链路上也连得起来（自动）。

跨进程调用使用 `appkit gen app` 生成的 `NewSecureClient` 或 `NewSecureClientV2`。
客户端通过显式凭证提供器按请求取得短期服务 JWT。只有 request id 明文传播。
接收端的 ServiceVerifier 校验授权后，从签名声明重建 caller 和租户。
配置示例与限制见 [服务认证](SERVICE_AUTH.md)。

两代生成客户端的单次 JSON 响应统一限制为 4 MiB，包括错误响应。
按 HTTP 传输层交付的实际字节计数，透明解压时按解压后大小计数。
超过上限时返回 `CONTRACT_RESPONSE_TOO_LARGE`，幂等调用也不自动重试。
结果未知的写入应先按业务唯一标识查询。大结果使用分页，流式协议使用各自的消息上限。

升级时先更新工具和运行库，再从原始契约执行 `appkit gen app` 并提交生成物。
删除本地改写生成客户端的脚本，使用 `appkit gen app -check` 验证原始生成结果。

非契约型的 HTTP 出站调用可使用 `outbound` 包复用连接、TLS 校验、取消、脱敏
trace 和低基数请求指标；它只负责通用传输，不提供服务身份凭证，不替代契约
生成 client 或 `contract.NewSecureHTTPClient`：

```go
client, err := outbound.NewClient(outbound.Options{Timeout: 5 * time.Second})
if err != nil {
    return err
}
defer client.CloseIdleConnections()

req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
if err != nil {
    return err
}
resp, err := client.Do(req)
if err != nil {
    return err
}
defer resp.Body.Close()
```

client 只接受 HTTP(S)，拒绝 URL credentials 和所有重定向；TLS 至少 1.2 且必须
验证证书。`Do` 不添加应用级自动重试，`ctx` 控制请求的取消/截止时间。span 不含
目标 URL，指标只记录标准化 method、HTTP status class 和 outcome；response body
由调用方关闭。此 API 不会注入契约 `callctx` 或服务凭证。

重新生成的 V1/V2 Unary client、`NewSecureHTTPClient`、SSE POST 和 WSS 握手共用
`outbound.InstrumentTransport` 的 trace 与低基数 RED 观测；既有构造签名、重试和安全
语义保持不变。WSS 的 HTTP span 在 101 Upgrade 时结束，连接 body 保留双向能力，
后续流生命周期、帧和字节由既有 Stream/Transport 指标记录。业务无需初始化 OTel SDK
或手工为这些客户端埋点，exporter 仍由服务的 `telemetry` 配置统一启停。

连接策略可由消费方自己的 YAML 配置字段解码为 `outbound.HTTPConfig`：

```yaml
upstream_http:
  timeout: 0s
  dial_timeout: 3s
  tls_handshake_timeout: 3s
  response_header_timeout: 10s
  idle_conn_timeout: 90s
  max_idle_conns: 100
  max_idle_conns_per_host: 10
  max_conns_per_host: 20
```

消费方配置结构用 `HTTP outbound.HTTPConfig` 配合 `koanf:"upstream_http"`，加载后调用
`cfg.HTTP.HTTPClient()`，将结果传给生成客户端或 `SecureClientOptions.HTTPClient`。
普通 outbound client 可将该标准 `*http.Transport` 和 `Timeout` 传给 `outbound.Options`。
此 helper 只装配连接预算，不携带目标地址或凭证；信任根由组合根单独注入标准 transport。
零值保留标准库 transport 默认值，负数拒绝。流式调用通常保持 `timeout: 0s`，由显式
`Stream` 预算控制全流；非零 HTTP Timeout 对 Unary/SSE 覆盖整个响应 body，WSS dialer
只将它应用于握手，升级后由 `Stream` 管理。响应头预算对 SSE
同样约束等待首个 flush，需与服务端首帧/heartbeat 策略匹配。

生成的 server `serve` 仍会把请求头里的 callctx 合并回 ctx，但在正常
`App.Run` 严格模式下，它收到的已是信任边界清洗后的头。裸挂生成 handler
只适合契约单测，不是绕过根边界的生产装配方式。

**要验它接没接上**，给 `apptest.Conform` 的每个 `Binding` 填上 `SeenMeta`：

```go
spy := &metaSpy{inner: echo.NewService()} // 记下服务端每次看到的 callctx.Meta
seen := func() callctx.Meta { return spy.Last() }

    cli, err := echov1.NewSecureClient(srv.URL, contract.SecureClientOptions{
        Audience:           "echo",
        AllowInsecureHTTP:  true, // 仅限测试 loopback
        CredentialProvider: testCredProvider,
    })
    if err != nil {
        t.Fatal(err)
    }

    apptest.Conform(t,
        []apptest.Binding[echov1.Service]{
            {Name: "local", Service: echov1.WrapService(spy, 0), SeenMeta: seen},
            {Name: "remote", Service: cli, SeenMeta: seen},
        },
    []apptest.Case[echov1.Service]{
        // 检查跑在这条上：它要额外发一次真实调用，得有 Idempotent 授权。
        {Name: "回显", Do: echoCall("hi"), Want: ..., Idempotent: true},
        ...
    })
```

两个绑定共用同一个 spy，比的就是"同一个实现、两种到达方式"。远程那条漏了
`Transport`，request id 与租户到不了实现，这项当场红。

上面是无认证的契约传输单测。真实签名绑定使用 `NewSecureClient`，并可改用
`apptest.ConformWithMeta(t, bindings, cases, meta)` 给每次调用设置合法的业务
TenantID 与非空 RequestID；凭证 provider 和接收端须独立授权这些值。
不要求用户 Actor 穿越契约边界。

两处容易踩的：它**不比 `Caller`**——出站 client 本就应该把它改写成自己的服务名，
跨形态不一致恰恰是对的；它只跑在**声明了 `Idempotent` 且期望成功**的用例上——
要额外发一次真实调用，非幂等的经不起白跑一遍（一条"创建订单"会被创建两次），
`Idempotent` 正是你已经声明过的"重复执行是安全的"。一条这样的用例都没有时，
`Conform` 会直接告诉你这项配置成了摆设。

填不填仍是自愿的，但填一次就永久有效，且填的时机是写契约测试时，
不是三个月后加第 N 个调用点时。

它是 struct 的具名字段而不是 map，所以业务代码没法自己往里塞东西（那等于把防火墙拆了）。
要读当前值：`callctx.From(ctx)`。

### 附：取真实客户端 IP

限流、风控、审计、GeoIP 都要「真实客户端 IP」，而它是个安全问题而不只是
方便问题：转发头（`X-Forwarded-For` 等）是调用方可以随便写的，只有请求
确实来自你信任的代理时才可信。所以解析必须集中做一次，不能每个模块
各自看头。组合根在 `Base` 链后追加 `httpserver.ClientIP`，声明可信代理网段：

```go
appkit.New(modules,
    // ...其余 Option
    appkit.Security(appkit.SecurityUserFacing),
    appkit.Middleware(append(httpserver.Base(log),
        httpserver.ClientIP(trusted...))...),
)
```

`trusted` 是 `[]netip.Prefix`（如 `10.0.0.0/8`，负载均衡与内部服务网段），
由组合根从配置解析——框架不暗读配置。解析规则：

- 对端**不在**可信网段：直接用 TCP 对端地址，一切转发头不信；
- 对端**在**可信网段：依次信 `X-Client-IP`（可信代理或内部跳写入的原始
  IP）、`X-Forwarded-For` 从右往左第一个不可信地址——伪造的注入永远在最左，
  走不到答案；
- 零个可信网段 = 永远用对端地址（安全默认，直连部署直接可用）。

模块内任意深度读取：

```go
if ip := callctx.ClientIP(ctx); ip.IsValid() {
    // ip 是 netip.Addr
}
```

它与 `callctx.Meta` 是两套存储：client IP 刻意**不进跨边界白名单**——防火墙
会剥掉它。下游域看到的「对端 IP」是上一跳的地址，语义与「原始客户端 IP」
不同；真有跨边界需求（审计要把起点 IP 带进异步事件）时，业务自行写入
`Event.Meta` 即可。

## 9. 第八步：CI 与约束收口

每个域仓库的 `.github/workflows/ci.yml`（`appkit sync` 生成）只有一行引用：

```yaml
jobs:
  ci:
    # appkit v0.7.2；sync 从该版本 module provenance 解析完整 commit。
    uses: forgeplex/appkit/.github/workflows/domain-ci.yml@<40 位 commit SHA>
```

**单仓测试。** 只检出本仓，准备好已发布的私有模块访问权限。共享 CI 使用一次性 PostgreSQL，
以 `go mod tidy -diff` 检查模块文件，分别记录下表中的结果。CI 记录进入测试的模块版本、
替换来源与 `go test` 用时，禁用测试结果缓存。构建缓存和模块缓存仍可复用。
当 `tidy` 仅报告模块代理下载中断（意外 EOF、TLS 握手超时或 HTTP/2 流内部错误）时，
CI 在当前模块最多重试两次。文件差异、校验和冲突、权限失败或混合错误直接报错。

| 结果 | 运行条件 | 依赖来源 |
|---|---|---|
| 根模块 | 每次 | 关闭工作区，验证根 `go.mod` 选中的已发布依赖 |
| 嵌套契约 | 每个域都必须有 `contract/go.mod` | 在该目录独立验证，根目录的 `./...` 不包含它 |
| 本仓候选 | 有嵌套契约且 `contract/` 变更，或无法确认比较基线 | 仅在临时工作区把本仓契约替换为 `./contract`，重测根模块 |

在根目录和已有的 `contract/` 目录分别用同一条命令复现各自的正式依赖测试。需要数据库的用例还须提供一次性测试库。

```sh
GOWORK=off go test -mod=readonly -race -count=1 ./...
```

`GOWORK=off` 不会关闭 `go.mod` 中的 `replace`。CI 会拒绝正式测试实际使用的本地目录替换。
任一验证失败，整个检查失败。若仅候选支持新增方法，先独立发布契约，再升级根模块引用并重验，
通过后才能发布根模块。只使用现有契约的同事无须检出任何兄弟域。

流水线还运行 gofmt、vet、build、契约生成漂移检查、`appkit check`、`appkit sync --check` 和
`appkit schema -check`，验过物化规则再跑域仓检查器。提交前可用 `make verify`。
新版域骨架的该目标忽略联调工作区，旧仓的 Makefile 不由 `appkit sync` 覆盖。
reusable workflow 固定到域仓库 appkit 版本对应的完整 commit，不追随 `main`；
GitHub Actions 本身固定完整 commit SHA，workflow 默认只有 `contents: read`。
消费仓还须保护工作流及合并条件。本地检查通过只说明当前配置与物化规则一致，不能代替独立授权。
`//nolint` 必须写理由（nolintlint）。
仓库 ruleset、紧急升级和回滚步骤见 [CI_SECURITY.md](CI_SECURITY.md)。

两个检查器的版本由 `ruleset.GolangciLintVersion` / `ruleset.ArchLintVersion` 钉死，
域仓库 `make lint` 从同一处渲染——本地跑的和 CI 跑的是同一个二进制，
不会出现"本地绿、CI 红"。升级 appkit 后 `appkit sync` 刷新配置，
`make lint` 自然跟着换版本。

自研 analyzer（金额禁浮点、ctx 禁存 struct、decimal 不上 JSON 面）**已接进域仓库
CI**：`domain-ci.yml` 里有一步 appkit-lint，版本随域仓库 go.mod 钉的 appkit 走
（规则与依赖同版本升级）；域仓库 `make lint` 用同一套取法，本地与 CI 跑的是
同一个二进制。AppKit 发布新版本不会自动改变域仓库的依赖和门禁；域仓库按需升级。
安全修复按受影响的版本和服务安排升级；组合仓也要核对 Go 模块图最终选中的版本。
检查器默认只查生产代码，`-<name>.tests=true` 连测试一起查。需要单独
手跑时：

```sh
go run github.com/forgeplex/appkit/lint/cmd/appkit-lint@v0.4.0 -moneyfloat.scope 'internal/(identity|authn)' ./...
```

### 已发布迁移的 DROP TABLE 审查记录

已经发布的迁移保持原字节不变。不要补写 SQL 注释：`pgmigrate` 会比较原文件
的 SHA-256，即使只改注释，也会使已应用该迁移的数据库报 `MIGRATION_DRIFT`。
如果代码评审确认旧迁移中某条删除操作可以接受，把审查依据写入
`db/migration-reviews/0007_example.json`，而不是修改 `db/migrations/0007_example.sql`：

```json
{
  "sha256": "<原始 SQL 文件全部字节的 64 位小写十六进制 SHA-256>",
  "drop_tables": [
    {"line": 12, "reason": "说明删除对象、数据迁移证据和确认理由"}
  ]
}
```

`line` 是原 SQL 的行号。该行必须只有一条完整的、带 schema 的单表 `DROP TABLE`，
不允许 `CASCADE`。`appkit check` 会显示接纳的审查记录，仍然扫描该文件的其他语句。
哈希不匹配、目标语句不匹配、重复或孤立的审查记录都会阻断检查。记录由代码评审确认；
哈希只绑定内容，不证明 SQL 无数据损失，也不验证发布来源或审查人的身份。
新迁移继续按原规则编写；确需危险操作时仍在新 SQL 中注明原因。

## HTTP 安全、鉴权与权限

HTTP 安全模式不是可选能力。任何会走 `App.Run` 监听端口的进程都必须
显式选择；零值会在监听前拒绝启动，不会退化成匿名服务。bootstrap 从运行配置读：

```yaml
security:
  mode: user_facing # user_facing | internal_service | mixed | disabled
```

也可用 `SSO_SECURITY__MODE=user_facing` 这类环境变量覆盖。手写 `appkit.New`
时等价地传 `appkit.Security(appkit.SecurityUserFacing)`。`App.Migrate` / `-migrate`
不监听 HTTP，因此豁免这项配置。

| 模式 | 路由用途 | bootstrap 当前行为 |
|---|---|---|
| `disabled` | bootstrap 本地开发，或直接构造 App 的测试；保留旧 `Mount` 行为 | bootstrap 仅 `env=dev` 可用 |
| `user_facing` | 面向用户的公开、已认证、权限路由 | 需精确 32 字节 Ed25519 公钥 + issuer，自动挂用户令牌验签 |
| `internal_service` | 公开探针 + 服务身份路由 | 需要 security.service 或 SecurityOptions.ServiceVerifier，缺失/无效则拒绝启动 |
| `mixed` | 同一进程同时有用户与服务路由 | 同时需要用户和服务验签配置，两份凭证的委托范围不能冲突 |

v2 普通路由始终由声明生成。框架适配器和旧仓迁移审查时，需要识别底层的四种路由分类。

```go
reg.MountPublic("POST /login", loginHandler)
reg.MountAuthenticated("GET /me", meHandler)
reg.MountPermission("POST /files", "files:write", createFileHandler)
reg.MountInternalService("POST /internal/reconcile", reconcileHandler)
```

| 安全分类 | `user_facing` | `internal_service` | `mixed` |
|---|---:|---:|---:|
| `MountPublic` | ✓ | ✓ | ✓ |
| `MountAuthenticated` / `MountPermission` | ✓ | — | ✓ |
| `MountInternalService` | — | ✓ | ✓ |

内建 `/healthz` 与 `/readyz` 是隐式公开探针。模块在 Register/Setup 期间挂的
路由会在全部 Setup 完成后、端口监听之前统一校验；严格模式里裸
`reg.Mount` 属未分类路由，启动当场失败。

严格模式还在**所有可配中间件的最外层**放一道身份信任边界。它先清空
ctx 里预置的 `Actor` / `ServicePrincipal` 以及 `callctx` 的 tenant/caller，
再删掉未签名的 `X-Tenant-Id` / `X-Caller` / `X-Merchant-Id`。Request ID
只用于追踪，会保留。边界内的验签中间件才能从凭证重建可信主体和租户范围；
调整中间件顺序也无法把这道边界挪到内层。组合根自己配的 Middleware
仍是受信代码：它可以注入验过的 principal，也能因错写而短路路由守卫；
这不是对恶意 wiring 的沙箱。

权限接入顺序是：**选安全模式 → 给路由分类 → 声明权限码 → 绑码 → 组合根挂验签**。
判定矩阵（401/403/step-up）全部在框架，业务域不写一行鉴权代码。判定机制
在 appkit，鉴权语义（角色模型、令牌签发、MFA）在提供方域（如 rbac）
——换提供方，业务域与框架代码零改动（DESIGN §5.4）。

### 路由权限与对象授权

新域在 `contract/*.appkit` 为操作声明 `@permission`，宿主在对应的 `@handler` 前声明操作级 `@middleware`。已有 `contract/contract.yaml` 的域沿用 `permission` 和可选的 `challenge`。
框架生成权限目录、路由绑定及访问策略。显式公开的读取需要独立审查。
对象授权由领域提供。写请求每次回放之前都重新鉴权，读取在返回数据前校验。
生成的写 Service 对直接调用也会执行 `Authorize<Name>`，在快照读取、租户切换与写执行器调用之前拒绝未授权的请求。
HTTP 入口在重放前检查，真正执行命令时 Service 再检查一次。授权方法应当只读、可重复，使用当前身份，不能扣款、发事件或消费一次性凭据。Inbox 每次投递由 Service 在占位前授权，投递事务内只执行已授权的输入副本。

旧仓迁移时保留原有策略并比对行为，特殊协议的底层挂载 API 仅供框架适配器使用。
### ③ `user_facing` 组合根挂验签（OIDC）

用户面验签统一走 OIDC（`authn.OIDCVerifier`）。推荐在配置文件中填写 `security.oidc`
（由 生成的 PostgreSQL 宿主 自动加载），或通过 `bootstrap.Options.Security.UserVerifier`
注入自定义验签器：

```yaml
# config/prod.yaml
security:
  mode: user_facing
  oidc:
    realms:
      - issuer: https://idp.example.com
        audience: psp-api
```

手写 `appkit.New` 时同时注入 OIDC 验签中间件与安全模式：

```go
verifier, err := authn.NewOIDCVerifier(authn.OIDCVerifierOptions{
    Realms: []authn.OIDCRealm{
        {Issuer: "https://idp.example.com", Audience: "psp-api"},
    },
})
// ...
appkit.Middleware(verifier.Middleware),
appkit.Security(appkit.SecurityUserFacing),
```

行为约定：无 Authorization 头时，验签中间件本身不报错；`MountPublic`
可继续，`MountAuthenticated` / `MountPermission` 的守卫返回 401。有头但
验不过必须 401——坏凭证是攻击不是匿名，不静默降级。唯一例外是内建
`/healthz` / `/readyz`：探针不参与身份判定，即使请求夹带损坏的
Authorization 也会旁路验签，只反映存活/就绪状态。

### ④ 判定矩阵与 step-up 客户端流程

| 客户端收到 | 含义 | 客户端动作 |
|---|---|---|
| 401 `UNAUTHENTICATED` | 未登录 / 凭证无效 | 走登录 |
| 403 `PERMISSION_DENIED` | 已登录但没这个码 | 提示无权限（无重试路径） |
| 403 `STEP_UP_REQUIRED` | 高危码，须新鲜证明 | 引导 MFA → 向提供方换取证明 → 带 `X-Step-Up` 头**重试同一请求** |

step-up 是内联协议，无广播：`Challenge: true` 的码在持码之外还要证明。
客户端收到 `STEP_UP_REQUIRED` 才发起挑战（提供方验挑战动作，签一枚短
step-up 令牌），重试时放进 `X-Step-Up` 头；框架验它的签名、iss、sub（须
与访问令牌一致）、purpose、exp，取 iat 作证明时刻，5 分钟内有效。

### 提供方契约（照此签发即可写第二个提供方）

- **访问令牌**（`Authorization: Bearer`）：JWT / EdDSA；`iss`、`sub`、`exp`
  必填，`tid`（业务租户）可选，`perms` 是**精确码数组**——通配展开在签发侧
  完成，框架判定永远是集合包含；
- **step-up 令牌**（`X-Step-Up`）：JWT / EdDSA；`iss`、`sub`（与访问令牌
  一致）、`exp`、`purpose="step-up"`、`iat`；
- **密钥与 iss**：由 OIDC IdP JWKS 提供，组合根在 `security.oidc.realms[]` 配置 `issuer`
  和 `audience`。

两个注意：权限是令牌快照，变更（授/撤）在令牌过期后才生效——需要即时
生效的码，提供方把对应令牌的 `exp` 签短一点；拆分部署时每个服务**自己**
挂验签中间件（凭证都在请求头上，本就该各自验），Actor 不跨契约调用传播。

**租户身份也在这条链上**：最外层边界先清空 header 与 ctx tenant，
验签过后 `tid` 才进 Actor 并焊进 `callctx`——租户域（§3.1）靠它下沉到
存储层做 RLS。所以业务代码取租户永远 `callctx.From(ctx).TenantID`，
读 `X-Tenant-Id` 永远是伪造面。

## 列表端点：分页

凡是返回集合的端点，统一用 `page` 包（keyset 分页），别自己发明游标格式。
机制已收进框架：`?limit` 解析与值域校验（畸形 422，不静默裁剪——
`?limit=1000000` 被悄悄压成 50 条时客户端以为拿到了全部）、游标的
不透明编解码、`items + next_cursor` 响应信封、「多取一行判下一页」的
标准技巧。留在域里的只有语义：排序键是什么（每张表不同）、keyset 的
WHERE 子句（sqlc 手写）、要不要 total。

**① handler 标准形**（列表端点照抄这个骨架）：

```go
func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	params, err := page.Parse(r) // 缺省 50、上限 200；宽窄行列表可用
	if err != nil {              // page.WithDefault/WithMax 调整
		httpserver.WriteError(h.log, w, err)
		return
	}
	var cur identity.UserCursor
	if params.Cursor != "" {
		if cur, err = page.Decode[identity.UserCursor](params.Cursor); err != nil {
			httpserver.WriteError(h.log, w, err) // 坏游标 422，直接透传
			return
		}
	}
	rows, err := h.svc.ListUsers(r.Context(), identity.ListUsersInput{
		Cursor: cur, Fetch: params.Limit + 1, // 多取一行
	})
	if err != nil {
		httpserver.WriteError(h.log, w, err)
		return
	}
	items, next := page.Trim(rows, params.Limit)
	resp := page.List[identity.UserDTO]{Items: userDTOs(items)}
	if next != nil {
		c, err := page.Encode(*next) // 排序键就在行里，直接编行
		if err != nil {
			httpserver.WriteError(h.log, w, err)
			return
		}
		resp.NextCursor = &c
	}
	writeJSON(w, http.StatusOK, resp) // 末页 next_cursor 字段缺席
}
```

**② keyset SQL（sqlc）标准形**——游标即排序键，子句按行比较：

```sql
-- name: ListUsers :many
SELECT id, email, created_at FROM users
WHERE (created_at, id) < ($1, $2)   -- 游标为空时服务层传零值（从头取）
ORDER BY created_at DESC, id DESC
LIMIT $3;                            -- 服务层传 limit+1
```

两条纪律：**排序键必须唯一**——时间戳做键必加 `id` 兜住同刻并列，
否则翻页在并列处漏行；ORDER BY 的方向与比较方向一致（DESC 配 `<`）。

**③ 为何不 offset**：`OFFSET 100000` 要数据库走完前十万行才开吐，
深翻页线性变慢；且两次请求间有插入/删除时 offset 会漂移（漏行/重行）。
keyset 恒定代价、翻到哪都稳。offset 只在小表的后台管理页可接受——
那也别给 API 用。

**游标对客户端是不透明契约**：编码是 base64(JSON)，但客户端**只回传、
不解析、不构造**——JSON 结构是实现细节，改排序键不该惊动任何客户端。
编码不签名：伪造游标最多翻到别的页（WHERE 照样全量过滤），不是安全
边界。向前翻页客户端自存走过的游标历史；真出现双向翻页需求时框架
纯加法扩，别在域里自己造 `?before=` 变体。

## 10. 规则速查

v2 域仓和组合仓按[受管应用开发](APPLICATIONS.md)操作。下表列出旧仓迁移和框架适配器需要保持的行为。

| 旧代码的意图 | 迁移时需识别的旧 API 或规则 | 原有约束 |
|---|---|---|
| 域 A 调域 B | 合约接口 + `Resolve`，事务外调用 | 直接 require B 仓库（check/编译失败）；事务内调用（运行时守卫报 TX_BOUNDARY） |
| 跨域取数据做报表 | 订阅事件构建本域读模型 | 跨 schema JOIN（check 拒绝 SQL） |
| 发领域事件 | 用例事务内 `pub.Publish` | 事务外发（守卫拒绝）；直连 broker（业务包 import 不到） |
| 处理外域事件 | `reg.Consumer` + `outbox.InboxWithTransactor(pool, txr, schema, ...)` 包裹（`Inbox` 兼容入口仍可用） | 裸 handler（重复投递=重复执行）；把 raw `pgx.Tx` 手工塞 ctx（绕过 pgtx 作用域校验） |
| 写 SQL | `db/queries/*.sql` + sqlc | handler/service 里拼 SQL（depguard 拦 pgx import） |
| 表示金额 | `decimal.Decimal`（存储/运算，sqlc 全局 override NUMERIC）+ `money.Money`（需币种绑定时，领域层）+ JSON 边界字符串（入站用 `money.ParseCanonical`） | float64、裸 decimal 上 JSON 面（都在 appkit-lint 里，make lint 与 CI 都跑） |
| 返回错误 | 合约错误码（`apperr.Is(err, identityv1.CodeXxx)` 单体/微服务行为一致） | 字符串比对、裸 errors.New 跨层 |
| 启动 HTTP | 显式配 `security.mode`；手写 App 用 `appkit.Security`（`-migrate` 豁免） | 留空靠默认（启动在监听前失败）；生产用 `disabled`（bootstrap 拒绝） |
| 给端点分类/鉴权 | 根路由用 `MountPublic` / `MountAuthenticated` / `MountPermission` / `MountInternalService`；权限码先声明 | 严格模式裸 `Mount`（启动失败）；各写各的 JWT 判定（样板漂移） |
| 跑后台任务 | `reg.Worker(name, run)` | 自己 `go func()`（关停不等它、崩了没人管） |
| 跑周期任务 | `reg.Worker(name, job.Every(pool, ...))` | 裸 `time.Ticker`（多副本每轮重复执行） |
| 改数据库结构 | 新增 `000N_xxx.sql`（建表同一文件里写 `COMMENT ON TABLE`）+ `make schema` | 改已应用的迁移文件（启动报 MIGRATION_DRIFT）；手改 `db/schema/`（CI 报漂移） |
| 搞清楚现有表长什么样 | 读 `db/SCHEMA.md` / `db/schema/<表>.sql` | 翻整条迁移历史在脑子里重放 |
| 加业务指标 | `otel.Meter("你的域名")` 自建 | 往框架指标上加标签（基数无界） |
| 传 request id / 租户 | 用 `callctx.Meta`；严格 HTTP 入站仅保留 request id，tenant/caller 必须由已验凭证重建 | 把 unsigned `X-Tenant-Id` / `X-Caller` 当身份（最外层边界删除） |
| 多租户的数据隔离 | 生成时选形态：`-tenant`（RLS 行级，§3.1）；需物理隔离用多实例部署；建租户表照抄 0002 样例；跨租户读用 `tx.WithReadAllTenants`（只放开 SELECT） | 手写 `WHERE tenant_id = ...` 满代码（漏一条就是静默泄漏）；业务代码信任 unsigned 身份头；靠 BYPASSRLS 角色或「缺 GUC = 看全部」给运营开口子 |
| 列表端点 | `page.Parse` + `page.Decode[T]` + keyset SQL + `page.Trim` + `page.List` 信封（排序键必加 id 兜住同刻并列） | 自发明游标格式/自解析 limit（一个仓库很快两三种格式并存）；OFFSET 深翻页（线性变慢 + 页间漂移） |
| 确认拆分部署不会变行为 | 提供方域仓库里写一条 `apptest.Conform`（local + remote 两个绑定） | 只测本地实现（远程那条路径第一次跑就是在生产） |

## FAQ

**Q：一开始就要拆三个仓库吗？**
不必。可以先只建 `identity` 一个域 + `sso` 组合仓库跑通全链路，authn/clients
的雏形先作为 identity 里的普通代码，边界清晰后再 `new domain` 迁出——
迁移成本主要是搬文件，因为方向性约束保证了代码本来就没有纠缠。

**Q：`appkit dev` 和发版是什么关系？**
本地联调用 go.work（不提交）；跨仓库正式依赖靠 tag：改了合约仓库 → 打 tag →
域仓库升 require → 域仓库打 tag → 组合仓库升 require。appkit 自 v0.1.0 起
按 SemVer 发版（CI 有 apidiff 门禁保证向后兼容），域仓库直接 require 版本即可；
`appkit dev` 只在联调本地未发布改动时需要。每个版本的更新说明见
[../CHANGELOG.md](../CHANGELOG.md) 与
[GitHub Releases](https://github.com/forgeplex/appkit/releases)。

**Q：想让 AI agent 参与开发？**
`appkit new` 生成的每个仓库自带 `AGENTS.md`（+`CLAUDE.md` 引用）：仓库地图、
三条方向性约束、加功能的固定六步、惯用法与"完成的定义"。agent 打开仓库即知
规则；违规也会被 `make check` 与 lint 拦下——约束体系对人和 AI 一视同仁。

**Q：模块还需要哪些生命周期钩子？**
一般不需要。连接池、迁移、HTTP、relay、优雅关停都由框架或骨架接好；
简单自定义后台任务用 `reg.Worker(name, run)` 一行（框架负责起协程、关停等待、
异常上报）；需要成套管理资源和服务循环时注册 `ManagedService`。`reg.OnStart` /
`reg.OnStop` 留给真正需要自定义时序的场景。

**Q：我能改坏框架吗？**
框架代码在 module cache 里（`0444` 只读），改不到。启动装配也已经收进
`appkit/bootstrap`，你的 `main.go` 只剩模块清单。框架生成的公共代码
（lint/CI 配置、sqlc 产物、基础迁移）留在你仓库里但带生成头，改了会被
`appkit check` 拦下——包括"把规则改松"这一手。你写的代码在 `internal/`，
和上面两类不共处一处。

## 数据库 service-role 权限契约

服务连接账号与对象 ACL 可选择由 `db/access.yaml` 声明，避免每个服务各写一套
不可比较的 GRANT 脚本。该文件只描述角色名、membership、对象权限、RLS 要求与
明确禁止项；**不得包含密码、DSN、Token 或其他秘密**。登录账号由 IaC/Secret
Manager 创建，manifest 中必须标为 `managed: false`；AppKit 只管理 NOLOGIN 的
permission role。
`roles.permission.managed: true` 表示其安全属性由 manifest 权威管理；每次生成物都会
把该 NOLOGIN role 收紧为声明状态，数据库中的临时手工漂移不会被保留。

```yaml
version: 1
service: admin_api
roles:
  login:
    name: psp_admin_api
    managed: false
    attributes: {login: true, inherit: true}
  permission:
    name: app_admin_api
    managed: true
    attributes: {login: false, inherit: true}
memberships:
  required: [app_admin_channel_test]
  forbidden: [app_admin]
grants:
  schemas:
    merchant: [USAGE]
  tables:
    merchant.admin_account: [SELECT, INSERT, UPDATE]
  functions:
    - schema: merchant
      name: search_admin_account_keys
      arguments: [text]
      privileges: [EXECUTE]
rls:
  merchant.admin_account:
    enabled: true
    forced: true
    exactPolicies: true
    policies:
      - name: admin_account_tenant_isolation
        command: ALL
        mode: PERMISSIVE
        roles: [PUBLIC]
        using: "true"
        withCheck: "true"
forbidden:
  roleAttributes: [SUPERUSER, BYPASSRLS, CREATEDB, CREATEROLE]
  privileges: [TRUNCATE, TRIGGER]
  mutations: [ledger.ledger_entry]
```

工作流是先校验，再生成一个**新的**追加 migration；输出路径的父目录必须预先
存在且输出目录本身不得是符号链接；祖先路径会先规范化为真实路径，命令不会创建
目录或改变目录权限。Darwin/Linux 上生成器从根目录句柄逐级拒绝符号链接，并在最终
目录句柄内完整写入和同步临时文件，再原子发布最终路径；其他平台的 `-out` 会
fail-closed，仍可省略 `-out` 使用 stdout。因此并发读取不会看到半成品；输出
文件已存在时拒绝覆盖。新文件权限不宽于 `0644`。已应用
migration 仍服从 pgmigrate 的 checksum 不可变规则。生成 SQL 不自带事务控制，
由 pgmigrate 的单文件事务统一提交或回滚：

```sh
appkit db-access validate -manifest db/access.yaml
appkit db-access render -manifest db/access.yaml \
  -out db/migrations/0003_service_access.sql
appkit db-access check -manifest db/access.yaml \
  -sql db/migrations/0003_service_access.sql
```

`render` 也可省略 `-out` 把纯 SQL 写到 stdout；诊断只写 stderr，可安全接 SQL
管道。生成器会创建/收紧 permission role、
建立 required membership、撤销明确 forbidden membership/表写权限并授予声明的
schema/table/column/sequence/function 权限。`forbidden.mutations` 是独立的负向
reconciliation scope：对象无需同时出现在 `grants.tables`，用于撤销遗留写 ACL；
同表的 table 或 column `INSERT/UPDATE` 等写授权会在校验阶段被拒绝；
生成 SQL 也会枚举 relation 的现有列并撤销历史列级 `INSERT/UPDATE` ACL；
`forbidden.privileges` 会从 table grant、column grant 和 mutation 涉及的全部受管表撤销
permission role 的直接表级 ACL；对 PostgreSQL 支持列级授权的 `SELECT`、`INSERT`、
`UPDATE`、`REFERENCES`，生成器也会枚举现有列并撤销历史列级 ACL。不存在的
forbidden membership 会安全跳过，以便不同环境
收敛；存在时会撤权。`forbidden.roleAttributes` 必须完整声明 `SUPERUSER`、`BYPASSRLS`、
`CREATEDB`、`CREATEROLE`，生成器据此创建或收紧 permission role；`NOLOGIN` 是 permission
role 的固定边界。
继承与 `PUBLIC` 的有效权限由 `verify` 只读核验。RLS 条目必须使用 `exactPolicies: true` 声明该表完整的 policy
集合，以及每个 policy 的 command、PERMISSIVE/RESTRICTIVE 模式、roles 和 catalog
规范化后的 `USING`/`WITH CHECK` 表达式。生成 SQL 会在同一事务先对目标表取得排他锁，
再精确比较 `pg_policy`；缺失、额外 policy 或任一定义漂移都会 fail-closed，避免多个
PERMISSIVE policy 通过 `OR` 意外放宽访问，或 RESTRICTIVE policy 通过 `AND` 意外收紧。
Policy DDL 仍由版本 migration 定义，包含 policy 的 migration 必须排在 access migration
之前；表达式应使用 `pg_get_expr`/schema 文档显示的规范化文本。生成文件
带 `DO NOT EDIT` 标记，不支持拆分或手工改写后绕开该原子顺序。当前
所有被引用的 schema/table/sequence/function/type/policy 都是前置依赖，必须由编号更小
的 migration 创建；顺序错误会使 access migration 整体失败并回滚。函数参数中的
PostgreSQL 内置类型可使用短名，自定义类型必须写为 `schema.type`，避免依赖
`search_path`。相同 column/function 身份不得重复声明，避免规范化结果依赖 YAML
顺序。permission role 是集群级对象；生成物按 role 名获取跨 schema transaction
advisory lock，再执行创建和全部属性/ACL 变更；重复创建竞态仍按 PostgreSQL 实际
返回收敛 `duplicate_object` / `unique_violation`。
`validate/render/check` 都可离线运行。`check -sql` 只比较生成物字节。移除授权时，在新声明的 forbidden 列表里显式写出撤销对象，生成追加迁移。缩减 forbidden 列表不会恢复权限。

### 核验实际权限

迁移后，由运行环境通过 `APPKIT_DB_ACCESS_URL` 注入目标数据库的应用登录连接，避免把凭据放进命令行、仓库或日志。执行下列命令即可单独验收。

```sh
appkit db-access verify -manifest db/access.yaml > access-report.json
```

核验在 30 秒超时内使用一个只读、可重复读的事务。先核对 `session_user` 和 `current_user`，身份不符立即报告。再查询角色属性、成员关系和有效继承、声明的对象权限、被禁止的表级与列级权限及 RLS 定义。不会执行生成 SQL、模拟切换角色或运行策略表达式。

JSON 的 `checks` 逐项给出对象、预期和实际值，`differences` 列差异，`publicTableAndColumnGrants` 辅助定位受管表的 PUBLIC 授权。退出码非零时检查差异或 stderr 中的连接及目录错误。报告包含对象和角色名，应按内部资料保存。未声明对象和禁止项之外的权限仍需单独评估。

独立 CI 可用 `bash scripts/test-db-local.sh go test -race -count=1 ./internal/dbaccess ./pgtx` 在一次性数据库复验双域写入、跨域拒绝与租户嵌套。完整 `make ci` 已包含这些用例。共享登录账号的进程无法依靠数据库区分 Go 模块。需要隔离的目标分开配置数据库身份，并在业务侧另验对象归属。

## 数据库域升级

sqlc 的结构输入固定为 `db/migrations`。业务查询放在 `db/queries`。
只追加迁移，保留已发布迁移的文件名、内容和校验和。不要为了生成代码重建业务库。
从旧版本升级时，在独立分支按以下顺序清理。

1. 对照已锁定版本核对 `internal/postgres/schematool/` 中的旧工具。先保护手写修改，再删除已确认的旧工具及对应 Make 目标和属性规则。生成器遇到残留文件时会拒绝写入。
2. 将 `sqlc.yaml` 的唯一 `schema` 输入改为 `db/migrations`。原来采用快照的仓库核对迁移齐全后移除 `db/schema.sql` 与 `db/schema.lock.json`。保留表结构文档 `db/SCHEMA.md` 和 `db/schema/`。
3. 运行 `make gen` 和 `make verify`。核对查询方法与参数、返回值和现有表模型。分区子表可能增加未引用的内部类型。使用真实查询测试验证影响。
4. 在可信的一次性 PostgreSQL 测试服务器设置 `TEST_DATABASE_URL`，运行 `appkit schema -check`。该命令在新建的随机数据库执行生产迁移流程，用完后清理。需要建库权限，迁移 SQL 必须可信。未生成文档时也会执行。无数据库域无需连接。

`make schema` 只更新可读文档。迁移回放能发现 SQL 执行错误，不能证明线上角色具有正确权限，升级已有数据库时还需用原有数据和受限角色分别验收。

## Agent 的计划/应用与命名实例

对多个 AI Agent 维护的仓库，流程是 `appkit plan sync|upgrade|contract|events|errors|wrap|new` 先生成只读计划，
审查后 `appkit apply -plan <file>`；存在输入/输出漂移就拒绝应用。
schema 文档使用 `appkit plan schema -allow-temp-db`：临时库执行需显式授权，
不写目标文件；计划还绑定迁移/输出目录成员，apply 无需数据库。
`appkit gen app -check` 可检查域内契约产物，无需先覆盖生成文件。
`appkit contract-check -base <yaml> -candidate <yaml>` 仅供手动查看历史差异，不参与验收。
真实跨项目复用/升级与 PostgreSQL 验收入口见 [FRAMEWORK_ACCEPTANCE.md](FRAMEWORK_ACCEPTANCE.md)。
同一契约需要多份实现时使用 `ProvideContractNamed` / `ResolveNamed` / `RemoteNamed`，
保持实例名与 tenant / merchant 身份分离。

同一类型需要注册多个扩展实现（例如 Provider/Channel Factory）时，使用独立的
Contribution 集合，而不是将 `ProvideNamed` 当作枚举 API：

```go
import (
    "context"

    "github.com/forgeplex/appkit"
)

type ChannelFactory interface{ Name() string }
type slackFactory struct{}
func (slackFactory) Name() string { return "slack" }

type channelModule struct{}
func (channelModule) Name() string { return "channel" }
func (channelModule) Register(reg *appkit.Registry) error {
    appkit.Contribute[ChannelFactory](reg, "slack", func(*appkit.Registry) (ChannelFactory, error) {
        return slackFactory{}, nil
    })

    reg.Setup(func(context.Context) error {
        factories, err := appkit.ResolveContributions[ChannelFactory](reg)
        if err != nil {
            return err
        }
        for _, contribution := range factories {
            _ = contribution.Name   // 稳定的组合名称
            _ = contribution.Module // 声明该实现的 Module
            _ = contribution.Value
        }
        return nil
    })
    return nil
}
```

`Contribute` 仅能在 `Module.Register` 中声明；同一类型内名称必须唯一，不同类型可复用
同名。构造器在启动依赖解析阶段 eager 执行一次，只能解析普通 Registry binding；
`ResolveContributions` 在所有条目构造完成后（例如 `Setup`）返回按名称排序的新切片。
名称只用于装配和排序，不是 tenant、授权或隔离边界；选择优先级和 fallback 由消费方负责。

完整可执行示例、JSON 协议、退出码和恢复限制见 [AGENT_WORKFLOW.md](AGENT_WORKFLOW.md)。

## 可选业务引用：refs

需要跨产品复用的资源可以显式声明 `Refs refs.Values`：PSP 的订单保存
merchant、merchant account、channel group、channel 四个具名引用，另一种订单可以只引用 store。
框架不生成所有模型共用的 BaseModel，不自动给所有表加列，也不把引用加入 `callctx`。

在资源的共享契约中用 `refs.Spec{Domain, Resource, Version, Definitions}` 定义允许的键、
目标资源、ID 格式、必填和不可变规则，经 `refs.NewSchema` 构造后由组合根选择并注入。
不能在同一资源契约版本下让不同应用悄悄使用互不兼容的定义。

域写入口使用 `Schema.DecodeJSON`（或 `Validate`）校验完整值；更新使用
`ValidateUpdate(before, after)` 校验两个完整快照；查询用 `ValidateFilter` 校验部分条件。
这些都只做值与规则校验：业务适配器仍须经契约确认账户属于商户及调用者有权使用，
契约查询放在本地写事务之前；写入订单、refs 和 outbox 在同一域事务内完成。
并发更新须配行锁或数据库版本检查，不能靠内存中的 immutable 校验防止覆盖。

契约 YAML 的显式 `type: refs` 生成 `refs.Values`，不强制所有 DTO 带 refs。
JSONB 存储适配、组合查询 SQL、索引迁移和真实归属契约仍由域实现，本轮不自动提供；
引用筛选也不替代可信 tenant 与 RLS。该新增能力不在已发布的 v0.9.1 中。

在 AppKit 仓库根目录可以直接验证：

```sh
go run ./examples/refsorder
go test ./refs ./examples/refsorder
```

示例只使用内存值和明确标注的授权/归属测试桩，无需数据库、服务或业务密钥。
完整 API、版本约定、JSONB 查询说明和范围边界见 [REFS.md](REFS.md)。

## 定位架构检查问题

在仓库根目录执行以下命令。

```sh
appkit rules
appkit rules -json AK004
appkit check -json
```

第一条列出规则、执行方式、对应测试及覆盖边界。AK016 至 AK019 分别涉及编译、数据库、认证入口与独立审批。运行本地 check 不会执行这些验收。第二条按编号查询目录规则的依据、正确位置、修复建议和示例。最后一条在标准输出返回诊断数组。severity 为 error 时命令失败，advice 只提供建议。规则编号定位检查类别，reason 说明具体问题。空数组表示当前项目本地检查没有发现问题。工作流是否受保护以及审批是否独立，需要在托管平台核验。

### 自动修复

在项目根目录运行 `appkit fix`。它把应用生成、领域规则同步和 internal 下手写 Go 文件的格式调整合为一个可恢复的文件计划。要先审查时使用 `appkit plan fix`，再经现有 apply 命令应用同一个计划。两者均不执行迁移。缺少应创建的迁移、生成物存在未验证的手改、源文件格式错误或计划输入变化时停止，先处理原因再生成。权限和业务规则仍需独立审查。

### 普通操作的业务文件

对普通操作 GetItem，在 internal 下的领域包内使用 usecase_getitem.go 和 usecase_getitem_test.go。操作名按 ASCII 小写拼接，文件名保持唯一。查询由 *Service 的 GetItem 方法实现。写操作 CreateItem 对应 usecase_createitem.go 中的 createItem 函数，事务由生成的服务方法控制。测试分别使用 TestGetItem 和 TestCreateItem，调用真实实现并用 testing.T 的失败方法断言结果。改名时同步重命名这对业务文件，重新生成后检查是否有残留。AK015 检查文件归属和测试结构，测试结果由 Go 测试执行器验证。

声明操作后执行 `appkit add GetItem`。需要预览时执行 `appkit plan add GetItem` 并使用 apply 应用审查后的计划。创建操作只写不存在的业务文件，生成的业务实现默认返回错误，测试默认失败，必须补齐真实行为。领域脚手架提供 `make add OPERATION=GetItem`。领域与组合项目共用 `make plan`、`make apply PLAN=文件 DIGEST=摘要`、`make fix` 和 `make verify`，其中 make plan 规划确定性修复。

### 第三方技术依赖

在适配器内使用经批准的 SDK，并在 libraries 中登记完整包路径。批准某个包不会自动批准子包。依赖模块版本变更需要重新审查。领域实现通过端口调用适配器，不直接引入外部 SDK、SQL 驱动或网络客户端。标准值类型、已声明契约和框架管理的驱动按其所属位置检查。源码检查覆盖生产 Go 文件，测试文件仍检查跨域实现边界。平台审批需要独立提供基线、工具和批准来源。
