# 从声明到用例

本页适用于 `.appkit.yml` 的 `version: 2`。AppKit 决定入口、调用顺序、框架依赖与检查方式。领域决定业务规则、对象授权和业务唯一性。旧版和缺少版本的项目声明会直接报错。协议、数据库授权和事件文件有各自的版本号。

## 升级已有项目

消费方法、业务错误码与事件消费要求均可逐项启用。保持原声明时无需补录。先在独立环境对照生成物与现有测试，再按需采用以下检查。

- 升级前先用[迁移盘点](MIGRATION_INSPECTION.md)核对各目标的入口和未挂载项，按[跨仓顺序](UPGRADE_PLAN.md)检查依赖版本和契约包差异。
- 用[双向契约检查](CONTRACT_COMPATIBILITY.md)区分客户端和服务端的风险，再用编译后的客户端互调。在各目标测试中执行[操作装配预检](OPERATION_PREFLIGHT.md)，核对实际注册结果和运行依赖。
- 在调用方选择[消费方法](CONSUMER_METHODS.md)，对照变更前后的独立边界报告。授权仍由提供方执行。
- 按[验收与迁移](#验收与迁移)启用 `errorCodes`。变更存量次数或撤回限制时一并审阅审批范围。
- 在组合宿主核对[事件清单](EVENT_INVENTORY.md)，按目标配置[消费要求](EVENT_POLICY.md)，再用真实处理器验证投递和去重。

回退时先撤回检查参数及新声明，恢复匹配的生成物、契约版本和校验和并复核范围变化，再切换工具和框架依赖。重新执行生成物核对、编译和测试。

v0.22.0 统一了启动和事务写入，v0.23.0 移除了独立数据库快照工具。两次升级都需要改造使用方。已有独立边界检查的仓库，先由维护者核对[首次接入与破坏性升级](BOUNDARY.md#首次接入与破坏性升级)。应用清单已经是 v2 的仓库也可能需要重新建立基线。

1. 在独立分支里同时更新主模块和实际使用的嵌套模块。明确领域名或系统名、Go 模块、数据库与租户能力。把可导入的契约包列在 `packages`，提供者、消费者和远端配置按实例声明。仅引用值类型无需虚构 Service。不要批量修改 `contract/contract.yaml`、契约或事件文件的版本。
2. 按下文迁移接口、服务和持久化代码，先对照现有测试保留业务约束。移走已完成迁移的同名手写入口，再运行 `appkit gen app`。生成器不会替你覆盖手写文件。域仓运行 `appkit sync`。数据库域按[迁移说明](GUIDE.md#数据库域升级)清理旧工具后，再生成代码。
3. 移除 `bootstrap.Main`、`MainWithSecurity`、`Run`、`RunWithSecurity` 和 `RunOptions` 的调用。服务入口统一由 `entry.Main` 接管。PostgreSQL 宿主的安全配置来自 `bootstrap.Options.Security`。宿主集成测试复用生成的 `withTargetBindings`，确保与命令入口挂载相同的操作。
4. 删除 `pgtx.From` 调用。生成的命令通过 `Atomic` 获得 `*pgtx.Writer`，交给 sqlc、`outbox.Publish` 和 `audit.Record`。在持久化适配器需要从事务回调取执行器时，使用 `pgtx.Bound(tc, pool)` 并将同一个 `tc` 传给 SQL。失效或错误的事务返回 `ErrWriterScope`。独立查询经 `View` 在只读事务中完成。不要给远程请求包一层数据库事务。
5. 运行 `make gen`、`GOWORK=off go mod tidy`、`make verify`，在一次性 PostgreSQL 上核对写入、回滚和事件数量。每个嵌套模块独立测试。用已发布版本从干净目录再跑一次，检查生成物无漂移。

### 域的独立契约模块

每个域在 `contract/go.mod` 声明独立模块，路径为根模块路径加 `/contract`。
仅有权限目录或尚无普通接口的域也遵守此规则。System 不需要为组合查询额外拆分模块。
已有域迁移时，在 `contract` 目录执行 `go mod init <根模块路径>/contract`，将
AppKit 依赖固定为根模块使用的版本。在该目录执行 `GOWORK=off go mod tidy` 和
`GOWORK=off go test -mod=readonly ./...`。已存在的契约模块沿用原路径。
发布契约后按依赖关系更新提供方与消费方，再分别验证根模块。根目录的
`go test ./...` 不包含嵌套模块。

## 按业务能力拆分契约和 HTTP 入口

`.appkit` 文件使用[专用语法](DSL.md)。旧版 YAML 与 `syntax = "v1"` 写法先用 `appkit gen app -migrate-syntax` 预览，核对摘要后显式应用。

已使用 `contract/contract.yaml` 的仓库继续沿用原命令。采用[领域与 HTTP 分离声明](adr/0417-domain-and-http.md)的项目，每份事实只改一个地方。不能在同一个域同时保存两套普通操作，也不能在同一个目标把 `exposure` 与 `http` 并用。

- 复制[商户契约](../internal/gen/testdata/roles/contract/merchant.appkit)到示例域的 `contract/merchant.appkit`。个人资料与运营详情可见字段和权限不同，分别使用 GetMerchantProfile 和 GetMerchantDetail。只改变 URL 或查询范围时，复用 GetMerchantProfile，并由领域在取数前检查对象归属。写入费率的 UpdateMerchantFee 单独要求 fee_update 和逐笔确认 update_fee，回执仅含 id。需要由事件触发的普通写入单独声明 inbox 主题，不能借事件跳过逐笔确认。
- 宿主的 [ops](../internal/gen/testdata/roles/http/ops.appkit) 与 [self](../internal/gen/testdata/roles/http/self.appkit) 文件放在 `http/` 下。各目标在清单中声明 `http: self` 或 `http: ops` 和对应 session。自助示例使用 `session: {provider: sessions, policy: selfSession, permissions: ["merchant:profile_read"]}`。仅当可信租户和目标一一对应时才可使用 principal.tenant_id。身份提供方须核验签发方、受众和当前会话。授权上限由独立边界评审，禁止从路由清单自动增补。
- 在领域目录按操作执行 `make add OPERATION=GetMerchantProfile` 和 `make add OPERATION=GetMerchantDetail`。已有文件受保护。补齐生成骨架中的 Authorize 方法、业务实现及测试，执行 `make gen` 和 `make verify`。禁止手改 Handler、SDK 和装配。
- 在域或宿主根目录运行 `appkit gen app -fmt -check` 只检查声明格式，`appkit gen app -fmt` 一次格式化当前仓库的声明。先解决未定义权限、冲突路由等错误，再执行生成命令。

从宿主根目录运行下列命令，指定实际依赖对应的域工作副本。

```sh
appkit viz -root . -domain ../merchant -explain merchant.GetMerchantProfile -json
appkit viz -root . -domain ../merchant -explain merchant.GetMerchantDetail -json
appkit viz -root . -domain ../merchant -explain merchant.UpdateMerchantFee -json
```

Mounted 表示该系统目标显式选择了这条绑定。false 表示未挂载。检查的范围仅为指定域和当前系统声明。此命令不连接线上实例，也不校验工作副本和已发布版本相同。Runtime 列出的会话有效性、精确权限、对象授权、回放及事务内复核仍须在运行时满足。若自助目标误选管理详情，按报错中的入口和操作位置修正绑定，保持已批准的自助权限上限。

### 只交付一个目标的 HTTP 契约

对单个域提供的普通非分页 HTTP 目标，使用同一份域工作副本和系统声明导出。命令将完整结果写到标准输出。先在临时目录检查成功产物，再交付给对应调用方。

```sh
appkit gen app -dir . -domain ../merchant -target self -export openapi
appkit gen app -dir . -domain ../merchant -target self -export go
```

Go 产物包含请求类型、构造相对路径请求的 HTTPRequest 方法和带 data 的响应类型。调用方负责可信地址、会话和发送。自助示例使用 `sdk.GetMerchantProfileRequest{}.HTTPRequest(ctx)`，无须传入身份字段。运营写入的方法需要额外传入幂等键和逐笔确认凭据。只读请求不会自动变为写入。完整域服务的 SDK 与 OpenAPI 包含域内 RPC，不能作为面向用户的 HTTP 契约分发。

目标引用其他域、超出权限上限、使用分页信封或缺少明确绑定时，导出命令会报告错误并停止，避免交付不完整清单。导出文件不用于挂载，也不写回领域或系统声明。

### 先在隔离副本比对独立域

以下迁移只支持普通操作且不带 exposure 的独立域。先固定依赖和使用方清单，在隔离分支上核对旧版本的 `make verify`。将审阅过的单文件候选契约保存在仓库之外，保留原有权限目录（包括原有 read 和适用的 read_all）、操作名、动作、字段、校验、事件和执行约束。区分固定输出和依赖角色临时裁剪的输出。后者须先决定如何拆分权限和使用方，不能自动迁移。先在各自的 usecase 文件补齐并测试 Service.Authorize 方法。检测到同名方法只能说明存在此声明，具体签名、对象范围和取数顺序仍须编译和业务测试确认。

```sh
appkit gen app -migrate ../candidate.appkit
appkit gen app -migrate ../candidate.appkit -apply "$REVIEWED_DIGEST"
appkit gen app -check
make verify
```

第一条命令只读，核对 Operations 中原先的派生路径、字段、权限和实现，检查 Changes 的范围，再将 Digest 赋给 REVIEWED_DIGEST。原路径只说明原操作可以如何挂载，实际开放面需另查宿主。只有操作模型、权限码及挑战要求、服务 SDK 和 OpenAPI 等价才能进入应用步骤。工具把旧声明退出、新声明写入及装配更新放在同一工作区计划中。预览之后文件变化需重新审核。已应用相同候选且生成物一致时没有额外改动。

域迁移不更新依赖版本或使用方。原有宿主仍需固定旧依赖，直至按实际目标逐一核对路由和身份策略、迁移绑定并一起切换依赖。新域无法使用旧 exposure 挂载。组合宿主、协议适配器、签发方映射和多仓依赖切换不由上述命令推断或修改。

### 迁移宿主手写 HTTP 注册

对已声明 `targets` 的 System，先按[接口归属表](DSL.md#system-自有接口和已发布的域协议)确定处理器所在包。保留现有 `adapters.transport` 和目标的权限边界。只在可信的本地工作副本执行迁移，预先准备好本机 Go 工具链和固定依赖的缓存。这个显式命令会调用 Go 的包加载和类型检查，生成、检查、独立审批仍按声明读取。

```sh
appkit gen app -dir . -migrate-http
appkit gen app -dir . -migrate-http -apply 'sha256:...'
appkit gen app -fmt -check
appkit gen app
appkit gen app -check
appkit check
appkit viz -root . -lint -category declaration -json
appkit viz -root . -lint-routes -json
```

1. 在每个实际的模块根先运行第一行。若发布包含额外构建标签，两次迁移命令使用相同的 `-tags feature,other`，并分别验证默认与带标签的编译。迁移只读取当前构建能解析的注册，未启用的位置仍在清单中。工具跟踪路径和权限的字符串常量来源。引用其他条件编译文件、平台限定文件或来源无法核实的常量时保留原注册。首次写入前核对全部构建配置。
2. 审阅 JSON 的 `HTTP`、`SourceReaders` 和 `Changes`。有 `service` 的位置已保留原接收者、注册顺序、闭包求值位置及条件。工具把可确定的常量和连续的 `// @route` 转到 `http/*.appkit`，只替换注册表达式。手写业务、签名、会话和响应处理保留。检查依赖旧 Go 文件布局的测试，沿用真实接口和权限断言。
3. 有 `reason` 的位置仍需核对。对按 `RouteMeta.Pattern` 选择的现有协议，`suggestions` 只在锁定的域能覆盖整组路径和访问类别时给出候选。核对实际模块、目标、监听面、签名策略与生命周期后，在对应目录的服务中声明 `@expose`，用生成的选项替换旧转发。工具不会删除宿主初始化或开关。动态前缀、参数化包装、非当前构建和已存在的适配器声明不会被静默覆盖。
4. 用本次预览的完整 `Digest` 写入。输入改变时重新预览。`AlreadyApplied` 表示本次无可写改动，仍要检查 `reason`。同一目录已有声明时，将新增接口加入原文件，禁止另建平行路由表。生成后用 `git diff` 核对手写文件和受管文件的归属。
5. 用同一组配置运行原版和候选版。按目标比较 `Routes()` 的监听面、模式、主体、权限、方案和策略，并覆盖匿名、拒绝、成功和流式协议。不再二次装配时，路由所属模块会回到原域。`viz` 的 `unresolvedSites` 统计无法静态展开的直接注册位置。`partial` 的文档比例只描述已识别项，`unresolved` 和 `not_applicable` 分别表示尚未识别出路由、无检查对象。回退时一起恢复源码、声明、生成物和依赖。退役整个包时，先移除 HTTP 声明和调用，运行 `appkit gen app` 清理生成物，再撤销清单的目录授权。

### 核对并迁移显式宿主入口

先固定旧域、旧宿主和待审阅的域候选。旧宿主使用具名 targets，各目标通过 exposure 显式选择同一个域的普通用户操作，已配置 provider 和 policy。为审查保留旧域工作副本，其中要有经核对的原有生成物、用例、授权方法和测试。

在仓库外建立候选目录，放入三个来源。

- `domain.appkit` 与独立域预览时使用的候选一致，用于核对旧路径、字段来源、权限与 SDK。
- `.appkit.yml` 保留原模块和目标。只把相关目标的 exposure 换成 http 与已批准的 session，权限上限恰好覆盖原有操作。
- `http/<入口集>.appkit` 逐条保留方法、路径、字段来源、受众、认证提供方和策略。未挂载操作不能借迁移开放。无 HTTP 的目标保持原声明。

```sh
appkit gen app -dir . -domain ../old-domain -migrate ../reviewed
appkit gen app -dir . -domain ../old-domain -migrate ../reviewed -apply "$REVIEWED_HOST_DIGEST"
appkit gen app -check
```

预览核对 Routes 和 Changes 后再设置 REVIEWED_HOST_DIGEST。审批摘要同时绑定旧域迁移计划和宿主变更，写入事务只覆盖宿主。工具不会更新依赖。分别固定并验证新的依赖和宿主装配，再进行跨仓验收。组合查询、跨域绑定、预设、签名 API、改变身份来源和扩大权限的情形必须另行评审，禁止把旧路径参数自动改成可信身份。

## 一个 Agent 接手一个仓库

新建域使用 `contract/<域名>.appkit`，操作示例见[专用语法](DSL.md)。本节 YAML 示例适用于已有 `contract/contract.yaml` 的项目。保留现有挂载和授权时，按[域内服务语法迁移](DSL.md#保留域内服务的现有入口)直接转换根声明。先读 `.appkit.yml`、现有契约和本仓的 `AGENTS.md`。应用只需检出本仓和取得固定版本的依赖。常规接口改动依次运行下面两条命令。

```sh
make gen
make verify
```

```text
contract/contract.yaml → 生成 HTTP 适配器 → 具体 Service → 本域接口 → PostgreSQL 适配器 → sqlc
                         Inbox ──→ 同一个写用例
.appkit.yml   → 依赖许可、实例绑定、模块和宿主 → 每个服务二进制唯一的 main
```

| 需求 | 手写位置 |
|---|---|
| 增、改、重命名、删除普通 JSON 操作 | `contract/contract.yaml`、相应的用例与测试 |
| 查询或写入数据库 | 本域接口、`internal/postgres/` 的实现、`db/queries/`，需要改表时追加迁移 |
| 改变跨域依赖 | `.appkit.yml` 和版本依赖，运行 `appkit sync` 刷新域仓规则，独立审查权限差异 |
| 新增组合查询 | 单入口 System 的 `contract/contract.yaml` 和 `packages[].consumes`，与域共用 `make add`、用例和测试检查。禁止组合仓持有数据库写入能力。 |
| 组合已发布域 | System 的 `modules`、依赖版本和运行配置 |
| 增加远程绑定 | 目标宿主的 `packages[].remotes` 与 `internal/remote/provider.go` |

不手写 `main`、`init`、Router、中间件、Handler、消费者或 `internal/module`。生成目录的变动和调用方向由 `appkit check` 复核。需要新协议、后台任务类型或新的外部适配能力时先在框架中扩展声明和验收。流式契约、嵌入式宿主和一次性命令按其工作负载验证。

### 创建新仓库

使用同一发布版本的 CLI、运行时和 lint 模块。首次安装依赖后提交 `go.mod` 与 `go.sum`。下列示例需要包含 v2 功能的版本。开发分支的源码联调不能充当正式依赖验证。

```sh
appkit new domain catalog
cd catalog
make gen
GOWORK=off go mod tidy
make verify
```

默认域使用 PostgreSQL。租户域用 `appkit new domain catalog -tenant`，纯查询且不需要数据库的域用 `appkit new domain labels -no-db`。两项互斥。组合仓通过 `appkit new system shop` 创建，按下文选择域。首次生成或新增依赖需要 `go mod tidy`，日常验证不应更新模块文件。`appkit dev` 仅供主动多仓联调。

## 先确定谁负责结果和恢复

以管理员批准后请求外部服务为例，审批和同步响应不足以决定入口。先看谁保留最终状态、谁负责查证。

| 业务事实 | 唯一路线 | 生成与校验 |
| --- | --- | --- |
| 本域只需原子提交，允许稍后通知 | 本域命令，需通知时同事务写 Outbox | 命令函数使用 `CommandScope`，Inbox 复用命令与授权 |
| 本域记录任务并负责恢复，当前请求还要等结果 | `create` 绑定 `awaitJob` | 已声明任务和必填 UUID，提交后才派发，未知结果查证 |
| 外部持有最终状态，调用方只需本次结果或回执 | `dispatch`，包括平台即时控制 | 用户权限和对象授权、逐笔确认，无本域写入能力，禁止自动重发 |
| 当前用户获取或回答认证挑战 | `handshake` | 固定挑战或确认编号，不能提交业务写入 |
| 调用本域已经发布的单次 V2 能力 | `invoke` | 类型和请求上限来自同名方法，不接受第二份输入映射或限制 |
| 查询敏感授权或使用授权 | 只查用 `inspect`，消费用 `redeem` | 检查授权和用途，消费另需本次尝试，不能复用查询 |
| 双向流、二进制或第三方规定的线协议 | 协议适配器 | 受管资源路由保留，删除操作也不能改由手写协议接管 |

生成器能核对声明、绑定和函数签名。谁是最终权威、任意第三方路径是否真的需要专有协议仍须审查调用链和失败恢复。禁止改名后把普通 JSON 交给协议适配器，或将外部变更藏进普通命令。评审时要求给出实际线协议差异与重试证据。

## 一个读取和一个创建操作

把旧的 `api/http.yaml` 迁入 `contract/contract.yaml`，移除旧文件。两份声明并存会导致生成和检查失败。每个普通操作只声明 `name`、`resource`、`action`、输入、输出、访问策略及所需的校验或事件绑定。删除原有的 `kind`、`method`、`path`、`success` 和 `idempotency`。受管契约不允许并列声明 `methods` 或 `mode`。

迁移现有接口时，先核对调用方与已发布的报文，保留业务约束和权限测试。移除原有普通 Handler、重复 DTO、协议组和手工绑定。逐个核对独立宿主和组合宿主的 [exposure](#宿主开放操作)，包括不应开放的目标。同步修改客户端和测试，读取统一的 `data` 响应。只有契约声明、没有宿主绑定的操作不会注册 HTTP 路由。

普通操作的 HTTP 路径与权限取自 operations。生成独立契约包时，同一声明派生 Service、进程内包装、RPC 客户端、服务端与 RPC OpenAPI。RPC 固定使用 POST /rpc/<domain>/<operation>。契约包本身不会启动服务或注册路由。运行 `make gen` 会同时更新 contract/api 下的 SDK。应用装配与 SDK 共同参与同一文件计划，任一受管文件存在手改时拒绝覆盖或删除。权限、认证及事务仍须在提供方执行。

在 `catalog` 域中，`contract/contract.yaml` 声明普通操作和特殊协议。下面的输入与[可执行验收](../internal/acceptance/managed_test.go)一致。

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

`name` 决定方法、输入和输出类型。`make gen` 生成路由、权限目录、输入和输出类型、字段映射、用例签名检查、模块装配和 `api/http.gen.md`。重命名或删除会清理经校验的旧操作文件。生成器拒绝覆盖被手改的文件。业务实现及测试由开发者同步重命名或删除。

- 声明 `resource: <domain>/v<非零主版本>/<资源>` 与 `action`。由框架决定路径、方法、读写种类和成功状态码。输入键和输出键为小写蛇形命名。`id` 对应 `ID`。无输入时显式写 `input: {}`。
- 输入默认必填，只读查询可声明可选筛选项，命令和敏感搜索正文可声明可选标量字段和顶层可选对象或数组。路径和查询参数使用字符串，POST、PUT 和 PATCH 正文也允许声明对象和数组，来源为 `path.id`、`query.<字段>` 或支持正文的操作的 `body.<字段>`。查询串上限 8192 字节，请求体上限 1 MiB。请求体必须与声明匹配，普通命令没有 `body.*` 字段时必须发送零字节正文，`{}`、`null` 和空白字符都会被拒绝。有正文时用 `application/json` 提交 JSON 对象，即使所有正文字段都可选，全部省略时仍要发 `{}`。多余、重复或缺失必填字段均拒绝。
- 普通操作只投影声明的字符串、数组和对象。私有数据不会因结构体增加字段而自动公开。
- 公开操作通过 `callctx.ClientIP(ctx)` 读取客户端地址。默认采用 TCP 对端。反向代理前的宿主在装配时一次性传入 `appkit.PublicClientProxies(prefixes...)`，并确保可信代理追加连接来源。框架只在对端属于可信网段时从右向左读取 `X-Forwarded-For`，最多读取 4096 字节。链缺失、超长、在可信段中断或全部为代理时返回无效地址。用例若依赖地址限制尝试次数，应先检查 `IsValid()`，无法识别就拒绝。地址不证明身份，也不随契约调用传播。
- 按 ID 读取声明 `action: read`，GET 固定 200。公开读取必须明确 `public: true` 并独立审查。其他操作要求本域 `permission`，同一权限的 `challenge` 设置必须一致。写入要求数据库和 `Idempotency-Key`。create 生成 POST 集合路径，返回 201。read、replace、patch、delete 依次生成 GET、PUT、PATCH、DELETE，路径追加 /{id}。action.approve 生成 POST /{id}/actions/approve，其他业务动作遵循相同格式。除 create 外均返回 200。DELETE 不接收正文。成功响应通过 data 包裹，失败响应保持 RFC 9457。框架按操作种类确定幂等策略。
- 受保护请求经身份清洗、请求 ID、恢复、日志、追踪、身份验证及路由授权后进入生成的输入解析。业务错误用 `apperr` 返回，框架统一输出 RFC 9457。缺身份、缺权限或解析失败不会进入用例。
- `tenant: true` 的受保护操作还要求已验证用户的租户与 `callctx` 中的租户一致且非空。标准身份验证器从已经验证的声明填充二者。缺少范围或冲突返回 403。匿名请求仍为 401。公开读取和探针保持原语义。租户 Inbox 使用受信任的投递上下文，事件记录中的租户不能与之冲突，消息体没有授予身份的作用。
- 受管写操作在进入对象授权前校验唯一的 `Idempotency-Key`，空值、首尾空白、控制字节、重复或超过 256 字节均拒绝。随后执行当前对象授权，最后才能占键或回放结果。不同业务主体的授权规则由领域实现。受管代码不追加另一层幂等中间件。

### 查询

运行 `make add OPERATION=GetItem`，在 `internal/catalog/usecase_getitem.go` 实现业务方法。对象授权属于用例。这里假定拥有读取权限的用户可看目录中所有项目。

```go
func (s *Service) getItem(ctx context.Context, in GetItemInput) (GetItemOutput, error) {
    return s.store.Item(ctx, in.ID)
}
```

将 `Item(context.Context, string) (GetItemOutput, error)` 加到本域 `Store`。在 `internal/postgres/` 实现 `(*Store).Item`，用 `s.read` 的只读回调和 `sqlc.New(db)`，传递回调的 Context。GET 的输出仅含 `id`、`title`。无库域直接用本域数据或已声明的契约依赖。

### 创建与重试

运行 `make add OPERATION=CreateItem` 后，补齐 usecase_createitem.go 和独立测试。生成器负责 `(*Service).CreateItem` 的事务入口。框架生成 `CreateItemOutput`，领域实现以下两个函数。

```go
func (s *Service) AuthorizeCreateItem(ctx context.Context, in CreateItemInput) error
func createItem(ctx context.Context, w CommandScope, in CreateItemInput) (CreateItemOutput, error)
```

1. `AuthorizeCreateItem` 在本次请求回放前执行，可读库。不能确认当前身份、租户和对象访问权时返回错误。写事务内仍需用约束或条件写保护并发变化中的业务前提。
2. `createItem` 在事务中通过消费方 `Writes` 接口操作。实现位于 `internal/postgres/` 的 `*Writer`，只用 `sqlc.New(w.db)` 和命令收到的 `ctx`。事件用 `w.Publish(ctx, event)`。需要审计时由同一适配器把 `w.db` 交给 `audit.Record`。不得保存写入能力、回退连接池、开独立事务或在写入期间调用远程服务。
3. 任何失败都返回错误。执行器在写入前核对事务、连接池、角色和租户作用域。传入外层请求 Context、其他事务、失效句柄或在租户域用跨租户只读权限申请写入时拒绝。合法派生 Context 与同作用域的受管保存点仍属于同一次提交。
4. 同一个 HTTP 键按当前用户与租户隔离，指纹包含全部解析后的业务输入。业务提交与响应记录之间可能中断。为命令选稳定的业务标识，在同一事务保存唯一效果并能恢复原结果。验收示例对相同 `id` 校验 `title`，只在首次插入时发事件。HTTP 去重无法替代这个约束。
5. 需要事件入口时填写 `inbox`。投递数据为按用例输入名组成的 JSON，例如 `{"id":"c","title":"Event","code":"ok"}`。事件投递不能继承上游事务，生成入口会在调用授权前拒绝此类投递。每次正常投递先解码并执行相同授权，再以消费者和事件 ID 去重。Inbox 占位、业务和 Outbox 一起提交或回滚。事件必须具有可信来源，不能用载荷自报用户身份。RPC 重试独立遵循契约声明。

完整样例见[领域用例](../internal/acceptance/testdata/managed_item.go.tmpl)、[消费方接口](../internal/acceptance/testdata/managed_store.go.tmpl)、[持久化实现](../internal/acceptance/testdata/managed_postgres.go.tmpl)和[请求、丢失响应与投递测试](../internal/acceptance/testdata/managed_delivery_test.go.tmpl)。其中计数器、模拟身份和故障开关只用于验收。

### 平台即时控制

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

将旧的 `SignalPause` 和 `/signal` 一起迁移到 `DispatchPause` 和 `/dispatch`。同步更新目标 exposure、客户端、测试和权限核对，不注册旧路由。实现 `AuthorizeDispatchPause` 在消费确认前核对当前操作者和目标。验证主数据库不可用时仍能控制，丢失响应后通过查询查证。

### 签发与回答认证挑战

在业务命令需要用户确认之前，认证域可以用 `action: handshake` 签发或校验一次挑战。它仅供非嵌入式租户域使用。平台身份单独声明 `scope: platform`。宿主必须同时指定 `audience: user`、实时会话的 `provider` 和 `policy`。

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

两个入口分别为 `POST /catalog/v1/starts/handshake` 和 `POST /catalog/v1/finishes/handshake`。只接受逐项投影、有界的正文标量。回答挑战时，除必填的 `challenge_id` 外还需要必填的敏感凭证字段。入口拒绝查询参数、幂等键和已有确认头。响应禁止缓存。

用户身份、当前会话和业务权限通过后，生成的 Service 只允许本次请求进入对应私有方法一次。认证域负责校验用途、绑定操作和请求内容、核验凭据并原子消费限时挑战。调用方不得自动重试。业务命令仍须通过原有逐笔确认策略验证和消费确认编号。不得在挑战步骤执行业务写入。

### 向外部权威服务提交变更

用户逐笔确认、由独立服务保存最终结果的写操作使用 `action: dispatch`。例如向独立配送方申请撤回寄件。
如果本域持有业务事实、需要落库、投递事件或保存可回放的结果，应使用受管命令。
外部变更不提供写入器，不能保证跨系统原子性。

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

由此生成 `POST /catalog/v1/recalls/dispatch`。当前租户用户通过 `ConfirmCommands` 绑定确认器。
只有跨租户的平台用户操作才声明 `scope: platform` 并使用 `ConfirmPlatformCommands`。
在 `internal/catalog/usecase_dispatchrecall.go` 中实现只读的 `(*Service).AuthorizeDispatchRecall(ctx, in) error`
和 `(*Service).dispatchRecall(ctx, in) (DispatchRecallOutput, error)`。前者核对目标归属和当前权限，
后者把请求交给权威服务，权威服务仍需在执行时核实授权与状态。确认器必须原子消费
`X-Action-Auth-ID`，核实操作、身份、方法、请求目标和原始正文。每次尝试都要独立确认。
审计时可用 `appkit.ConfirmedOrigin(ctx, "catalog.DispatchRecall")` 读取本次已消费确认的连接对端、Host 和 User-Agent。
这些值仅作审计，不能用于授权。Host 和 User-Agent 由客户端提供，对端可能是反向代理。
禁止查询参数、`Idempotency-Key` 和继承事务。框架不缓存回执、不自动重试。
调用超时或响应丢失时，先通过独立查询或对账确认外部结果。禁止把未知结果视为失败并重新提交。

平台即时控制也走 `dispatch`。例如暂停一个由外部调度器持有状态的任务。使用 `scope: platform`、独立权限和逐笔确认。只返回 `receipt` 时，输入必须是有界标量，回执最长 128 字符。对象授权必须独立于主库，目标在执行时复核。控制后用 `current` 查询实际状态，并测试主库故障和响应丢失。原 `signal` 声明、操作名和调用地址须一同迁移为 `dispatch`、`Dispatch…` 和 `/dispatch`，补齐 `AuthorizeDispatch…` 和权限绑定。旧确认不可复用。

若外部权威服务只交付一次敏感回执，必须在声明中加入必填的 `command_id: body.command_id`
及其 `format: uuid` 规则。回执字段使用 `sensitive: true` 和 `max_length`，不得复用输入字段。
生成的输出及契约回执整体脱敏。客户端不得记录响应内容。外部服务必须在执行时原子核对
操作主体、命令编号及请求内容，禁止重新签发同一命令的敏感结果，即使用户重新确认。
框架不会为外部结果创建本地去重记录，也不能保证外部服务已执行去重。
验收须覆盖撤权、重复确认、同一命令再次获批、执行后断连和无法判定执行结果的情况。

### 在原请求中返回持久任务的决定

当前租户的创建命令需要同步返回外部决定，且本域负责任务记录和恢复时，在操作上声明 `awaitJob: Decide`。`Decide` 必须已在项目的 `jobs` 中声明。普通 JSON 操作可直接绑定任务，无需声明特殊协议。使用非嵌入式 PostgreSQL 租户域，输入包含 `command_id: body.command_id` 并设为必填 UUID。不能与快照、Inbox、跨租户写入、敏感响应或缓存失效组合。只需受理回执的命令仍直接返回受理状态。

以 `CreateItem` 为例，保留正常的 `AuthorizeCreateItem` 和 HTTP 幂等检查。命令在同一事务写入业务请求、请求摘要和初始任务，返回本域持久任务键。相同主体、命令号和内容返回同一键，内容变化必须拒绝。用例提供以下函数。

```go
func createItem(ctx context.Context, w CommandScope, in CreateItemInput) (string, error)
func (s *Service) loadCreateItemWork(ctx context.Context, key string) (*JobWork, error)
func (s *Service) readCreateItemResult(ctx context.Context, key string) (CreateItemOutput, error)
```

提交成功后，生成的 Service 按键读取已提交的任务。只有从未执行且立即可运行的任务允许尝试首次发送。框架沿用声明的超时和任务策略，先持久化 Checking，再调用外部服务。最后重新加载，只有同一键的 Complete 可以读取并校验返回值。未完成的请求返回错误，调用方应按原命令号查证。

按键加载和后台 `NextDecide` 必须使用同一个任务实现。按键读任务和结果时核实租户、请求归属和当前授权。后台处理器使用调度锁，请求路径不使用调度锁。两者竞争时，存储必须以任务键和原修订号原子比较更新，未命中必须返回错误。结果和完成状态应一并持久化。超时或结果未知时由后台核对，HTTP 重试不得替代后台核对。框架无法保证远端效果恰好一次，域需提供原始业务标识、重复提交约束及对账测试。

### 命令需要先读外部进度时

例如，新建订阅只处理创建时刻之后的事件。为创建命令声明 `snapshot: {head_seq: int64}`。框架生成私有的 `createSubscriptionSnapshot`，用例文件补齐以下签名。

```go
func (s *Service) loadCreateSubscriptionSnapshot(ctx context.Context, in CreateSubscriptionInput) (createSubscriptionSnapshot, error)
func createSubscription(ctx context.Context, w CommandScope, in CreateSubscriptionInput, snapshot createSubscriptionSnapshot) (CreateSubscriptionOutput, error)
```

`loadCreateSubscriptionSnapshot` 从已验证的上下文取租户，通过消费方只读端口取事件游标。只允许无副作用、可以重试的读取。生成的 Service 在校验和授权后、进入写事务前传入请求副本。授权和快照各自拿到独立副本，包括可选字段和嵌套数组。只读取该操作需要的字段，禁止记录或转发完整输入。升级时为原有快照方法补上相应的输入参数，未使用时可命名为 `_`。HTTP 请求先执行本次授权和回放判断。命中缓存时不重读游标。继承了事务时拒绝读取，读取失败时不进入写事务。

快照只接受 `int64`、`bool` 和 `string` 字段。禁止与输入名、传输字段名或输出名重名。调用方不能提交快照，SDK 不包含它。读到的值可能随时过期，不能用于替代权限校验、唯一约束或条件写。Inbox 已有自己的事务边界，生成器拒绝给这类命令声明快照。

### 写入前需要本地编码时

已使用协议装配的 PostgreSQL 域需要在存储适配器内对字段进行编码时，在 `.appkit.yml` 声明 `writeCodec: true`。在 `internal/postgres` 定义 `WriteCodec`，在 `internal/module/ports.go` 给 `mod` 增加 `writeCodec *postgres.WriteCodec`，并在 `compose` 中初始化。组装失败通过 `reg.RequireRuntime(err)` 记录。运行和构建处理器会在构造服务前检查，单独迁移无需加载编码器。

同一域同时支持嵌入模式时，只在 PostgreSQL 模式初始化编码器。选择 `Embedded` 时不挂载写接口，也不绑定 PostgreSQL Writer。直接调用未绑定的生成命令会返回不可用错误。PostgreSQL 模式即使关闭 HTTP，启动和构建处理器仍要求编码器。启用的 Inbox 仍要求 PostgreSQL。

生成的 `*postgres.Writer` 通过 `w.codec` 访问同一个编码器。编码器只能做本地计算，不得保存连接、事务、上下文或执行外部请求。编码失败返回错误。所有 SQL 和事件仍使用本次命令的 `w.db`。同时运行的命令会共享编码器，实现需要支持并发使用。

### 租户命令需要写共享表时

限已声明 `sharedTables` 且使用受管 PostgreSQL 适配器的非嵌入式租户域。一个受保护命令可以声明
`sharedWhen: {field: scope, value: global, permission: catalog:manage-global}`。
把 `scope` 绑定到必填的 `query.scope`，规则为 `{enum: [tenant, global]}`。
命令还需普通权限，例如 `catalog:manage`。不支持 public、Inbox 或 challenge。

HTTP 在重放前校验当前身份和权限，Service 在快照和事务前复核。租户写继续绑定当前租户。
共享写同时要求两项权限，保留调用者和审计上下文，数据库不设置租户。已有事务、跨租户读取或身份
与分区不一致都会被拒绝。禁止在写入途中修改租户。表权限、行策略、审计及事件的归属仍须在
受限数据库角色下分别验证，包括撤权后重试，以及两种作用域复用同一幂等键时的冲突。

### 管理员代指定租户执行命令

在受管 PostgreSQL 租户域中，只有确实需要代办的命令才声明
`tenantFrom: {field: owner_id, permission: catalog:delegate}`。
普通 JSON 命令直接使用生成的 PostgreSQL 写入器，无需为代办另行声明协议适配器。
将 `owner_id` 绑定为 `body.owner_id`，格式由租户主键类型固定。
UUID 主键必须使用 `{format: uuid}`。使用规范文本主键的域声明
`{format: tenant_key}`，只接受 2 至 63 个小写 ASCII 字母、数字或连字符，首尾必须为字母或数字。
两种主键均为必填，保持原值传给数据库。禁止把展示名称或需要查表解析的别名作为租户键。
空值和全零 UUID 均被拒绝。普通命令继续沿用当前租户。此声明不能与
`sharedWhen`、Inbox、公开入口、challenge 或嵌入模式组合。
代办命令可同时声明标量 `snapshot`。先以原调用者身份校验操作权限和对象归属，再用原身份
在事务外读取快照。HTTP 重放已完成的请求时不读取快照。读取失败时不会开写事务或清理缓存。
进入目标租户的写事务后，用例仍须锁定并复核可变条件。

调用者须具备命令权限。目标与调用者租户不同时还须具备独立的本域代办权限。
HTTP 在重放之前、Service 在开事务之前都使用原始身份和租户检查权限并调用
`Authorize<操作名>`。这个方法必须是无副作用的授权检查，负责校验该调用者能否代办具体对象。
已有事务、跨租户读和身份与请求租户不符的情况都会被拒绝。
跨租户流转的审计记录保留原操作人，`meta.tenant` 为写入目标，`meta.actor_tenant` 为原租户
（平台为空字符串）。只有生成的命令在当前租户写入器的回调内可使用此授权。

单元测试在 `BindWrites` 回调中调用 `apptest.InMemoryWrite[Writes](ctx, fn, fakeWriter)`。
测试替身只模拟租户选择和回调有效期，无法充当 PostgreSQL 写入器。事务回滚、
行隔离、审计和事件落库仍须使用受限角色的真实数据库验收。

幂等记录归调用方，目标字段参与请求摘要。仅为当前命令创建带目标租户的事务上下文。
命令内从 `callctx.From(ctx).TenantID` 读取数据分区，从 `appkit.ActorFrom(ctx)` 获取原始操作者。
使用 `invalidateLocal` 时，提交成功后按目标租户清理缓存。
数据库角色、行策略和对象授权须在消费方分别验证。

### 平台操作

非嵌入式 PostgreSQL 租户域使用受管适配器时，可以在平台专属操作声明
`scope: platform`。例如查看全局任务进度的查询由平台管理员发起。

```yaml
- name: ReadPipeline
  resource: catalog/v1/pipelines
  action: read
  scope: platform
  permission: catalog:inspect_pipeline
  input: {id: path.id}
  output: [status]
```

只有携带该权限、用户标识非空、Actor 和 callctx 都没有租户的请求可以进入。
身份提供方必须保留真实租户，不能为访问平台操作清空租户字段。
入口拒绝继承事务或跨租户读取标记。平台查询仍须在业务端口内显式选择只读视图，
声明本身不会开启跨租户读取。写共享表时，平台命令须声明 `sharedTables`，使用共享表事务。
平台人员代办某一租户的命令时，同时声明 `scope: platform` 与
`tenantFrom: {field: owner_id, permission: catalog:delegate}`，并按上节绑定目标主键。
此时两项权限始终必需，调用者和幂等记录仍属于平台，只有受管写事务进入该目标租户。
`Authorize<操作名>` 须在原平台身份下核对对象和目标的归属，事务内按目标租户重读对象。
生成器在 HTTP 重放前检查当次权限，Service 再次执行作用域和命令授权。
平台代办命令可声明标量 `snapshot`。仅在授权通过且实际执行时，框架才用原平台身份
在写事务外加载快照，随后将快照按值传给目标租户的命令。加载失败时不会进入写事务。
快照字段不进入请求和响应。涉及可变的审批条件时，业务必须在写事务中重新校验并锁定条件。
平台入口不能组合公开入口、challenge、Inbox 或 `sharedWhen`。
普通租户操作省略 `scope`，作用域不能由请求指定。

### 对象归属只能由服务端查询时

平台按对象 ID 操作已有记录，且请求不携带租户主键时，使用 `scope: platform` 和
`tenantFrom: {lookup: true, permission: catalog:delegate}`。必须有必填的标量输入 `id`。
归属选择不能同时声明 `field`。已有明确目标租户字段的命令继续按上节校验。

在 `Authorize<操作名>(ctx, in) (string, error)` 内使用独立只读查询核对当前用户与对象，
返回数据库中的真实租户主键。不得从请求、显示名称或默认值拼出主键。授权失败应返回错误。
生成入口只允许具有两项权限且未绑定租户的平台用户。HTTP 在重放前将核准的归属加入指纹。
执行时再次查询，归属变化会在开启写事务前拒绝。命令仍须在目标租户事务内锁定记录并核对归属，
使用行策略和条件写入处理授权后出现的变化。不同调用之间可能发生合法转移，业务去重仍须绑定对象。

### 一个命令需要在同一数据库事务中写入多个租户时

目标只有一个租户时使用 `tenantFrom`。确实需要在多个分区共同提交的操作须经过业务归属审查。
受管 PostgreSQL 租户域在项目声明中启用 `tenantBatch: true`，并在对应命令上指定第二项本域权限，例如
`tenantBatch: {permission: catalog:distribute}`。默认要求带租户的用户身份。显式声明 `scope: platform` 时，用户身份和请求上下文都必须没有租户。
两种模式都要求两项不同的权限，拒绝外层事务和继承的跨租户读取权限。
HTTP 在幂等重放前检查，Service 在授权和读取快照前复查。批处理不能与`tenantFrom`、`sharedWhen`、
公开操作、Inbox、challenge 或本地缓存失效组合。

命令函数接收 `BatchScope`。领域包定义最小的 `BatchWrites` 接口，持久化包为生成的
`BatchWriter` 实现所需的 SQL 方法。外层事务可以跨租户选取并锁定归属记录。
每次写入租户数据前调用 `WithinTenant(ctx, target, func(tc context.Context, w BatchWrites) error)`。
`authorizeTenantWrite` 必须根据本次事务中锁定的记录核对目标。权限码或请求中的租户字段不足以证明归属。
回调只能使用当前层的上下文和写入器，事件经该写入器的 `Publish` 提交。所有业务错误都要返回给调用方。
任何一次租户切换被拒绝、回调失败或写入器作用域错误，整批都会回滚。
数据库角色、共享表授权、租户行策略与业务归属仍需由项目独立验证。

### 提交后清理本进程缓存

对返回必填标量 `id` 的受保护写命令，声明 `invalidateLocal: true` 后实现私有方法
`func (s *Service) invalidateReplaceItem(tenant, id string)`（操作名为 ReplaceItem）。
使用 `tenantFrom` 时，第一个参数是实际写入的目标租户，包含平台按对象查询归属的情况。
平台共享写入没有租户，只实现 `func (s *Service) invalidateReplaceItem(id string)`。
生成代码在独立事务成功返回后调用一次。方法应当快速、可重复，只清理本地缓存。
回滚、提交结果未知、幂等响应重放不会执行此方法。进程可能在提交后退出，缓存仍需过期或重新校验机制。
可靠业务通知使用事务内 Outbox。`sharedWhen`、`tenantBatch`、Inbox、公开操作和嵌套事务不支持此声明。

### 租户域的数据库验收

在项目声明启用 `tenant` 后，业务表使用 `tenant_id text NOT NULL` 和以它为首列的完整 B-tree 索引。复合主键也可满足要求。分区父表和子表归同一 schema，每张表都要应用租户策略。用追加迁移修复存量表，先做回填和锁预算评估，保留原迁移及校验和。

1. `appkit check` 离线检查可判定的迁移。动态建表或继承分区仍须验库。
2. 有 `db/access.yaml` 时，生成器读取其中的登录角色。新增、移除或修改声明后运行 `make gen` 和 `make verify`。租户目标启动时同时核验登录身份、有效角色、RLS 和租户表结构；非租户 PostgreSQL 目标（省略或 `tenant: false` 且未声明租户表布局）在存在 `db/access.yaml` 时生成 `pgtx.VerifyRole` 启动期角色核验（拒绝 `superuser`/`BYPASSRLS`，验证 `current_user == session_user ==` 声明登录角色，不触发租户 RLS 校验）。应用连接须为普通登录角色，迁移使用独立身份。
3. 在一次性 PostgreSQL 先应用迁移，再以真实应用身份做[只读权限核验](GUIDE.md#核验实际权限)及行为测试。共享登录身份只能验证该身份的权限并集。要求独立写入权限的目标分别配置身份及连接，System 和 Worker 通过受管接口调用。

使用 `protocols` 的 PostgreSQL 域若有独立维护任务，在 `internal/module` 中使用本次任务的 `Options` 校验连接。租户域或声明了表布局的域调用 `opts.verifyTenant(ctx)`，包括 `tenant: false` 且同时声明了 `sharedTables` 和 `db/access.yaml` 的情况。只有未声明表布局且提供了 `db/access.yaml` 的非租户域才生成 `opts.verifyRole(ctx)`。校验出错立即返回，成功后才向受管 Store 传入同一个 `opts.Pool`。该方法与启动时的 Setup 由同一声明生成，每次都核验实际连接。新任务不复用启动时的检查结果。用独立的受限账号、高权限账号和策略变更后的表测试这条路径。

领域另有对象范围时，用同一可信身份测试缺少范围、同租户跨对象读写、嵌套切换失败后外层不变和回放前重新授权。对象字段和规则由业务方定义。

## 需要专有协议的接口

`/<域>/v<主版本>/<资源>` 和所有子路径归生成器所有，即使最后一个操作已删除。自有下载、流、回调等特殊接口从资源路径移到 `/<域>/protocol/v<主版本>/...`。切换前核对外部回调登记、签名原文、代理白名单、已发链接和客户端。确认外部可达后才能启用，不并存旧入口。

普通 JSON 读写只新增 `operations`。已存在的嵌套报文、签名回调、流式接口和文件下载需要保留特定线上协议时，在同一份 `contract/contract.yaml` 声明 `protocols`。一个 HTTP 模式只能有一个所有者。

每条 `pattern` 都要写明 HTTP 方法和单个路径模式，包括 `internal: true` 的服务调用。
迁移时将省略方法的声明改成实际使用的方法，例如 `POST /v2/generate`。
以斜线结尾的路径会匹配整棵子树，生成器拒绝这种声明。
带 `permission` 的适配器每个名字只能声明一条路径，开放范围由目标决定。其他适配器处理多条路径时，在 `routes` 中逐条列出并声明访问策略。
路径可包含单段参数。Go 的 ServeMux 也会将 HEAD 请求匹配到 GET 路由。

下例是 PostgreSQL 域的文件下载和存活探针。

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

生成器用 Go HTTP 路由规则检查冲突。每条路由必须明确选择公开、权限、内部服务或一对已声明的签名方案与策略。只有签名回调能用 `when` 显式开启。`unless` 只能用在不带 `permission` 的协议上。关闭的路由也参与静态冲突检查。

迁移带 `permission` 的协议时，在需要提供该接口的独立域或系统目标的 `exposure` 中加入 `catalog.Export: {audience: user}`，重新生成域和宿主。需要每次验证会话时，和普通用户操作一样填写 `provider` 和 `policy`。未选中的目标不会注册该路径，初始化时也不要求提供该协议的处理器。已选中的协议缺少处理器或处理器为类型化 nil 时启动失败。宿主不能把它改成公开、服务或签名 API 入口。拆分旧的多路径声明时，为每条路径分配单独的协议名并移除 `unless`。

按探针实际检查的对象选择声明。进程存活使用 `Liveness`，固定返回 204。依赖就绪使用 `Readiness`，框架从注册表取得本域服务并调用 `Ping(context.Context) error`，成功返回 204，失败返回 503，响应不包含底层错误。两者共用本域公开的 `GET /<domain>/ping`，同一域只能选一个。把原来的 `Ping` 组改为对应保留名，删除手写处理器和绑定，再运行 `appkit gen app`。需要在无 HTTP 模式关闭探针时保留 `unless: Headless` 并在模块选项中提供 `Headless bool`，否则省略这行。

无库域可以通过契约的 `internalRPC` 发布单次调用。声明 `postgres: false` 和对应的 `provides`，在 `internal/module/ports.go` 的 `compose` 中绑定服务工厂。生成器提供 `mod` 和仅含 `Log` 的 `Options`，不需要迁移、连接池或总线。消费具名服务时使用固定的 `name`。服务端配置内部服务身份验证，`tenant` 方法仍须验证租户委托。无库域不能声明持久化命令和手写协议适配器。用 `go list -deps ./cmd/...` 核对独立程序的传递依赖。

未声明协议或内部 RPC 的普通域由生成器自动选择探针。有 PostgreSQL 时检查依赖，无库时只报告存活。独立域的 `-minimal` 模式只报告存活。契约内单次调用按[单次调用 RPC](GUIDE.md#域内单次调用-rpc)在方法上声明访问要求，探针和这些方法都不需要填写 `Endpoints`。

- `internal/http` 解码报文、调用本域 Service、编码结果。`internal/module/ports.go` 的 `compose` 装配业务依赖，填充生成的 `Endpoints`。处理器缺失或有类型的空值会在 Setup 被拒绝。权限元数据由本域 `protocolPermissions` 声明。路由、访问策略和普通操作由生成器统一挂载。
- `packages[].provides` 生成类型明确的服务工厂槽，工厂仅返回实现。框架注册并包装一元契约。消费方按 `consumes[].field` 使用生成的解析函数。`optional` 仅允许未提供，构造失败或返回空值都会中止。`nameFrom` 从模块选项取实例名，指定了名字就必须精确找到它。仅使用值类型的包只填 `path`。
- 重新生成 V2 契约及所有消费者。`WrapServiceV2` 的第二个参数与 `NewSecureClientV2` 的第三个参数均为 `TimeoutsV2`。未覆盖的策略用零值，长操作用 `<方法名>Timeout`，本地和远端传入相同策略。流式能力独立声明，走生成的本地流或安全传输客户端。不要把流声明为普通远端 RPC。
- `settings: true` 只开放 `internal/module/settings/options.go` 的 `Load` 配置读取。返回本域 `internal/module.Options`，直接引用装配包中的字段类型和结构体字面量，禁止反向导入根包或调用模块构造函数。连接池、事件总线和日志由框架注入。配置离线 OIDC 验签时，`security.oidc.realms` 下的 `public_key_file` 只接受单个 Ed25519 PKIX 公钥，不能同时配置 JWKS。旧 `authn` 配置会被拒绝。
- 本域业务实现拥有 `state`，生成器拥有 `Service`。持久化代码在 `internal/postgres`，命令使用 `executor(tc, pool)`。独立只读操作使用 `readView` 的回调参数。分析读取适配器只能在 `internal/postgres/analytics` 使用分析驱动。外部网络和文件传输在数据库事务外完成。
- 共享表在 `sharedTables` 逐一列出。`sharedRows` 标记允许读取全局行的租户表。`tenantChildren` 每条指定 `table`、`column`、`parent`，通过唯一父键定位所有者。按日分区时加 `dailyPartitions: true`。普通写不得切换租户。经审查的跨租户批处理需声明 `tenantBatch` 并实现 `authorizeTenantWrite`，用已验证业务归属逐个授权。失败使外层事务回滚。取消 `tenant: true` 切为非租户域时，应一并移除 `sharedTables`、`sharedRows`、`tenantChildren` 与 `tenantBatch`；保留 `sharedTables` 仍会触发 `VerifyTenantRLS` 豁免清单校验并由 `appkit check` 提示告警。
- `embedded: true` 表示声明了嵌入式存储能力。运行时 `Embedded` 与 PostgreSQL 连接池互斥。无库可执行文件仍要独立验证编译依赖。启动与构建处理器在构造前检查运行前提，单独迁移无需运行期业务依赖。

### 在无 HTTP 的宿主中使用域契约

单次命令或后台进程需要一个 PostgreSQL 域的契约时，在声明的嵌入宿主中用 `appkit.WithoutHTTP` 包装这个域。即使域声明了探针、普通操作和内部 RPC，宿主也只通过已声明的依赖调用它。无需给域增加配置开关。

```go
modules := []appkit.Module{appkit.WithoutHTTP(provider), consumer}
app := appkit.New(modules, appkit.Headless(), appkit.SkipMigrations())
if err := app.BuildHandlers(ctx); err != nil {
    return err
}
```

这里的数据库已由独立迁移任务准备。`BuildHandlers` 完成预检、依赖解析和 Setup，不启动监听或 Worker。需要运行订阅和后台任务时用 `Start` 并负责关闭。`WithoutHTTP` 只影响包装的模块，保留连接池要求、契约、权限目录和迁移声明。`Headless()` 仍会拒绝默认监听面上残留的路由。`DisableMigrations()` 会拒绝声明迁移的模块。

### 同时支持嵌入式存储的域

在 `embedded: true` 的域里添加普通操作时，`internal/module.Options` 要提供 `Headless bool`。生成器根据宿主选择的运行模式挂载接口。协议组通过 `unless: Headless` 显式关闭，普通操作自动遵守下表，无需逐个添加开关。

| 域选项 | 普通 GET | 普通 POST |
|---|---|---|
| 提供 PostgreSQL 连接池 | 挂载 | 挂载 |
| `Embedded: true`，使用本地存储 | 挂载 | 不挂载 |
| `Headless: true`，只使用契约或事件 | 不挂载 | 不挂载 |

仅在显式选择本地存储时省去数据库。漏配连接池仍会报错。`Headless` 保留权限目录、契约和事件。声明了 `inbox` 的命令必须使用 PostgreSQL，启动时还要提供总线。框架将读取和写入的挂载条件写入 `api/http.gen.md` 和边界检查结果。宿主的 `appkit.Headless()` 会拒绝框架监听面上残留的 HTTP 路由。

对已声明内部 RPC 的嵌入域，报告中 `target=RPCMux|Registry` 表示传入 `RPCMux` 时
由宿主监听，否则走框架 Registry。`unless=RPCMux` 表示选择宿主内部入口时不挂载该操作或协议。
域级 `Headless` 与 `RPCMux` 同时设置会导致装配失败。应用级 `appkit.Headless()`
只关闭框架监听，宿主仍需对其独立监听负责。

源码检查能拦住直接绕过生成入口、手写导出契约包装、裸连接池和常见别名。它不替代真实权限检查。协议适配器需用请求回放、拒绝用例和实际数据库事务证明业务行为，尤其要覆盖开关关闭和事务回滚。

### 共享事件字段

在 `contract/<包名>/contract.yaml` 的 `events` 中声明主题和字段。多个主题共享同一载荷时，
用 YAML 锚点复用字段清单，生成器为每个主题分别生成类型、`Event()` 方法和解析函数。

    events:
      - name: Sent
        topic: delivery.sent.v1
        fields: &outcome
          - {name: id, type: string, required: true}
          - {name: labels, type: "[]string"}
          - {name: attributes, type: "map[string]string", omit: empty}
          - {name: at, type: "*timestamp", omit: empty}
      - name: Failed
        topic: delivery.failed.v1
        fields: *outcome

共享包的事件字段还支持 `int` 和本包 `types` 声明的对象数组。使用 `omit: empty`
在编码时省略空值，可空时间必须声明该选项。该标记也适用于仅供事件使用的对象字段，
与 RPC 共用的对象保持普通契约的规则。解析函数校验主题和必填字符串，
其他业务规则由接收用例校验。仅发布事件时用 version 1，不需要提供服务。

已有 version 2 服务契约时，事件同样在本包的 `contract.yaml` 声明。引用对象数组时
使用 `types` 中的原名，如 `[]Item`。上例在 V2 中生成 `SentV2`、`TopicSentV2`
和 `ParseSentV2`，传输的主题仍是声明的 `delivery.sent.v1`。生成器单独维护
`contract_events_v2.gen.go`，删除最后一个事件时一并移除该文件。

## 跨域调用与组合

域仓 `.appkit.yml` 示例只授权两个完整包。第一个包只有类型，第二个包需要指定服务。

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

`contracts` 是共享契约模块路径。嵌套契约使用 `<受管前缀>/<仓库>/contract/<包>`。模块许可不会授予整个模块的包权限。`allowRequires` 仅处理通用模块例外，`libraries` 逐包列出获准的通用库。生产和测试源码都检查跨域 import。共享包的子目录、前缀相近包、同模块其他包各自独立。

依赖边界从项目 `module` 推导。GitHub 和 Bitbucket 使用仓库所有者，例如 `github.com/exampleorg/product-sample` 自动管理 `github.com/exampleorg/` 下的项目。其他托管路径去掉主版本后，至少有三段时默认使用直接父目录。多层组织或短地址可用 `managedPrefix` 指定本项目的上级路径，例如 `git.example.org/team`。前缀不带尾斜杠，只按完整路径段匹配。框架原有的 `github.com/forgeplex/` 边界始终有效。变更前缀或项目模块名需要重新审查范围。

生产代码、测试、根模块和嵌套契约模块共用同一项目声明。只在 `packages` 里授予需要的完整契约包，执行 `appkit sync` 更新编辑器和 CI 的检查规则。受限的独立工作进程可通过已声明的 `modules[].builtins` 引用域的 `builtin/<能力>` 包。该包仅能直接绑定同名的 `internal/module/<能力>` 装配包。应通过实际程序的 `go list -deps` 验证未链接服务器和路由实现。


- 消费方通过 `s.deps.Stock` 调用。可选依赖缺席时检查 `s.deps.BackupStock == nil`。具名实例不会退回无名实例。
- 提供方在同一契约路径下写 `provides: [{type: Service, name: primary}]`，具体 `*Service` 必须实现契约。框架生成本地包装，保留事务守卫、Context 防火墙、超时与错误规范化。服务类型支持 `Service` 或 `ServiceV2`。
- 远程配置属于实际启动的宿主。域独立启动时使用域的 `remotes`，组合启动时由 System 声明所需的 `remotes`。同类型同名本地提供者优先。只构造实际选中的远程绑定。凭据适配点固定为 `internal/remote/provider.go` 的 `func Lookup(config string) (origin, audience string, provider contract.ServiceCredentialProvider, err error)`。返回 HTTPS 地址、受众和凭据提供者。生成器构造契约客户端。无远程配置时无需此文件。
- 装配预检识别缺失的必需绑定、已声明的循环和消费者能力。选中的构造器失败会中止启动。预检不探测远端可达性。`provides` 注册进程内契约，远端服务端的发布与传输策略仍需独立设计。

组合仓选择已经发布的域根模块，并在 `go.mod` 固定对应版本。下面假设 `domain-stock` 在本地提供 `primary`，`labels` 是无库域。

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

每个 `modules[].postgres` 必须与域的构建能力一致。只选择无库域的专用程序不编译 pgx 或 Outbox。选择带库域的程序包含所选模块的依赖并集，运行时 `-target` 只改变启用范围。默认进程内总线适用于单进程。需要进程间投递的拆分部署要先接入经过验证的总线适配能力，不能通过手改生成入口解除启动限制。

### 同仓前端

组合仓安装前端依赖后仍可运行 `appkit gen app -check` 和 `appkit check`。本地检查允许
`node_modules/pkg` 和 `node_modules/@scope/pkg` 指向同一应用目录内的包目录。目标必须含有
常规文件 `package.json`，不能包含 `go.mod`。Go 代码不得导入本模块下的前端依赖路径。
安装产物不要提交。独立边界检查只接收干净检出，仍会拒绝链接。域仓的链接规则不变。

### 多程序宿主

System 自己的组合查询也在 `contract/contract.yaml` 声明。例子中，系统名为
`shop`，只在需要读取当前会话的程序上声明
`exposure: {shop.ReadCurrent: {audience: user}}`。生成器为该程序装配组合模块，
保留宿主原有的模块工厂和错误。没有选中本系统查询的程序、最小模式和独立命令
均不加载该模块。同一系统的查询共享依赖，宿主须提供组合模块所需的全部服务。
对领域数据的写入仍由拥有数据的领域执行。

嵌入现有进程的 HTTP 目标声明 `mode: embedded` 和 `requestGuard: true` 后，
同样在该目标的 `exposure` 中列出操作。使用生成的
`newHTTPApp(modules, log, guard, opts...)` 创建应用。宿主提供领域模块和请求守卫，
生成器按目标追加组合模块与开放清单。守卫拒绝时写入响应并返回 `nil`，
通过时返回请求上下文，操作本身继续检查身份与权限。
纯命令和未声明请求守卫的嵌入式目标不能配置 `exposure`。

#### 同一进程的独立监听端口

普通宿主沿用默认端口。需要把两个域严格隔离在不同端口时，在已有的
`appkit.Surface` 声明中一次指定各自承载的模块，关闭默认端口。
沿用生成的 `newHTTPApp` 和目标的 `exposure`。例如以下选项将两个模块
的开放操作分别放在两个端口。

```go
appkit.Headless(),
appkit.Surface("public", publicAddr, appkit.SurfaceSecurityMode(appkit.SecurityUserFacing), appkit.SurfaceOperations("catalog")),
appkit.Surface("staff", staffAddr, appkit.SurfaceSecurityMode(appkit.SecurityUserFacing), appkit.SurfaceOperations("backoffice")),
```

一个模块只能归属一个监听面，不能逐个操作换端口。没有开放的操作仍然不可达。
分配到具名监听面的模块只开放绑定的操作。该模块自带的探针、内部 RPC 和额外挂载不会暴露。健康检查使用监听面自己的探针。
默认端口与上述配置互斥。模块名拼错、重复分配、选中的操作没有归属或缺少策略都在预检时拒绝。
按 `Target` 启用部分模块时，多个进程可共用同一份开放清单。未启用模块无需分配端口，也不会引入路由。没有其他路由或常驻配置的监听面不会占用端口。
纯后台进程继续关闭 HTTP，不分配监听面。

启用 `SurfaceOperations` 的整个监听面在身份边界内先执行应用根中间件和生成的请求守卫，
再执行本面的中间件。该面上的探针和特殊协议也会经过根链。其他监听面保持原来的独立链。
宿主应实测端口交叉访问返回 404、合法用户权限、伪造身份与回放，以及各目标实际监听的端口。

组合查询通过 `s.deps.DeclaredPermissions` 读取所有模块注册完成后的权限目录快照。
该字段名在 System 依赖中保留。快照按权限码排序，包含声明信息，不含用户授权结果。
查询仍须声明自身权限，按当前身份投影可见字段。无需另挂目录查询 Handler。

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

`current` 用于读取当前身份的单一投影，生成上例的 `GET /shop/v1/session`。
它要求权限和空输入，拒绝公开声明，响应禁止缓存。HTTP 和直接调用生成的 Service 均检查权限快照，
设置 `challenge: true` 时同时检查二次确认的时间。用例从可信上下文取得当前身份，
并负责对象授权。按指定对象 ID 查询仍使用 `read`。

普通组合仓只写 `modules`，由生成器装配。需要发布多个可执行程序、嵌入运行时或提供独立命令时，在同一份 `.appkit.yml` 声明 `targets`。每个目标只有一个生成的 `cmd/<name>/main.go`，手写绑定只放在相邻的 `program.go`。所有进程都经过 `entry.Main`。目标列表必须包含主程序，不能同时使用自动 `remotes`。

```yaml
version: 2
kind: system
system: shop
module: example.org/shop
targets:
  - name: shop
    mode: postgres
    middleware: [Quota, CheckReceipt]
    exposure: {shop.ReadCurrent: {audience: user}}
  - {name: export, mode: command}
adapters:
  composition: [internal/assembly]
  transport: [internal/web]
  storage: [internal/store]
  sql: [db/ddl]
```

| 用途 | 唯一手写绑定 | 框架负责 |
| --- | --- | --- |
| 配置 `middleware` 的 `postgres` | `options(entry.Flags, *targetMiddleware) (bootstrap.Options, error)` | 检查准入步骤并按声明顺序绑定后启动服务 |
| 未配置 `middleware` 的 `postgres` | `options(entry.Flags) (bootstrap.Options, error)` | 解析通用参数，构造服务，预检并按所选操作运行 |
| 单次命令 `command` | `execute(context.Context, []string) error` | 传入去掉程序名的参数并统一处理退出错误，不引入驱动 |
| 嵌入现有进程 `embedded` | `execute(context.Context, []string) error` | 保留宿主的参数协议，允许在装配包构造受管运行时 |

同一个主程序也可按预设运行已经声明的子程序入口。例如，主程序 `shop` 和子程序
`shop-reader` 均为 `postgres` 目标，在主程序声明
`exposurePresets: {read: shop-reader}` 后，`-target read` 只使用
`shop-reader.exposure`。子程序只能从主程序选取操作，受众、认证方案和策略必须相同，
提供这些策略的模块可以不同。预设名必须是单个命令名，保留 `all`，不允许嵌套或重复指向。
映射变更需要独立审查。主程序仍负责按同一参数装配模块和总线，保留自己的观测回调。
未匹配预设的参数继续使用主程序声明并按实际模块筛选，最小模式不开放这些入口。
自行提供测试依赖时，配置预设且未配置 `middleware` 的主程序使用生成的 `withTargetBindings(opts, run.Target)`。

服务需要附加的一次性操作时，在该目标声明 `tasks: true`，用 `task(*flag.FlagSet) func(context.Context, entry.Flags) (bool, error)` 注册参数。回调返回已处理或错误时直接退出。服务显式传入的 `-config` 不能为空，文件必须存在。命令和嵌入程序自行解析各自的参数。禁止自行增加 `main`、`init` 或第二套启动流程。删除或重命名目标时一起调整 `program.go`，执行 `appkit gen app`，生成器只回收内容和路径摘要仍匹配的旧入口。

### 在目标上声明请求中间件

在 `postgres` 目标用 `middleware` 列出准入步骤。步骤覆盖该目标的默认监听面和使用 `SurfaceOperations` 的监听面，包括其公开路由。独立监听面使用自己的链。不同目标可以共用函数、选择不同顺序。只在某个操作执行的检查写在对应 `@handler` 前的 [`@middleware`](DSL.md)，和目标检查共享生成字段。下文的配置签名同样适用于只声明了操作检查的目标。框架不另建一张路径表。

以上面的 `shop` 为例，执行 `appkit gen app`，在 `cmd/shop/program.go` 填充生成的 `targetMiddleware`。下面的 `quota` 和 `checkReceipt` 均为宿主提供的 `httpserver.Admission`。需要依赖的函数可以捕获本实例在 `Modules` 装配时初始化的资源。

```go
func options(f entry.Flags, checks *targetMiddleware) (bootstrap.Options, error) {
    checks.Quota = quota
    checks.CheckReceipt = checkReceipt
    return hostOptions(f)
}
```

名称须以大写英文字母开头，只含英文字母和数字，不能重复。生成器拒绝空列表与无效名称。Go 编译器检查字段与函数类型。除了纯迁移，启动前检查每个回调非空，包括 `-minimal`。手写 `appkit.Middleware` 和 `httpserver.Admit` 仍会被检查器拒绝。未声明列表的旧目标继续支持 `Options.Admission`，迁移时把原函数移入列表并清空旧字段，混用会导致启动失败。声明了列表的集成测试与生成入口都调用一次 `bound, err := withTargetBindings(opts, checks, flags)`，预设也从 `flags.Target` 读取。

目标级检查在宿主身份校验后按声明顺序调用，每步接收上下文和请求快照，返回 `httpserver.Permit` 及错误。任何错误都终止分发，后续步骤、响应观察和处理器不会执行。全部通过才进入原来的业务路由，路由授权和对象校验照常生效。回调拿不到 `next` 或响应写入器。通常返回标准错误，按需设置 `RetryAfterSeconds`。有既定响应格式时可直接返回 `httpserver.RejectJSON(status, body)`，仅允许 4xx 或 5xx 和可公开的合法 JSON。无效格式会被转换为标准内部错误。

取得并发额度后立即同步调用 `request.OnRelease(release)`。框架在正常返回、拒绝、准入回调或下游 panic 时逆序执行已登记的释放函数。登记之前的资源仍由获取方负责。

业务操作已知冷却时间时，返回 `apperr.New(code, http.StatusTooManyRequests, message).WithRetryAfter(delay)`。框架将正时长向上取整到秒，写入问题详情 `details.retry_after_seconds` 和 HTTP `Retry-After`。已有响应头优先。这个提示不会发起自动重试，也不会改变命令的幂等回放规则。

回调期间用 `request.Header("X-Receipt")` 读取单值自定义头。仅支持 `X-` 开头的名称，保留的身份头、重复头和缺失头返回空字符串。登录主体从上下文读取。每一步可同步调用一次 `ReadBody`，指定正数上限。框架保留原始字节，读取失败会中止请求。请求头和报文均不可信。凭据内容、验证规则和拒绝信息由宿主决定。准入阶段不得写业务数据、占用幂等键或重复下游校验。已通过 `ConfirmCommands` 声明的命令继续在命令边界确认，不能再在准入中核销一次。

### 集成与观察

未配置 `middleware` 或预设的 `postgres` 目标做集成测试时，若测试自行构造了 `bootstrap.Options`，用 `bootstrap.Postgres(withTargetBindings(opts))(ctx, flags)` 启动。生成的 `main` 也使用这个包内函数，按声明追加响应观察和操作绑定。测试只替换依赖，不复制路由清单。生产代码的 `options` 返回原始选项，重复应用绑定会导致重复注册。未声明的操作保持隐藏。显式开发模式 `-minimal` 只装配独立的最小模块，保留已声明的响应观察，不挂载数据面操作。独立域及单入口组合程序同样只启用探针，跳过生成的远端服务绑定。正常启动仍校验选中模块的全部开放声明。

需要统计业务响应时，在对应的 `postgres` 目标声明 `observeResponse: true`，并在该命令包实现 `func observeResponse(ctx context.Context, e httpserver.Response)`。生成入口将回调放在宿主选项之后。回调在下游正常返回后执行一次，读取 `e.Method`、`e.Path`、`e.Status`。路径不含查询串，必须先归类再作为指标标签。回调应快速返回。外层拒绝、异常退出和接管连接不触发回调。

`adapters` 只授权精确目录，子包不继承。装配负责模块和安全客户端绑定，协议适配器调用服务，独立存储包承担宿主自有数据的读写。`transport` 和 `storage` 必须分包，SQL 文件按目录单独声明。普通域无权使用这些声明。独立发布的 `docs/`、`sdk/` 子模块不得引用宿主、框架或域实现，也不得使用 `replace`。

增加目标、变更授权、修改装配或授权包的生产代码及 SQL，均需由受保护的边界作业验证差异和批准摘要。检查器能识别直接导入和常见调用，无法判断所有间接调用和表的实际归属。宿主的存储授权不包含任何域表权限。仍需为实际进程配置最小权限数据库角色，在一次性数据库上验证可访问及拒绝访问的行为。

## 验收与迁移

- `appkit plan app` 预览受管应用的变更，`appkit apply` 校验并应用，见 [Agent 流程](AGENT_WORKFLOW.md)。计划不执行 sqlc。数据库域的 `make gen` 还会单独生成查询代码。
- `appkit gen app -check` 核对应用生成物。`appkit check` 同时核对源码、模块、SQL 与规则。已有查询的数据库域由固定版本 sqlc 在独立目录重建，比较文件集合及每一份内容。结构只读 `db/migrations`。CI 用 `appkit schema -check` 在临时 PostgreSQL 库回放这些迁移，已启用表结构文档时一并比对文档。

### 定位生成、契约和依赖问题

从受管项目目录运行。以下检查无需修改声明或应用迁移。

```sh
appkit gen app -check -report text
appkit gen app -check -report json
appkit check -json
appkit doctor -modules -json
```

**生成差异**。保留原有 `-check` 用法可查看第一处错误。加上 `-report` 后，一次查看所有能核对的文件。完整模式还核对生成计划准备回收的路径，因此可能发现普通检查未列出的归属冲突。JSON 中先看 `complete`，再看 `issues`。有差异或检查未完成都会返回非零。报告中的 `source` 指向声明，`next` 给出处理建议。

- `missing`、`outdated`、`retired` 分别表示缺少文件、完整旧产物和已退役产物。先核对声明与版本，再执行受管生成。
- `modified` 表示生成标记仍匹配而正文有改动。遇到 `conflict` 或 `different` 时先保留现场，检查文件归属与摘要。内容不同不一定源自手改。已应用的数据库迁移需单独评审。
- `rule` 对应其他归属或结构约束。若 `complete` 为 false，先解决无法读取或解析的问题，再重新检查。

**业务错误码**。在 `check -json` 中查找 `rule.id` 为 `AK021` 的建议。若手写代码直接调用 `apperr.New("SAMPLE_UNLISTED", 400, "sample")`，请核对错误归属和 HTTP 状态。使用已有错误常量，或在原契约的 `errors` 中登记并重新生成。旧 YAML 和领域声明使用同一套检查。

`errorCode.kind` 为 `undeclared` 表示当前域有目录但未登记这个码，`status_mismatch` 同时列出声明位置和预期状态。`no_catalog`、`dynamic`、`unresolved` 表示缺少目录或静态证据不足。默认只给建议。包装函数、跨包动态值及实际错误响应仍由业务测试核实。

域项目可在 `.appkit.yml` 顶层加入 `errorCodes: strict`。本地和 CI 运行相同的 `appkit check` 即可阻断前两类确定差异。缺少证据仍会提示未核验。源码读取或解析失败会阻断检查，不能将其记作检查通过。该设置只影响静态检查，不改写错误响应和回放内容。

需要分步整改时，先运行 `appkit check -json` 核对调用位置和未核验项，再预览存量。

```sh
appkit check -preview-error-baseline > ../errors.proposed.json
# 仅在预览成功并逐项审阅后执行
cp ../errors.proposed.json .appkit-errors.json
```

将 `errorCodes: baseline` 和已审阅的 `.appkit-errors.json` 一起提交。基线按相对文件、差异种类、错误码、实际与声明状态记录次数，忽略行号。存量显示 `baselined: true`，超出次数的新增调用会失败。缺失或损坏的基线也会失败。CI 只运行检查，禁止自动刷新存量。修复后重新预览，核对差异只减少存量，再替换基线。清零后改用 `strict`。撤回时移除 `errorCodes` 即恢复默认建议，降级到旧工具前也须移除此字段。

**Go 模块来源**。[升级已发布的 AppKit](AGENT_WORKFLOW.md#升级已发布的-appkit) 时用 `doctor -modules -target vX.Y.Z` 检查实际选版，证据不全或不匹配会返回 3。用 `doctor -modules` 查看文本，按需指定 `-dir`。先比较根模块和嵌套 `contract` 的 `standalone` 结果，再查看生效的 `workspace`。可用 `GOWORK=off` 单独复核。检查使用临时元数据副本和本机下载缓存，独立解析时允许 Go 在副本中计算版本选择。缓存不全、工具版本不明等情况标为 `unknown`。版本偏差是诊断信息，仍需独立构建验证。工具栏只反映当前 CLI 及本机可识别的 appkit-lint，不代表 CI 安装的版本。

**实例依赖**。在宿主中传入与启动时一致的模块和选项。使用无敏感信息的目标名、模块名和绑定名。

```go
report, err := appkit.InspectDependencies(modules, opts...)
if err != nil {
    return err
}
return json.NewEncoder(out).Encode(report)
```

该函数在独立注册表执行所选目标的 Register。模块须遵守 Register 只声明资源的约定。使用嵌入式 RPC 的宿主先将生成工具和依赖一起升级，并用 `appkit gen app` 更新装配，再检查共享的 `RPCMux`。手写模块可用 `reg.InspectingDependencies()` 跳过对宿主外部对象的写入，仍应登记服务和依赖。旧模块若在注册时改动外部对象，应使用独立副本。注册失败时检查未完成。成功时仍需核对 `bindings` 中的 `missing`、闭合的 `cycles` 和按模块统计的 `runtimeFailures`。逐一检查同名实例、启用的模块和 `RequireRuntime` 调用。可选缺席显示 `optional_absent`，本地优先于同名远程绑定。`local_pending` 和 `remote_pending` 只证明已注册，构造、连接和回调内解析仍需在运行时验证。单独执行迁移继续沿用原有规则。

### 数据库域的查询变更

日常仍只运行 `make gen` 和 `make verify`。提交查询、生成代码和 `internal/postgres/sqlc.gen.sha256`。改名或删除查询文件后，生成器只移除与上次记录一致、来源文件名匹配的旧 sqlc 查询代码。删除最后一份查询时，空目录和 Git 未保留该目录两种情况都会清除经核对的查询文件及 sqlc 公共文件（`db.go`、`models.go`、`querier.go`）。业务代码中同步移除已失效的引用，保留生成记录和已应用的迁移。装配和查询是两次独立的文件更新，后一步失败时检查前一步的差异，解决冲突后重跑。

存量 v2 数据库域升级时，先在 SQL 和生成物均未改动的提交上更新工具与依赖。将 Makefile 中 `gen` 目标的 `$(SQLC) generate --no-remote` 换为 `$(APPKIT) gen sqlc`，移除旧 `SQLC` 变量，保留首行 `$(APPKIT) gen app`。这是一次受管构建文件变更，按[独立检查约定](BOUNDARY.md)核对。运行 `make gen` 建立首份记录，然后才改查询。第一次接管只接受与干净重建一致的已有文件。遇到未知或被改动文件时，保留本地差异，在原提交核对并恢复生成物后再生成。回退时一起恢复已验证的依赖、Makefile 与对应生成物。纯读取无库域和组合仓无需此步骤。
- `make verify` 忽略外层工作区，域仓分别验证根模块与存在的 `contract/`。只在消费方真的改动依赖时扩测。候选契约单独验证，不能替代正式版本。独立批准见[架构边界](BOUNDARY.md)。
逐仓验证 URL、鉴权、业务结果、重复投递、错误和事务回滚。已应用的 SQL 保持不变，数据结构变更另加迁移。

### 更新命令里的可选对象和数组

在命令正文声明 `details: {optional: true, fields: {label: {}}}` 时，SDK 和用例使用结构体指针。字段缺失对应 nil，出现时校验对象内的字段。显式 `null` 和缺少必填字段的 `{}` 都无效。

在命令正文声明 `tags: {optional: true, items: {}, max_items: 20}`。字段缺失对应 Go 的 `nil` 切片，表示不改动。显式传入 `[]` 对应非 nil 的空切片，可用于清空，`min_items` 大于零时会拒绝。两者的请求指纹不同。显式 `null` 始终无效。Go SDK 使用 `omitzero` 保留区别。敏感数组在数组根声明 `sensitive: true`。元素对象中的标量字段可声明 `optional: true`。省略字段和传入 `null` 有不同的校验结果。生成的请求对象整体脱敏，OpenAPI 将数组标记为 `writeOnly`。不能给元素单独标记敏感性，不能将敏感数组投影到响应。可选数组只用于命令正文顶层，不能投影到响应。

### 普通操作的字符串输入

迁移时将 `httpserver.DecodeFields` 替换为 `wire.DecodeFields`（导入
`github.com/forgeplex/appkit/contract/wire`），字段列表改成字段名到 `wire.Rule` 的映射，`httpserver.JSONFields` 第三个参数也使用此映射。重新生成应用和 SDK。
必填 JSON 字段必须恰好各出现一次，叶节点为非空白字符串，允许字符串 "0"。
拒绝 null、数字、额外字段、重复键、尾随对象和超过 1 MiB 的正文。
没有请求参数的 RPC 必须使用空正文。旧的手写协议不自动获得这些检查。

普通操作在首次发现输入错误时停止。每次至多报告一个字段路径，多个错误的报告顺序取决于解码和校验顺序。HTTP 和 RPC 的字段校验失败返回 `application/problem+json`，状态为 422，错误码为 `INVALID_ARGUMENT`。本地调用和 Inbox 返回可由 `apperr.From(err).Problem()` 读取的同类错误。请求体过大、认证失败和业务拒绝另有状态码。

路径使用契约名。例如 `id: body.key` 的错误位置是 `details.field = "id"`，数组下标从零开始，如 `batch.lines[0].cost`。无法定位到已声明字段时允许省略路径，禁止回显未知键和值。客户端按错误码和可选的字段路径处理，不解析错误文案。OpenAPI 中的 `x-appkit-validation: server-authoritative` 表示非 Go 客户端仍须处理服务端校验失败，包括跨字段约束和自定义谓词。

查询实现随操作名首字母小写，例如将原来的 `(*Service).GetItem` 改为
`(*Service).getItem`。公开方法由框架生成，负责调用前的必填字段检查、
返回前的输出检查。命令在事务回调内检查输出，失败时业务写入和事件一起回滚。
HTTP 去重记录可能保留失败响应。同键重复投递不能用于判断业务是否已提交。

### 升级旧的操作 SDK

首次接管旧版生成的 `contract/api` 时，只有生成头的文件无法证明内容未被修改。
遇到校验和缺失或不符时，先将提示列出的文件备份并移出仓库，再运行
`appkit gen app`，逐份对比差异。把仍需要的定义迁入契约后重新生成，
保留手写文件在受管路径之外。不要直接删除目录或给旧文件补签。

### 标量字段规则

在操作内使用 `rules`，键必须是输入或输出字段名。两端同名字段使用同一条规则。
以下片段适用于含有这些字段的操作。

```yaml
rules:
  id: {format: uuid}
  at: {format: utc}
  amount: {format: decimal, precision: 18, scale: 2, min: "0.01"}
  sequence: {format: integer, min: "0", max: "9007199254740993"}
  title: {min_length: 1, max_length: 50}
  phase: {enum: [pending, done]}
```

所有标量值都按字符串传输。UUID 使用小写连字符形式。时间以 UTC 的 RFC3339Nano
规范形式表示，使用 Z 后缀，去掉小数末尾多余的零。长度按 Unicode 码点计数。
整数和十进制数拒绝正号、前导零、负零及指数，含符号最多 128 字节。
十进制总精度最多 38 位，小数最多 18 位，整数部分最多 precision 减 scale 位。
上下界均包含端点。OpenAPI 的 x-appkit 扩展供其他语言参考，服务端执行最终校验。

输入规则可用 `distinct_from: id` 要求当前字段与另一个输入字段的字符串不同。
声明 `sensitive: true` 后，该字段只能来自正文，不能声明枚举或作为同名输出。
包含敏感字段的请求对象通过 fmt 常规格式化和 slog 记录时整体脱敏。
这项保护不覆盖主动提取字段、手写日志、显式序列化或将值复制到其他字段。
不要将敏感值写入事件、日志、追踪、文档示例和错误。

输入错误最多返回一个已声明的逻辑字段名（`details.field`），
不回显字段值或用户提供的未知键。请求格式本身无效时可能不带字段名。

### 自定义输入校验

在契约模块的 `contract.yaml` 操作内，`validate` 只接受一个固定签名的纯函数。
例如 `validate: 'func(in Input) bool { return in.ID != "reserved" }'`。
只允许引用本操作输入的 Go 字段名、字符串常量、相等和不等比较、布尔与或非、括号。
生成器验证函数签名与语法树，只将已验证的返回表达式编译进应用与 Go SDK。
不支持调用、外部变量、赋值和其他语句。规则在基础校验通过后执行，
其他语言客户端以服务端校验为准。更新契约并重新生成即可，不需要发新版框架。


### 可省略的查询筛选项

在 `read`、`list` 或 `report` 上用 `input: {filter: query.state}` 绑定查询参数，
在 `rules` 中声明 `filter: {optional: true, enum: [pending, approved]}`。未传时 Go 字段
为 `nil`，传入时为 `*string`。显式空值、重复参数、非法枚举和 RPC 中的 `null` 都会被拒绝。
筛选项不得与输出同名，也不能参与 `distinct_from` 或自定义表达式。路径和写操作的查询参数仍必填。
分页元数据沿用框架默认值。

### 可省略的命令输入

在 POST、PUT 或 PATCH 操作中声明 `input: {note: body.comment}` 和
`rules: {note: {optional: true, enum: [rush]}}`。HTTP 使用字段 `comment`，
RPC 和 Inbox 使用 `note`。请求体仍须是 JSON 对象。省略字段时用例收到 nil，
提供合法值时收到字符串指针。缺失和提供值参与幂等指纹计算，复用同一键更改该字段会被拒绝。
空串、null、重复字段与非法值均在业务执行前拒绝。可省略的字段限于独立标量，
包括嵌套对象和数组中每个对象的标量字段。例如
`lines: {max_items: 100, items: {fields: {sku: {}, memo: {optional: true}}}}`
允许每行独立省略 memo。数组、对象、数组元素和每行的 sku 仍必填。
可选字段不能用于路径、与输出同名的输入、跨字段比较或自定义表达式。
命令正文的顶层敏感标量可以声明 `memo: {optional: true, sensitive: true, max_length: 128}`。省略时为 nil，更新用例可据此保留原值。显式 null、空串、枚举及同名输出均被拒绝。OpenAPI 标为 writeOnly。常规日志会对请求对象整体脱敏，传输和持久化仍由相应的协议及存储策略保护。
更新操作由用例决定省略字段时如何处理已有值。

### 可省略的输出字段

在 `output` 中显式选择字段，再在 `rules` 里声明可选。例如 `reviewed_at: {format: utc, optional: true}` 表示尚未审核时省略审核时间。生成的 Go 字段类型为 `*string`，`nil` 表示缺失。返回值存在时仍按 UTC 规则验证。HTTP 和 RPC 响应省略缺失的字段，显式 `null` 和空字符串都不合法。嵌套对象和分页行中的标量字段遵循相同规则。输入输出共用的字段始终必填。

操作输出和分页行可以省略整个顶层固定对象。例如在 `output: [id, review]` 中声明
`review: {optional: true, fields: {decision: {enum: [accepted, rejected]}}}`。
生成的 Go 字段是结构体指针。没有审核结果时返回 `nil`，响应中省略 `review`。
有结果时必须提供合法的 `decision`。显式 `null`、缺失必填子字段和未知子字段均会被拒绝。
对象内的对象、数组元素、输出数组和输出字典仍需提供。是否允许返回审核结果由用例根据当前身份判断。

### 数组和嵌套对象

在 `rules` 中使用 `fields` 声明对象，用 `items` 声明数组元素。每个数组必须指定
`max_items`（1 至 1000）。省略 `min_items` 时允许空数组，缺失和 null 仍被拒绝。
最多六层，每个对象最多 64 个字段。输入对象和数组仅用于 POST、PUT 和 PATCH 正文与对应的
Inbox、RPC 请求。相同规则用于输出。以下规则表示批次中有一至三条明细。

    batch:
      fields:
        lines:
          min_items: 1
          max_items: 3
          items:
            fields:
              cost: {format: decimal, precision: 8, scale: 2}

业务代码访问生成的 Go 字段，例如 `in.Batch.Lines[0].Cost`。非法值的字段路径为
`batch.lines[0].cost`。对象键顺序不影响幂等请求摘要，数组元素顺序保留。
涉及敏感信息时标记整个顶层输入，不能投影该字段。自定义表达式限顶层标量。

### 分页

匿名提交表单只走 `action: intake`。它只收件，不能开户、授予权限、修改已认证资源或触发外部交付。
声明 `Submit` 开头的操作名和 `public: true`，在选定目标显式开放 `audience: public`。
入口为集合路径加 `/intake`，方法为 POST。只接受声明的同名敏感正文标量，每个字段的 `max_length` 在 1 到 4096 之间。
除了表单内容，正文必须含 `attempt_key`，规则为 `{sensitive: true, format: uuid, max_length: 36}`。
成功返回 201，`data` 中只含必填的 `receipt`，规则为 `{format: uuid}`。
拒绝查询串和 `Idempotency-Key` 请求头，禁止响应缓存。客户端首发生成随机尝试号，结果未知时原样重试。

此入口要求带受管适配器的非嵌入式 PostgreSQL 租户域声明 `sharedTables`。
以 `SubmitItem` 为例，领域在 `submitItem(in SubmitItemInput) (SubmitItemInput, error)` 校验、归一化表单。
生成服务再次验证字段和尝试号，随后在独立事务中调用 `Writes.StoreSubmitItem(context.Context, SubmitItemInput) (SubmitItemOutput, error)`。
回执无效时回滚。存储适配器负责把尝试号绑定到载荷，同号同内容重试返回同一回执，同号异内容拒绝。
审批公开入口时核对最小数据库授权、并发去重、保留期限、限流和日志脱敏。生成器无法证明自定义 SQL 只写声明的收件表。

仅凭不透明令牌读取单个公开投影时，声明 `action: inspect`、`public: true`、
`input: {token: body.token}` 和 `rules: {token: {sensitive: true, max_length: 512}}`。
宿主必须显式开放公开面。生成的 POST 路径是集合路径加 `/inspect`。
令牌只经 JSON 正文传入，长度上限由契约设定，最大 8192 字符。响应禁止缓存。
Service 拒绝已有用户身份、租户和事务。用例负责核对令牌对应对象、有效期及撤销状态，
只返回获准公开的字段。过期状态可以在读取时计算，持久化状态变更仍走命令。

包含敏感检索条件的只读搜索声明 `action: search`。固定使用 POST 集合路径加
`/search`，只接收 JSON 正文。受保护的检索要求本域权限和至少一个 `sensitive: true` 字段。
例如 `input: {term: body.term}` 与 `rules: {term: {sensitive: true}}`。
成功返回 200。搜索只返回有界的检索结果，不分配写端口、幂等键或 Inbox。
业务负责限制结果规模，禁止在搜索用例中写入或记录原始条件。

公开核对单条记录也使用 `search`。领域声明 `public: true`，宿主显式开放公开面。
至少两个条件必填，所有输入均为同名敏感正文标量，`max_length` 为 1 至 512。
例如 `input: {reference: body.reference, code: body.code}`。只允许单条标量投影。
入口禁止缓存，拒绝已有身份、租户和事务。领域必须联合核对条件，限制可见字段，
处理歧义和频率限制。字段数量不能证明核对条件具有足够的独立性。单个不透明令牌使用 `inspect`。

普通列表声明 `action: list`，报表声明 `action: report`。两者均为 GET。
只声明筛选字段和单行输出字段，分页参数由框架加入。列表使用集合路径，
报表在集合路径后追加 `/reports/summary`。两者的 HTTP limit 默认 50，
取值范围 1 至 200。列表接收 cursor，报表接收 page（默认 1），拒绝混用。
RPC 请求显式提供这些字段，标量都是字符串。

业务实现填充生成的 Items 切片，空结果返回空切片。行类型名为操作名加 Row。
列表提供 NextCursor，空字符串表示已到末页。报表提供 Total。HTTP 成功响应中
data 是行数组，pagination 包含 limit 和 next_cursor，或 limit、page 和 total。

如果报表还需要返回整个筛选范围的统计值，在 `action: report` 旁声明
`summary: {count: {format: integer, min: "0"}}`。业务实现填写
`out.Summary.Count`。HTTP 的 `summary` 与 `data`、`pagination` 同级，
RPC 回复和 SDK 解码结果通过 `Summary` 访问。声明后每页都必须返回该对象，
包括没有明细的页。即使行内也有名为 `summary` 的字段，两者仍相互独立。
业务实现负责使统计值与明细使用相同的筛选条件、可见范围和读取快照。
变更声明后重新生成并同步升级消费方，旧的严格解码器会拒绝新增字段。

HTTP 消费者在检查成功状态和响应大小后，把原始响应字节和实际发送的请求传给
契约包生成的 `Decode<操作名>Page`。例如 `api.DecodeListItemsPage(raw, req)`。
请求显式填写生效的 Limit，报表还要填写 Page。解码器核对分页方式、页码、
行数及每行字段，返回对应 Reply。解码失败时不返回部分数据。
RPC 客户端仍直接返回 Reply。

### 调用已有的外部能力

租户域已提供本域 `contract/<domain>v2.ServiceV2` 时，一次请求、一次响应的外部能力使用
`invoke`。普通读取、状态写入和需要业务回执的操作仍分别使用查询和命令。
例如下列声明在宿主选中后生成 `POST /catalog/v1/previews/invoke`。

```yaml
version: 1
operations:
  - name: InvokePreview
    resource: catalog/v1/previews
    action: invoke
    permission: catalog:invoke
```

名称去掉 `Invoke` 后决定本域 V2 包的 `PreviewRequestV2` 和 `PreviewResponseV2`。
生成的 Service 调用私有方法 `(*Service).invokePreview(ctx, in)`，不再生成一份标量 RPC。
响应放在 `data` 中。能力契约必须只包含允许对外展示的字段，业务校验由用例负责。
HTTP 要求 `application/json` 和单个对象，不接受查询参数、重复键、未声明的结构体字段或尾随数据。
请求体上限从同名 V2 方法的 `invokeMiB` 推导，取值 1 到 64，超限返回 413。只在 `contract/<域名>v2/contract.yaml` 定义一次。迁移时删除操作上的重复上限，若原有内外上限不同，先按更小的值核实请求规模和授权。

HTTP 读取请求体前和 Service 进入用例前均检查身份、租户一致性与域的 `invoke` 权限，
拒绝已有事务和跨租户读取上下文。框架只分派一次，不自动重试或保存回执。
外部执行结果未知时，由能力提供方的查询或对账机制确认结果。不要在调用上游期间持有数据库事务。

### 逐笔确认

对需要用户确认具体请求的命令，在操作中声明 `confirmation: approve_item`。宿主通过
`appkit.ConfirmCommands("approve_item", verify)` 提供唯一的核验函数。未开放该操作时
不要求核验器。这是 `audience: user` 对应的核验器。

独立签名 API 使用同一份命令声明和确认流程。对于 `audience: api`，宿主通过
`appkit.ConfirmAPICommands(scheme, routePolicy, confirmation, verify)` 绑定核验器。
前三个值分别取自开放声明的 `scheme`、`policy` 和操作的 `confirmation`。
预检要求当前入口恰好有一个匹配的核验器。用户、不同 API 认证方案和不同路由策略之间不能互用。
API 核验器须通过 `AuthPrincipalFrom(ctx)` 取得已认证主体和凭据，
核实本次确认属于该凭据和本次请求。普通身份认证成功本身不构成逐笔确认。
生成的 Service 在消费标记时再次核对认证方案、路由策略、主体、租户和非空凭据标识。

客户端每次请求都发送一个 `X-Action-Auth-ID` 和常规的 `Idempotency-Key`。
通过身份、权限、输入和对象授权检查后，生成的处理器调用
`verify(ctx context.Context, req appkit.ConfirmationRequest) error`。
核验器须校验当前操作人和租户、操作名、HTTP 方法、带查询参数的目标路径与请求正文，
并在确认存储中原子消费对应的授权。请求体沿用普通命令的大小和格式限制。
禁止记录确认编号或正文。核验失败或结果未知时返回错误，不能继续执行。

每次 HTTP 重试都要重新确认。核验成功后才允许读取幂等回执。命中回执时不再执行业务。
新写入进入生成的 Service 时，会检查一次性的进程内确认标记、操作名、操作人与租户，
并重新检查权限和对象访问。直接调用 Service 无法使用先前命令的确认。确认消费与业务事务独立，
业务失败不会撤销已消费的确认。此标记不能代替跨进程的身份验证或持久化的确认存储。

当前租户的 PostgreSQL 命令使用上述用户或 API 核验器。
`tenantBatch` 命令也可声明 `confirmation`，限无敏感输出的操作。
核验器按原始发起身份（租户用户或平台用户）验证完整请求，重试前仍需同时具备操作权限和批处理权限。
域必须在事务中核实每个目标的归属和版本。确认通过不会授予目标租户的写权限。
声明 `scope: platform` 的共享表命令和正文指定单一目标的 `tenantFrom.field` 命令也可使用 `confirmation`，限用户入口。
后者必须同时持有操作和代办权限，确认正文必须包含目标租户。以原平台身份完成授权和逐笔确认后，只有写事务进入目标租户。
宿主通过 `appkit.ConfirmPlatformCommands(policy, verify)` 绑定平台核验器。
平台核验器须将批准记录绑定到操作、平台用户、方法、请求目标和正文。
即使策略同名，平台、租户与 API 的核验器也不能互用。平台命令拒绝租户身份、
服务和 API 主体，不支持敏感输出。修改声明后运行 `appkit gen app` 更新装配。

当目标对象的授权状态保存在独立存储中，且必须保持互斥到写事务结束时，在上述显式指定租户的平台命令上声明 `guarded: true`。
在用例文件实现 `func (s *Service) guard<Name>(ctx context.Context, in <Name>Input, apply func() error) error`。
守卫应按原平台身份持锁并复核授权，再同步调用一次 `apply()` 并返回其错误。生成器在回调内开启和结束目标租户事务。
不要跨协程传递回调或外部事务，也不要在守卫中执行补偿写入。外部锁释放失败时命令可能已经提交，须按同一业务命令号查询回执。
该扩展与 `snapshot` 和 `invalidateLocal` 互斥，普通本域检查仍在授权和事务中完成。HTTP 重放仍经授权和确认，命中回执不会再次进入写入守卫。

逐笔确认不能与 `challenge`、公开入口、嵌入模式、Inbox、租户用户代办、按对象查询归属的 `tenantFrom.lookup`、
按输入选择共享表或跨租户批量写入组合。

测试生成的用户入口时，可用 `apptest.UserConfirmation(t, "catalog.CreateItem", "tenant", verify)`
在独立注册表中绑定测试核验器，平台作用域传 `"platform"`。
测试仍须构造身份和原始请求，并提供核验逻辑。用例应覆盖拒绝、成功、重复消费和回放时重新确认。
宿主的真实批准流程与持久化存储另行验收。

### 只交付一次的命令结果

下列本地事务规则适用于受管数据库命令。外部服务的 `dispatch` 按前文的外部权威服务规则验收。

需要只在首次响应中展示的字段，在输出规则中使用 `sensitive: true` 并声明 `max_length`。
例如 `receipt: {sensitive: true, max_length: 256}`。字段必须是独立的字符串，
上限为 65536。命令需声明逐笔确认，并将必填 UUID 字段 `command_id` 映射到 `body.command_id`。
一个敏感字段会使整个响应采用单次交付。生成的输出结构在常规格式化和 slog 中整体脱敏。
应用不要记录单个字段或序列化后的响应。

生成入口设置 `Cache-Control: no-store`，保留原有的身份、指纹、授权和幂等键检查。
抢占成功后不缓存任何响应头和正文，结束时只标记执行状态。再次获得确认并提交相同请求时，
执行终态返回 409。客户端若丢失首次响应，应重新查询业务状态，按业务规则发起新命令。
领域必须在同一事务中持久去重 `command_id`，回执只记录非敏感信息，
覆盖新 HTTP 键、幂等记录过期以及业务提交后进程中断。框架无法验证自定义 SQL 和事件的内容。

### 宿主开放操作

生成契约本身不会开放 HTTP 路由。单程序宿主在 .appkit.yml 的 exposure 下
显式绑定操作，多程序项目分别在各自的 postgres 目标内声明。例如

    exposure:
      catalog.GetItem: {audience: user}
      catalog.CreateItem: {audience: api, provider: gateway, scheme: merchant, policy: create}
      catalog.ReadStatus: {audience: public}

签名 API 的 `provider` 必填，取注册认证方案和路由策略的模块名。
升级已有项目时，在每个 API 开放声明中补上该字段并重新生成。
显式选择模块子集时，只有业务模块与认证模块都在目标中才开放该操作。
例如只选择 `catalog` 时仍保留上例的用户和公开路由，签名写入路由返回 404。
全量运行或选中认证模块时，缺少对应的方案或策略会在启动预检时报错。
即使另一个模块注册了同名方案，框架也只调用指定模块的认证包装器。

用户操作需要实时核对会话状态时，宿主在同一行声明
`catalog.GetItem: {audience: user, provider: sessions, policy: active_session}`。
已有会话策略也要补上 `provider`。显式子集排除该模块时不挂载该操作，
选中时只接受该模块提供的策略。没有会话策略的用户操作不填写 `provider`。
在 sessions 模块的 Register 中用
`reg.UserSessionPolicy("active_session", check)` 注册唯一的检查函数。
`check(ctx context.Context, req appkit.UserSessionRequest) error` 在用户权限验证后、解码前执行，
每次请求都会重新检查，包括命中幂等回执的重试。使用早期开发版的宿主将原来的
`method, path` 参数改为从 `req.Method`、`req.Path` 读取，再重新编译。
快照包含连接对端 `RemoteAddr` 及单独复制的 `ForwardedFor`、`RealIP` 请求头值，
保留同名字段的顺序。快照不含查询串、正文、Cookie 或认证头。代理头本身不可信，
宿主需按自身的可信代理配置校验来源。不要在日志中输出整个快照。
返回错误即拒绝请求。单个操作的策略变更进入边界比对。
用户策略不接受 `scheme`，API 身份继续按签名方案和对应策略核验。

需要代表用户调用身份提供方时，由宿主的身份适配器私有持有一个 `new(authn.SubjectExchange)` 并配置到同一信任边界的 `OIDCVerifierOptions.SubjectExchange`。仅在实时会话、操作权限和组织范围核验通过后，由适配器对请求上下文调用 `SubjectToken(ctx, issuer, audience)`，用于向原签发方的受信交换端点申请最小范围的委托。取不到凭证时拒绝操作，禁止降级到机器授权。多签发方必须确认交换端点与当前主体所属签发方一致。业务域只接收类型化的操作接口。禁止把凭证写入 Actor、日志、缓存、RPC、消息或持久化数据。默认不启用此能力。

OIDC 验证器检查令牌提供的 `iat` 是否超前于允许时钟偏差，并通过
`appkit.ActorFrom(ctx)` 返回的 `IssuedAt` 提供签发时间。令牌没有该声明时返回零值。
需要按时间判断会话是否已撤销的策略必须处理缺少签发时间的情况。
签发时间不代表用户完成二次验证的时间。

未绑定的普通操作不挂载。public 还需要契约明确允许公开读取。服务调用使用
`service`。接收方在 `security.service.delegations` 的精确委托项上增加
`permissions: [catalog:read]`，按 issuer、subject、tenant_id、merchant_id 完整匹配。
未配置权限的委托仍可用于未声明权限的内部协议，无法访问受权的普通操作和声明权限的租户 RPC。编程式验签器通过
`ServiceVerifierOptions.OperationPermissions` 提供接收方的权限快照。

生成的服务入口和声明权限的租户 RPC 使用该权限快照构造操作 Actor，服务身份和委托范围仍经独立验证。
同主体的用户权限与二次验证证明不参与授权。写操作重放范围还包含签发方和商户，
更新签名密钥不会改变范围。用户路由附带服务凭证时仍按用户处理。
`api` 要求宿主注册匹配的 scheme 和 policy，身份提供方设置同主体、同租户的 Actor。
开放清单和公开策略变化进入独立边界比较。迁移时先生成并核对清单，再验证宿主
实际身份链。独立平台试点见 #199。

普通路由进入 API 身份提供方前，框架限制正文为 1 MiB、查询串为 8192 字节。
受信提供方负责验证原始字节、时效和防重放，成功后设置主体与 Actor 并保留
请求的 GetBody。业务解码使用原始正文的独立读取器。受控协议适配器不使用这套缓冲。

### 用例输入

生成的 Service 通过私有字段 `s.inputs` 获取 UTC 时间（Now）、
UUIDv4（ID）和安全随机字节（Random）。后两者的错误须向上传递。
同包单测在调用用例前用 `runtimeinput.Fixture(clock, reader)` 设置该字段，
每个用例独占自己的 reader。重试时复用已持久化的业务 ID 和时间，
不要依赖重新生成的值。此注入点本身无法阻止手写代码另取时间。

### 聚合

在 `internal/<domain>/aggregate/<name>/aggregate.go` 中声明
`Aggregate` 接口，包含私有方法 `sealed()` 和领域行为。仅导出 New 和 Restore
两个返回 `(Aggregate, error)` 的函数。New 校验创建条件，Restore 从存储快照
恢复并核对不变量，不得再次产生创建事件。实现类型和字段均私有，不嵌入其他结构体。
同一聚合的行为可拆到同包其他文件。此检查只覆盖聚合目录，接口嵌入与行为正确性仍需测试。

写操作是包内函数，通过生成的 `w CommandScope` 访问事务内写端口及 `w.Inputs`，无需持有整个 Service。迁移时把命令参数类型从 Writes 改为 CommandScope，持久化适配器继续实现 Writes。

### 聚合状态

在聚合的 aggregate.go 同目录声明 state.yaml。例如

```yaml
axes:
  - {name: Order, initial: Open, codes: [Open, Done], terminal: [Done]}
  - {name: Shipment, initial: Held, codes: [Held, Sent], terminal: [Sent]}
steps:
  - {action: Finish, guard: Paid, from: [Open, Held], to: [Done, Sent]}
```

按维度声明顺序填写完整状态组合。运行 `appkit gen app` 后，将私有字段
`state lifecycle` 初始化为 `initialLifecycle()`。在 aggregate.go 定义私有值类型
`guardFacts` 和 `func guardPaid(f guardFacts) bool`，由领域行为调用
`state.applyFinish(f)`。返回 (Transition, bool)，不匹配或守卫拒绝时返回零值和 false，全部维度保持不变。
图与矩阵在 lifecycle.gen.md。

Guard 只能返回一个基于事实字段的表达式，支持布尔逻辑、整数和字符串比较。禁止调用其他函数、读取包变量、接收通道或赋值。

在 Restore 中以 `restoreLifecycle(key)` 还原已持久化的 `snapshot()`。
未知或不可达组合返回 false，必须拒绝加载。维度按名称排序，改名或删除编码前须迁移存量记录。
生成的 lifecycle.gen_test.go 遍历可达组合与所有动作，使用零值事实核对守卫结果。
领域测试须补充具体业务事实，覆盖守卫两种结果及业务效果。

PostgreSQL 写入以聚合包名为业务表名。例如 item 聚合在消费方 Writes 声明
`AdvanceItem(context.Context, string, int64, item.Transition) error`。
命令将成功动作的结果、记录 ID 和读取时的版本交给生成的 Writer，
任何错误均须返回，放弃当前内存对象。出现冲突时重新读取和授权。
表需保证 (tenant_id, id) 唯一，使用文本键、文本 lifecycle_state
和非负 bigint lifecycle_version。无租户时使用空租户键。
运行时要求 Actor、租户一致性和请求 ID。历史写入 audit_log，
继承审计保留策略，不自动发布跨域事件。新记录需在创建时保存初始快照与版本。

有状态聚合使用私有字段 `state lifecycle`，仅在 New 和 Restore 的结构体初始化时赋值。
查询可以读取 lifecycle_state 和 lifecycle_version。db/queries 的 SET 目标禁止使用这两列，
普通 SQL 的风险豁免标记不适用于状态更新。生成的适配器由事务内的 Writes 端口调用。

### 跨投递的业务事实

Inbox 以事件标识去重。不同事件可能描述同一业务效果，领域应先验证证据并为该效果生成
稳定的业务键与规范化证据。在当前事务内使用 outbox.ReceiveFact，按租户、消费者及业务键串行判定。
只持久化必要的已验证字段，不保存原始回调、密钥或身份令牌。证据上限 1 MiB。
同键不同证据返回 Conflict，原证据保持不变，调用方需记录并处理冲突。

等待补证时返回 Waiting，提交后可由新证据触发 outbox.RecoverFact，按原键读取。
只有 Applied 携带事务内效果。外部调用必须移出该事务。
已生效的事实返回 AlreadyApplied，不重做业务效果。Rejected 和主动判定的 Conflict 为终态。
错误必须返回给事务执行器。迁移用 outbox.FactMigrationSQL 生成，租户域需先安装 TenantScopeSQL。
事实记录独立于短期 Inbox 清理，当前不自动过期。恢复触发与证据有效性由领域负责。

business_facts 是直接带 tenant_id 的表。主键以该列开头。即使同域存在
tenantChildren，也只为实际依赖父表的子表配置间接归属，不能把该事实表加入
共享豁免。启动时使用受限登录角色执行 VerifyTenantRLS，缺少强制行级隔离必须启动失败。

### 离线存储与工作区

宿主在已声明的 internal/localstore 中仅链接选定驱动，调用 localstore.Open，
从嵌入的 sqlite 或 duckdb 目录加载连续编号的迁移文件（从 000001_init.sql 起）。
迁移必须支持事务，不得自行提交。启动先核对所有历史版本及校验和。
以 Store.Atomic 执行单库事务，退出时由宿主 Close。执行器不暴露提交或回滚方法。
SQLite 只读探测或回退时，使用 `localstore.OpenSQLiteReadOnly(ctx, path, src)`。
传入已有文件的路径和同一份迁移目录。只读打开会检查已有迁移记录的版本、文件名及校验和，
不创建数据库、迁移表或执行待应用的迁移。旧文件没有迁移记录时，由宿主检查所需的表和数据。
读取可见的 WAL 内容仍需 SQLite 的常规共享内存访问条件。
不同数据库的 SQL 分开维护。运行 scripts/test-localstore.sh sqlite 或
scripts/test-localstore.sh duckdb 独立验收驱动。

工作区由宿主绑定专用目录。Files.Prepare 或 Files.Rename 产生文件计划，
将 MarshalBinary 的结果写入主事务内的受信任任务记录。事务提交后再调用
Files.Apply，成功后记录完成。重启后用 RestoreIntent 恢复并重放原计划。
操作与绝对路径绑定，根目录及其上级必须由宿主控制。只对协作进程提供锁。
文件内容上限 8 MiB，计划含原始内容，不得写日志。主事务和文件发布分两次完成。
业务文件的授权、元数据、扫描及对象存储继续由文件域处理。

### 受管任务

PostgreSQL 域在 .appkit.yml 的 jobs 列表声明任务，例如
`{name: Reconcile, intervalSeconds: 10, timeoutSeconds: 3, backoffSeconds: 5, maxAttempts: 4}`。
生成后实现 Service.NextReconcile(ctx) (*JobWork, error)，没有到期任务返回 nil。
宿主通过 Registry.Worker 和数据库锁调度。声明 jobs 的域使用 `Options.DisableWorkers` 控制本模块的生成任务，关闭时不注册调度器。声明 Inbox 的域也使用这个开关。只有显式设置 `DisableWorkers: true` 才跳过本模块生成的 Inbox 订阅。该开关不影响 HTTP 写入或其他模块。仅关闭 HTTP 仍会订阅，总线缺失会在启动预检失败。协议装配域声明 Inbox 时须在 Options 中提供同名布尔字段。部署拆分时应验证至少一个工作进程启用了对应订阅。独立的 Outbox relay 和自定义 Worker 有各自的启停条件。锁默认使用业务池，也可由宿主提供 `Options.LockPool`。锁池必须指向所有副本共享的同一数据库，至少允许两条连接。业务读写继续使用 `Options.Pool`。协议装配域在自己的 Options 中提供 `DisableWorkers bool` 和 `LockPool *pgxpool.Pool`。启动与构建处理器会预检任务配置，独立迁移不启动任务。执行回调必须遵守上下文取消。
Save 按旧 Revision 条件更新并独立提交，在网络调用前持久化 Checking。
Dispatch 和 Verify 均使用原标识。派发结果未知时只能查证。首次查证等待 backoffSeconds，
连续查证仍无结论时，间隔逐次翻倍，最长一小时。上例依次等待 5、10、20、40 秒，
第 4 次查证仍无结论就进入 Dead。重启后沿用已保存的 Checks 和 Next。
确认可以重试时按派发次数单独计算指数退避。maxAttempts 分别限制派发次数和每次派发后的
查证次数。人工恢复会清零查证次数，下次调度立即查证，禁止直接重发。这次查证计入次数，
若仍无结论，从基础间隔开始等待。上例恢复后立即查证，再分别等待 5、10、20 秒查证。
升级时按业务允许的等待时间复核查证间隔。

长流程的等待条件、步骤顺序、补偿规则及授权由流程所有者维护。聚合状态机只决定自身动作能否发生。
调度器一次只推进一条到期记录。等待外部信号时先持久化等待条件并归还工作线程，
不要在事务或执行回调里轮询。补偿动作有自己的稳定标识，保留原始成功事实。
若补偿已生效但确认丢失，重启后先用同一个标识查证，再决定是否继续。

排障时用同一份策略、已提交的执行快照和当前时间调用 [`Policy.Inspect`](JOB_DIAGNOSTICS.md)。
检查不会取得锁，下一次保存仍要比较版本。看到派发成功且保存失败时，先读回版本与阶段。
如果仍是 Checking，等待查证。外部系统确认安全重试后，任务策略才可能再次允许派发。
事件交付需分别核对[总线返回、消费者的 Inbox 事务和生产方的发布标记](RELAY_DIAGNOSTICS.md)。
进程退出前最后一批指标可能来不及导出，单条任务或事件以持久化记录和外部查证为准。

[任务恢复验收](../internal/acceptance/task_recovery_test.go)用三个宿主依次验证等待、
收到取消信号后执行补偿、确认丢失后恢复。该样例不提供跨域流程编排服务。

### 服务间调用 V2 能力

已有复杂请求与响应的单次能力在本域 V2 契约中使用以下声明。应用仍通过
`ServiceV2` 提供服务。客户端由 `NewSecureClientV2` 创建。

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

在 `types` 声明方法名加 `Request` 和 `Response` 的两个类型。
生成器同时写出 `PreviewRequestV2`、`PreviewResponseV2` 与 OpenAPI 字段。
升级时把手写 DTO 迁入 YAML 并删除原声明。多个响应共用同一个结构时可写
`{name: PreviewResponse, alias: Result}`，其中 `Result` 须在本文件声明字段。

请求体上限为 1 到 64 MiB，按操作填写。只能发送 JSON 对象，禁止查询参数、
重复键、未知字段和 null。此类方法禁止声明自动重试或额外的 request、response。

能力专用类型支持 `string`、`bool`、`int`、`int64`、`timestamp`、`number` 和具名对象。
`number` 用 `json.Number` 保存 JSON 数字，金额仍走十进制字符串。字段可以加一层
`[]`、`map[string]` 或 `*`，对象引用禁止循环，最多 30 层。指针字段须声明
`omit: empty` 或 `omit: zero`，分别对应 Go 的 `omitempty` 和 `omitzero`。
普通方法和流方法共用的类型仍遵守原有的单层字段规则。
领域负责校验对象权限、字段语义与输出内容。一般 RPC 继续声明逐字段契约。

### 公开凭证兑换

持有业务凭证才能发起的多阶段操作使用 `action: redeem`，名称以 `Redeem` 开头。
声明 `public: true` 并由宿主单独开放。固定地址为 `POST /<resource>/redeem`。
普通写入仍需业务权限。只读取凭证对应的内容时使用 `inspect`。

仅从 JSON 正文接收参数。必填字符串 `token` 和 `attempt_key` 都要标为敏感字段，
最大长度分别为 4096 和 128。响应禁止缓存，输入与输出在格式化时脱敏。
禁止使用查询串和 `Idempotency-Key`。不得依赖 HTTP 结果缓存保存或重放一次性凭证。

例如 `RedeemItem` 每次先调用 `resolveRedeemItemGrant(ctx, token)`，
仅在返回有效的 `*redeemItemGrant` 时调用 `redeemItem(ctx, grant, in)`。
解析方法检查凭证的对象范围、有效期和撤销状态。域在受管写入阶段复核当前授权，
按对象与尝试编号原子占用并检查请求一致性。远端调用置于事务之外。
验证并发重复提交、提交后响应丢失、撤权和上游超时恢复后再开放。

## 嵌入式宿主的部署角色

在已声明的 embedded 程序中，`deployment` 可以把同一套模块分给两个互相调用的角色。
`all` 依次装配列表内全部本地模块，不构造远程客户端。它也适合作为独立迁移的模块集合。
两个模块和契约包需在顶层 `modules` 与 `packages` 中声明，且 `adapters.composition` 须包含 `internal/assembly`。

```yaml
version: 2
kind: system
system: shop
module: github.com/forgeplex/shop
targets: [{name: shop, mode: embedded}]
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

运行 `appkit gen app` 后，在 `internal/assembly` 通过 `deploymentModules(role, opts)` 构造本地模块，
通过 `bindDeployment(role, origin, secure, factories)` 创建对端客户端并将返回值的 `options` 注入宿主。
契约包路径必须位于所属模块的 contract 目录。标准 Service、ServiceV2 自动选择安全构造器。
特殊接口或单独的超时策略使用 `custom: true`，通过同名强类型工厂注入。
程序负责角色选择、共享总线、对端验证、委托范围、宿主表和对应配置。
就绪检查应避免互相等待对方的就绪状态。独立迁移不执行远程绑定，不启动服务。

### 流式调用和排空

V2 契约生成的 ServerStreamServiceV2 只包含 server_stream 方法。
NewServerStreamClientV2 需要 HTTPS 源地址、显式流预算和服务身份。
调用时透传游标，按顺序同步转发 DTO，发送失败即关闭流，不自动重试。
混合契约要额外实现双向方法才能满足 StreamingServiceV2。
干净 EOF 不证明业务成功，应用终态、断档检查和重放由域负责。

宿主已经解析 PostgreSQL 配置时可用 bootstrap.NewCoreWithDatabase。
它跳过默认文件，拒绝显式 ConfigFile 和启用中的数据库环境覆盖。
设置 DisableEnvOverride 后所有环境覆盖都禁用。其他资源和清理流程与 NewCore 相同。

单个 drain.Group 可通过 Registry.ManagedService 注册，也可由外部宿主控制。
Observe 用于被动订阅，Track 用于在途工作。注册成功后必须调用返回的释放函数。
BeginDrain 原子关闭入口并取消订阅。Drain 等待已接收的工作，预算耗尽即取消剩余上下文。
任务需要响应取消。重新开放时使用新的 Group。
App.Start 不安装信号处理器，取消它的父上下文会立即开始模块关停。
外部进程负责信号时，应先停止接单、排空 HTTP 并等待 Shutdown 完成，再关闭模块和自有资源。
