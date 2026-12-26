# ADR-0417 领域操作与实例 HTTP 入口分开声明

状态为 Proposed，示例由 `TestDomainAndTargetDSL` 和 `TestContractDSL` 执行。

## 决定

采用[专用语法](../DSL.md)，早期 YAML 格式的 `.appkit` 仅在[只读对比](../reference/OPERATIONS.md)的旧侧读取。字段规则、枚举、事件和错误复用同一套定义。项目不执行文件中的代码。业务能力以操作命名，实体和数据库映射不属于这套语法。

1. 领域在 `contract/*.appkit` 声明 syntax、domain、permission、type 和 query 或 command。文件按路径排序，名称在整个域内唯一，引用可跨文件。字段复用 wire.Rule，string 表示必填字符串，optional 表示可省略，enum 限定完整取值。输入和输出同名字段须使用相同约束。每个操作选 query 或 command，指定既有动作、资源、具名输入输出及本域权限。权限名不含域前缀，目录生成完整码。这里不登记 HTTP 入口。
2. 系统在 `http/<入口集>.appkit` 指定受众、策略引用及每条路由唯一的字段来源。目标在 `.appkit.yml` 通过 http 选择入口集，由 session 绑定策略实现和明确的权限上限。上限交由独立边界评审。旧 exposure 和新入口集不能同时生效。首批只支持显式用户会话，签名 API、服务身份及特殊协议保留原有声明，不能借用户路由降级。
3. 编译时使用同一个 Operation、规则、服务 SDK 和用例生成器。读操作可以映射 GET 或只读 POST。写操作保持领域动作要求的 HTTP 方法和执行器。字段只来自 path.id、query、body、principal.user_id 或 principal.tenant_id。身份来源来自已验证 Actor。示例假定租户与商户一一对应。不具备这个条件的系统必须先实现可信归属解析，不能把令牌里的任意字段当成商户。
4. 运行时按操作名与域声明关联。缺少声明、权限超出上限、字段不完整、会话策略未注册或被旧入口引用时拒绝预检。路由表只决定实例能接收哪些请求。当前主体要通过精确权限及实时会话检查。每个领域操作的 Authorize 方法在使用数据前检查具体对象及范围。命令在回放前检查，执行时在事务内复核。不能从静态声明推断真实归属、跨租户授权、签发方的可靠性或业务最终状态。

## 可执行例子

[领域](../../internal/gen/testdata/roles/contract/merchant.appkit) 给同一个资源定义两个读取和一个修改，共用一个读取输入，三个权限各定义一次。基础响应固定三个字段，管理详情固定五个字段。写回执只有 id，修改权不会附带读取管理详情的权限。若只改变筛选范围或入口，复用现有 Query。[运营](../../internal/gen/testdata/roles/http/ops.appkit) 通过只读 POST 复用基础查询，[自助](../../internal/gen/testdata/roles/http/self.appkit) 从可信租户取得 id。两个目标共用同一套领域实现，不按角色裁剪一个大对象。

| 业务事实 | 旧操作声明 | 新领域声明 | 同一受管路径 |
|---|---|---|---|
| 只读基础资料 | action 为 read，input 指定 path.id | query 为 read，input 指定 GetMerchantReq | 校验和对象授权后调用 getMerchantProfile |
| 修改费率 | action 为 patch，confirmation 指定 update_fee | command 为 patch，同一 confirmation | 授权、逐笔确认、幂等、事务和最小回执 |
| 事件复用无确认的普通写入 | inbox 为 catalog.item.v1 | command 为 create，inbox 为同一主题 | 事件授权、Inbox 去重及原子写入 |
| 跨域读取 | packages 声明消费已有 Service | 依赖仍在 .appkit.yml | 原有 contract wrapper 和上下文防火墙 |
| 由外部权威决定最终结果 | action 为 dispatch | command 为 dispatch，声明确认 | 应用负责查询外部最终结果，不借本地写入模拟完成 |

业务开发者需确认是否持久化、谁拥有最终状态、是否同步得到结果及谁负责故障恢复。纯计算用 query，写入或锁价用 command。需要可靠后台推进的本地命令用 create 和已声明的 awaitJob。第三方强制协议沿用受管适配器并独立评审。工作流名称和 HTTP 动词不能证明这些事实。

## 验证范围

运行 `go test ./internal/gen -run TestDomainAndTargetDSL` 和带有一次性 TEST_DATABASE_URL 的 `go test -race ./internal/acceptance -run TestContractDSL`。首次测试包含独立域构建、分目标的生成和受限数据库登录、事务回滚、重放与撤权。两个目标用临时测试密钥签发令牌，经过 OIDCVerifier 校验各自的签发方和受众。运行时会话状态由测试模块提供。外部 SSO、依赖级公开 SDK 和完整跨仓成本单独验收。使用 contract.yaml 的项目继续以原声明工作。
