# AppKit：模块复用与 Agent 变更流程

## 实施方向

AppKit 是现有项目和后续可复用模块的主运行时。保留独立 Go module、契约仓库、
组合根和现有 `Target` 部署方式；版本继续由 `go.mod` / `go.sum` 管理。
从 mkit 吸收命名实例、确定性文件计划及恢复机制，不引入 mkit 运行时依赖。
mkit 保留为设计与机制参考，不再作为需要同步建设的第二套业务底座。

框架基线不迁移或实现 RBAC、订单、ledger、email、notification 等业务。
经额外确认修复的 email/RBAC 测试夹具见验收记录；未改变业务逻辑或部署配置。
既有 tenant 机制保持独立，业务 merchant_id 不加入通用实例标识。

## 在受管项目中开发普通操作

先读[应用开发指南](APPLICATIONS.md)。v2 使用 `.appkit.yml` 声明能力与依赖，
`contract/contract.yaml` 声明域的普通接口。受管文件只通过生成器更新。

| 变更 | 开发者操作 | 验证重点 |
|---|---|---|
| 新增 | 在契约中声明操作，再运行 `make add OPERATION=GetItem`，替换为实际操作名。补齐生成的用例与测试 | 初始测试应失败。实现后验证真实业务断言 |
| 修改 | 同步修改契约、用例与测试，运行 `make gen` | 验证字段投影、错误、权限和受影响的调用方 |
| 重命名 | 修改契约，重命名用例文件、测试和对应符号，运行 `make gen` | 更新宿主的开放清单与调用方，检查旧操作文件已清理 |
| 删除 | 移除声明、用例和专属测试，运行 `make gen` | 移除开放清单中对应项，验证旧路由不可达，检查 SDK 和生成代码没有残留 |

每一步都运行 `make verify`。普通操作不手改装配、HTTP 处理器或生成的服务方法。
`make add` 只创建不存在的业务文件。首次公开操作须在实际承载流量的宿主显式绑定，并按权限变更审查。
需要预览时，在目标仓库根目录执行以下流程。

```sh
task_plan_dir=$(mktemp -d)
appkit plan app -dir . > "$task_plan_dir/app.json"
# 核对文件列表和操作
appkit apply -dir . -plan "$task_plan_dir/app.json"
appkit gen app -dir . -check
```

该计划与 `appkit gen app` 共用渲染和写入逻辑。预览不改目标文件。计划绑定声明、
受管输出和待删除的旧操作文件。应用前输入或已捕获文件变化必须重新计划。它不冻结
任意手写目录的全部成员。应用后仍要检查额外文件。数据库域另由 `make gen` 执行 sqlc。
新建无库域可用 `appkit plan new domain labels -no-db -dir . -target labels`。
规则声明变更后单独运行 `appkit sync`，必要的批准由[受保护检查](BOUNDARY.md)完成。
## 同一契约的多个实例

v2 只按[跨域调用与组合](APPLICATIONS.md#跨域调用与组合)在声明中写明契约包、实例名、提供或消费关系及目标。宿主选择远程绑定。名称用于区分实例，不能代替租户或授权检查。存量手写注册仅用于迁移核对，受管项目不得在生成文件之外再注册或解析实例。

## 先计划，再应用

以下命令在 AppKit 仓库内运行，用现有契约夹具验证完整流程。需要 Go 和 `mktemp`；
计划保存在工作区之外，避免输出重定向影响被检查的文件。

```sh
task_workspace=$(mktemp -d)
task_plan_dir=$(mktemp -d)
cp internal/gen/testdata/contract.yaml "$task_workspace/contract.yaml"
go run ./cmd/appkit plan contract -dir "$task_workspace" \
  -in contract.yaml -target generated > "$task_plan_dir/contract-plan.json"
go run ./cmd/appkit apply -dir "$task_workspace" \
  -plan "$task_plan_dir/contract-plan.json"
go run ./cmd/appkit gen contract -check \
  -in "$task_workspace/contract.yaml" -dir "$task_workspace/generated"
# 相同计划、相同最终状态：返回 replayed。
go run ./cmd/appkit apply -dir "$task_workspace" \
  -plan "$task_plan_dir/contract-plan.json"
```

已安装 `appkit` 后，在含 `.appkit.yml` 的域仓库根目录同步规则：

```sh
task_plan_dir=$(mktemp -d)
appkit plan sync -dir . > "$task_plan_dir/sync-plan.json"
# 审查 JSON 后执行；也可用 -digest 绑定审查时记录的 planDigest。
appkit apply -dir . -plan "$task_plan_dir/sync-plan.json"
appkit sync -dir . -check
```

`plan` 不写目标文件或锁文件。它使用原有生成器，记录输入文件和每个输出的
存在性、权限、内容指纹，以及预期最终状态。未变文件用 `assert`，不会重写；
更新保留文件权限，新文件使用 0644。`sync` 只涉及三份规则文件及 `.appkit.yml`；
`contract` 只涉及五份契约产物及输入 YAML。不会读取/执行项目里的任意生成脚本。
此外支持 `plan events` / `plan errors` / `plan wrap` / `plan new`。
`plan schema` 是需要单独授权的例外：不写仓库文件，但会执行临时数据库操作，见下文。

`plan sync` / `plan new domain` 需要不可变 workflow 来源。省略 `-workflow-ref`
时，在持有工作区锁之前解析当前 AppKit 版本：已发布版本可运行 Go 下载并更新
模块缓存，源码联调只接受 AppKit 自身的构建来源或已校验的 AppKit Git 仓库，
不会拿下游项目的 HEAD 冒充框架来源。因此“只读计划”指目标工作区不变，不是
绝对无网络或缓存写入。离线使用时显式传入已核验的完整 40 位 AppKit commit SHA；
`plan sync`、`plan new domain` 与普通 `sync` / `new domain` 均支持 `-workflow-ref`。
仅检查 SHA 格式不证明其已发布或可被 GitHub 获取，来源核验仍是调用方责任。
渲染只消费固定 SHA；计划捕获最终字节，apply 不解析版本或访问网络。

### 升级已发布的 AppKit

**升级已有依赖用 `plan upgrade`，仍由 `apply` 写入。** 仅刷新同版域规则时用 `plan sync`。
多仓先用 [viz -upgrade](UPGRADE_PLAN.md) 固定旧提交、模块清单与待复核差异。
用目标正式版 CLI 生成计划，`target` 为已验证的版本号，`work` 为一个仓库根目录。

```sh
task_plan_dir=$(mktemp -d)
appkit plan upgrade -dir "$work" -to "$target" > "$task_plan_dir/upgrade.json"
# 先审阅计划和标准错误中的提示，将审阅时的 planDigest 保存为 digest
appkit apply -dir "$work" -plan "$task_plan_dir/upgrade.json" -digest "$digest"
GOWORK=off appkit doctor -modules -dir "$work" -target "$target" -json
```

- 默认选择 `.`，自动带上同一模块拥有的直属 `contract/go.mod`。没有根模块或有多个入口时，
  在同一次计划中用 `-module-dir server -module-dir shared/go` 显式列出相对目录。
  指定后不隐含 `.`。不从 `go.work`、相邻项目或其他嵌套模块猜测范围。
  应用后对每个入口目录分别运行上面的 `doctor`。需要工作区构建时再核对启用 `go.work` 的结果。
- 在工作区锁外通过 Go 模块下载解析目标，遵循当前代理和校验策略，可能写入缓存。
  根、`lint`、`cache/redis` 必须解析到同一完整提交，并校验归档和模块声明摘要。
  离线回放需预置三者的源码归档、元数据及来源提交。源码构建用于框架开发回放，
  由维护者事先核对内嵌规则模板与目标版本一致。正式安装的 CLI 必须与 `-to` 同版。
- 计划只替换已声明的 AppKit 依赖及其对应的两条 `go.sum` 记录。
  含 `replace`、`exclude`、缺失或冲突校验和时先查清来源。受管域同时使用 `sync`
  的渲染器更新三份规则。已有文件无法匹配原版或目标渲染时停止，先独立复核规则差异。
  升级不会运行项目代码、执行 `tidy`、改写其他生成物或自动提交。
- 工具提示选中模块的 Go 源码、仓库根 GitHub 工作流中的固定版本，以及工作流里的 PR 编号等式。
  命中内容只记录为输入，不改写测试期望或运行器策略。该提示不覆盖表达式拼接、
  `testdata`、隐藏目录、依赖目录或所有脚本。复核手写内容后仍需检查生成漂移，
  逐模块运行独立构建、测试、`go mod tidy -diff` 并分析已有差异。
- `doctor -modules -target` 对实际构建图中未选中、未知、替换或偏离目标的依赖返回 3。
  先准备完整的本地依赖元数据。CLI 和 lint 工具来源仍单列诊断，不参与此退出码。
  对照 [跨仓报告](UPGRADE_PLAN.md) 检查范围和契约差异，再运行实际调用方及数据库验收。


### 事件、错误码、wrapper 与新项目

下面命令在 AppKit 仓库内运行。单文件生成使用 `-target` 指定输出 .go 文件；
wrapper 的 `-in` 明确选择包含接口声明的一个源文件，不枚举会变化的源目录。
其输入和输出必须在同一包目录；生成后依然需要编译整个包。

```sh
task_workspace=$(mktemp -d)
task_plan_dir=$(mktemp -d)
cp internal/gen/testdata/events.yaml "$task_workspace/events.yaml"
cp internal/gen/testdata/codes.yaml "$task_workspace/codes.yaml"
go run ./cmd/appkit plan events -dir "$task_workspace" \
  -in events.yaml -target events.gen.go > "$task_plan_dir/events.json"
go run ./cmd/appkit apply -dir "$task_workspace" -plan "$task_plan_dir/events.json"
go run ./cmd/appkit plan errors -dir "$task_workspace" \
  -in codes.yaml -target codes.gen.go > "$task_plan_dir/errors.json"
go run ./cmd/appkit apply -dir "$task_workspace" -plan "$task_plan_dir/errors.json"
cp internal/gen/genfixture/service.gen.go "$task_workspace/service.gen.go"
go run ./cmd/appkit plan wrap -dir "$task_workspace" -in service.gen.go \
  -target wrap.gen.go -iface Service -system greet > "$task_plan_dir/wrap.json"
go run ./cmd/appkit apply -dir "$task_workspace" -plan "$task_plan_dir/wrap.json"
go run ./cmd/appkit plan new domain demo -dir "$task_workspace" \
  -target demo -tenant > "$task_plan_dir/new.json"
go run ./cmd/appkit apply -dir "$task_workspace" -plan "$task_plan_dir/new.json"
go run ./cmd/appkit plan new system demosystem -dir "$task_workspace" \
  -target demosystem > "$task_plan_dir/system.json"
go run ./cmd/appkit apply -dir "$task_workspace" -plan "$task_plan_dir/system.json"
```

`plan new` 的 `-dir` 是已存在工作区根，`-target` 是其下的相对目录（可用 `.`）。
计划时目标须不存在或为空；计划只包含 create，不能覆盖任何已有生成路径。
apply 前后新增的无关文件不属于计划目标，框架不会删除它们，也不承诺冻结整个目录。
新项目的参数和内置模板体现为完整计划内容，不会在 apply 时重新渲染。
普通 `new` 与 plan 使用同一个 renderer，基础迁移仍只调用框架库函数取得 DDL。

生成的应用显式声明安全模式，根路由必须分类；旧项目接入候选版本前须阅读
[RELEASE_CANDIDATE.md](RELEASE_CANDIDATE.md) 的启动、身份与 RLS 升级要求。

`apply` 验证计划格式和指纹，再在工作区锁内复核前置条件。输入或输出被修改会返回
`workspace_conflict`，不得通过手改计划里的摘要解决，应重新计划并审查。
无关文件变化不阻断应用；`snapshotDigest` 是所选文件集摘要，不是整个仓库摘要。
带目录 guard 的 schema 计划还绑定指定目录的完整递归成员清单。

### Schema 文档计划

在域仓库中，使用一个**可丢弃的本地 PostgreSQL 实例**，连接用户需有建库权限：

```sh
task_plan_dir=$(mktemp -d)
# TEST_DATABASE_URL 由本地测试环境提供；不要指向生产或共享业务实例。
appkit plan schema -dir . -allow-temp-db -timeout 2m \
  > "$task_plan_dir/schema.json"
# 审查后执行；apply 不使用 DSN，也不会再次执行迁移。
appkit apply -dir . -plan "$task_plan_dir/schema.json"
appkit schema -dir . -check
```

`-allow-temp-db` 显式允许在随机命名的一次性数据库中执行**可信迁移 SQL**。
这不是 SQL 沙箱：数据库角色能执行的集群级操作、扩展或外部访问不由 AppKit 限制。
因此不可把未知仓库的 SQL 交给有权访问业务实例的账号。DSN 来自 `-dsn` 或
`TEST_DATABASE_URL`，不写入计划；连接错误隐藏连接详情。迁移/输出本身仍可能含
敏感内容，计划文件须按源码级别保管。取消后清理使用独立短时限，清理失败明确
报出临时库名，不能把操作失败当作“从未创建数据库”。

规划时捕获 `.appkit.yml`、`db/migrations` 的成员与全部文件内容，再将不可变内存
快照交给生产迁移 runner。`db/schema` 的递归成员（包括空目录）及既有文档同样
在渲染前捕获。新增、删除、改名、改内容都会使旧计划失效，包括新的迁移 SQL。
输出为 `db/SCHEMA.md` 和 `db/schema/`：过时生成文件会明确列为 `delete`；
已有空目录保留。任何旧输出缺标准生成头都会在连接 DB 前拒绝规划，避免覆盖或
清理手写文件；请先将手写内容移到生成目录之外。

直接 `appkit schema` 支持 `-mode auto|schema` 作为配置一致性断言；
尚未启用的仓库 `-check` 仍保留清晰的 notice。

schema 的输入与已有输出累计最多 8 MiB，计划写入载荷另有 8 MiB 限制。
应在迁移可复现的 PostgreSQL 版本、扩展与模板库环境中规划；含随机/外部状态的
SQL 可能导致不同规划结果，不承诺跨环境的绝对纯函数。apply 只应用已捕获的文档字节，
不代表业务数据库已经迁移，也不证明运行中 schema 没有漂移。

`gen contract -check` 独立执行只读漂移检查，列出缺失、内容变化或非普通文件；
不会创建输出目录，也不删除目录里未知文件。它验证生成一致性，不验证两个契约版本
是否向后兼容。升级只验目标声明、生成物和受影响的消费者。

### 契约升级检查

重新生成并运行 `gen contract -check`，按目标版本构建提供方和各消费者，分别验证本地与远程调用。路由变化必须同时更新客户端、服务端及 OpenAPI。历史差异仅供查看，不决定能否发布。

四个独立 Go module 的真实升级验证见 [FRAMEWORK_ACCEPTANCE.md](FRAMEWORK_ACCEPTANCE.md)。

## Agent JSON 与退出码

`plan` 成功输出唯一规范 JSON 文档，`kind` 为 `WorkspacePlan`，
`apiVersion` 统一为 `appkit.dev/workspace-plan/v1alpha2`（schema 计划另带可选
`directoryGuards`）；旧的 `v1alpha1` 文档不再接受。
包含 `planDigest`、`snapshotDigest`、`finalDigest` 和有序 `changes`；
写入内容位于 `contentBase64`。可解码查看内容，但不要重排、格式化后覆盖原计划文件：
解析器要求原始规范字节，包括结尾换行。`-digest` 是可选的人工审查摘要校验。

`apply` 成功及新命令的失败响应使用 `appkit.dev/agent-result/v1alpha1` /
`CommandResult`，含 `command`、`ok`，以及 `data` 或 `error`。
成功数据含 `planDigest` 和 `disposition`（`committed` / `replayed`）；
失败含稳定 `error.code` 与供人阅读的 `message`。进入 apply 内核后的失败同时
保留 `data.planDigest` 和已知 `data.disposition`：例如文件已提交、清理或解锁失败，
仍会返回 `ok: false` 但标明 `committed`。缺少 disposition 或没收到响应不能推断
“没有写入”；保留原计划并按恢复流程处理。stdout 仅输出 JSON，
帮助和 flag 诊断在 stderr；`-h` 只输出帮助、不输出结果文档。
原有 CLI 命令未统一改为 JSON。

| 退出码 | 含义 |
|---|---|
| 0 | 成功或帮助 |
| 1 | 操作失败或宿主不支持所需锁 |
| 2 | 参数、路径或计划无效 |
| 3 | 工作区前置条件冲突 |
| 4 | 恢复或回滚需要处理 |
| 5 | 取消或超时 |

`-timeout` 默认 30s，覆盖锁等待和协作式执行取消；无法强制中断每一个操作系统调用。
使用编译后的 `appkit` 读取这些退出码：`go run` 会将子程序失败包装成自身退出码。

## 恢复与信任边界

应用阶段在同一文件系统暂存新文件、备份旧文件，并在第一次公开替换前持久化日志。
提交错误会尝试逆序回滚；进程异常退出后，应保留原计划并用完全相同的 `apply` 重试。
不同计划遇到未恢复事务会拒绝执行。若重试仍报恢复错误，先保存工作区和日志做诊断，
不要手删 `.appkit-workspace-*`。计划文件及恢复目录可能含源码，应按仓库敏感度保管。

这是带恢复的多文件提交，不是所有外部读者可见的原子文件系统事务。
macOS/Linux 上，遵守同一协议的读写使用目录 inode 的 flock 排他/共享锁；
不遵守锁的编辑器和旧直接写入命令仍可并发修改，框架尽可能检测目标漂移，
不能保证阻止恶意本地写入者。不要混用并发的直接生成与 apply。
不支持该锁协议的平台明确拒绝，不降级成无锁写入。

计划摘要证明内容一致性，不证明作者身份或批准权限。`apply` 是显式文件变更工具，
能执行有效计划中的 create/update/delete/assert；schema 入口会为过时的生成文档产生删除。
只应用来源可信且已审查的计划，不把任意外部 JSON 当作授权，也不要在计划中放入密钥。
`apply` 不执行数据库迁移、部署、业务模块升级、远程调用或制品签名校验；
只有显式授权的 `plan schema` 会在临时数据库执行迁移。

## 验收报告

每个项目运行 `appkit check -json` 核对规则与生成漂移。执行
`appkit viz -root . -lint -category declaration -strict -json` 导出本地项目的声明清单。
扫描范围为当前目录和直接子目录。嵌套更深的应用须单独指定根目录，按项目核对清单和预期分母。
指定多个项目用 `-repo` 和逗号分隔的名称。显式盘点不支持 `-changed`，
解析失败的项目输出错误，不能计作零条声明。

`declarations` 按项目列出普通读写、其中的 Inbox 绑定、手写适配器组及其绑定、生成探活绑定。
JSON 的 `adapters` 逐条给出手写适配器的组名、路由、访问策略和声明的条件开关，
按组名和路由排序。将普通 JSON 接口迁到 `operations` 后，检查该项已从清单消失，
并核对生成接口和调用方。无手写绑定时省略数组。生成探针和单次 RPC 单独计数。
同一组可以绑定多个路由。不要重复加总 Inbox 和写操作。这里统计目标选择前的声明，
不证明已开放、已调用，也不能判断自定义协议是否必要。完整治理报告另运行
`appkit viz -root . -lint -strict -json`。

记录每次验证的版本、命令、实际样本数、失败数、跳过数与原因。分别报告静态检查、
运行时用例、真实数据库、独立消费仓 CI、人工审查的协议与授权范围。未运行的项目标明未验证。

## 后续边界

下一阶段可在真实组合场景需要时增加消费方 binding 清单、模块描述及更完整的契约版本治理。
本轮未承诺移植 mkit 的完整 catalog / resolver / signed
artifact / sandbox / state-transfer 平台，也不把这些研究项作为 AppKit 当前改造的前置条件。
