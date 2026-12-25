# ADR-0248　统一开发路径的验收基线

Proposed · [阶段 0](https://github.com/forgeplex/appkit/issues/248) · [总计划](https://github.com/forgeplex/appkit/issues/260)

目标是让同一个用例只有一份契约、一处业务实现。先在独立模块运行纵向样例，再决定声明格式。本文不冻结字段或增加下游配置。

## 已观测的差距

2026-12-13 的固定提交样本包含 51 个领域，其中 46 个声明 679 组协议适配器和 737 条显式路由，5 个只有默认探活。普通 operations 声明为 0。这里统计声明，无法推算请求量，也不能据此假定所有协议都必须手写。退役和迁移后的仓库需重新取样。

以 v0.24.0 后的 14a232f 为起点，使用 Go 1.27.5、PostgreSQL 18、关闭工作区和测试缓存复测。

```sh
GOWORK=off bash scripts/test-db-local.sh go test -count=1 -v \
  ./internal/acceptance ./internal/assembly \
  -run 'Test(ManagedDomainAndSystem|ManagedSQLCAndDelivery|ManagedContractAssembly|EmbeddedOperations|TypedApplication)$'
```

| 现有证据 | 能证明的行为 | 尚缺的验收 |
|---|---|---|
| internal/acceptance/bindings_test.go 的 TestManagedContractAssembly | 独立契约、纯类型包与具名服务分别装配 | 同一用例在本地与远程的权限、超时、错误对照 |
| internal/acceptance/managed_test.go 的 TestManagedDomainAndSystem、TestManagedSQLCAndDelivery | GetItem、CreateItem、Inbox、租户及普通数据库路径 | 从单一契约生成，受限角色下验证错误事务在首条写入前失败 |
| internal/assembly/typed_test.go 的 TestEmbeddedOperations、TestTypedApplication | 嵌入式 HTTP 与 Inbox 可分别验证 | 同一消费者串联签名网关及无库目标，确认构建依赖裁剪 |

TestManagedDomainAndSystem 还验证普通读接口修改路由、重命名和删除后，旧 Handler 被清除，宿主入口保持不变且能编译。上述样例分别运行。下一步用独立契约、提供方和消费者串起相同的读、写和消息用例。固定硬件、工具链、输入、并发和样本量，分别记录冷构建耗时、依赖包数、手写行数、修改文件数、命令数与请求延迟分位数。新增、修改、重命名、删除后均重跑生成，二次生成应无差异。未打通前保留待验状态。

## 迁移与删除

先验契约，再验提供域、消费者、组合宿主和自有客户端。统一切换时删除重复 API 声明、手写普通 DTO、装配旁路和旧命令。第三方强制协议限于适配器。保持响应大小限制、错误语义和缓存键约束。上线前独立复验下游，不以此表替代 #194、#199 的证据。

## 决策与验收

每行由关联 Issue 的维护者负责。代码列是当前检查起点，包含尚需新建实现的邻近包。正例应实现目标，反例应被拒绝或按目标恢复。验收时用提交和可复跑测试替换“待验”。同一项跨阶段时只列牵头任务。

| 编号 | 目标及正例 | 反例 | 任务与责任 | 代码起点 | 验收证据 |
|---|---|---|---|---|---|
| 1 | 目录按同一规则组织，由 AppKit 根据实际业务声明生成必要文件，不生成无用的空文件 | 空目录占位 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 2 | 强制统一 DDD + 六边形架构，由 AppKit 检查依赖方向和代码位置 | 越层依赖 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 3 | Domain 和 System 使用同一套架构规范，由仓库角色决定允许拥有的业务能力，Agent 无法选择架构模式 | 宿主越权写库 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 4 | 强制一个用例一个实现文件及对应测试文件 | 多用例混写 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 5 | 所有代码目录必须属于 AppKit 认可的结构，共性技术能力统一上移到框架 | 自建公共包 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 6 | 采用依赖白名单，通用技术依赖由 AppKit 统一管理，业务专属 SDK 只允许出现在指定的 Integration 层 | 未批准驱动 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 7 | 统一使用 Contract First，删除独立的 API 定义体系，HTTP、RPC、Local 调用共用同一份业务契约 | 双份声明 | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 8 | 每个 Domain 拥有自己的独立 Contract Go Module，逐步消除集中维护其他 Domain 契约的仓库 | 集中大模块 | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 9 | YAML 声明，生成 Go 类型、校验器、接口、SDK、OpenAPI 和文档 | 手改生成物 | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 10 | 强制区分 Command 和 Query，由框架决定对应的事务、幂等和存储访问方式 | 漏标读写 | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 11 | 禁止手写接口 DTO，统一由 Contract 生成。领域实体和值对象仍由 Domain 编写 | 手写DTO | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 12 | 支持契约内部复用，跨域复用必须显式引用已发布契约，通用基础类型由 AppKit 提供 | 引入他域内部包 | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 13 | 按资源语义生成 GET、POST、PUT、PATCH、DELETE 和业务动作 | 动词与操作冲突 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 14 | 所有普通 JSON 接口统一使用 `data` 外层，分页额外提供 `pagination`，错误使用 RFC 9457 | 裸响应 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 15 | 普通列表统一采用游标分页，需要跳页和总数的业务报表使用框架固定的报表分页契约 | 任意分页结构 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 16 | 输入和输出全部根据 Contract 自动验证，禁止 Agent 自己实现重复的基础校验 | 非法输出通过 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 17 | 允许契约静态绑定固定签名的领域纯函数校验器 | 动态注册校验 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 18 | 未知字段、重复字段、非法类型全部拒绝，禁止隐式类型转换 | 未知或重复字段 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 19 | 使用 AppKit 指定的精确数值类型，JSON 统一使用字符串，禁止使用浮点数表示金额 | 浮点金额 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 20 | 强制声明敏感字段，由框架统一管理日志脱敏、错误回显、文档示例和对外输出 | 明文回显 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 21 | 由 Project 的受保护 Surface 统一决定，业务接口只声明业务权限 | 域覆盖认证 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 22 | 框架负责认证机制，机器身份由既有认证提供方验证 | 自建机器认证 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 23 | 默认拒绝，公开接口必须经过受保护的 Public Surface 声明和独立审批 | 未审批公开 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 24 | 统一权限码格式及动作词典，根据契约生成权限目录，AppKit 检查重复、缺失及权限变更 | 重复权限 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 25 | 禁止业务 Agent 自行注册 Middleware。必要扩展只能实现框架定义的固定阶段接口 | 自装中间件 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 26 | 宿主按目标绑定数据库能力，服务端使用 PostgreSQL 与 sqlc，嵌入场景按需绑定 SQLite 或 DuckDB | 无库目标拉入驱动 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 27 | 框架根据 Command 管理本地原子写事务，Query 使用受管读取，远程调用和跨域编排不持有本地长事务 | 传外层上下文写入 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 28 | 强制 Contract 调用。进程内和远程调用共用相同语义，部署方式由 System 决定 | 绕过契约 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 29 | 持久化业务事件统一使用 Transactional Outbox，消费统一使用 Inbox，禁止业务代码自行操作消息队列 | 提交后丢事件 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 30 | 禁止业务层直接操作 Redis。缓存由 AppKit 提供统一受控接口，缓存一致性要求不满足时直接访问权威数据源 | 业务直连缓存 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 31 | 每条可机械验证的决策都要对应 Generator、Lint、Runtime Guard 或自动化测试 | 无执行证据 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 32 | 完全禁止业务仓自行禁用架构规则，例外必须由 AppKit 统一管理 | 自行关规则 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 33 | 由 CLI 生成标准骨架，最终通过文件结构和代码检查强制一致性 | 非法骨架 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 34 | 统一所有常规开发命令，额外运维能力由框架提供标准入口 | 私有命令分叉 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 35 | 框架生成基础契约测试，业务开发者补充真实业务规则测试，禁止空测试通过 | 空测试 | [#258](https://github.com/forgeplex/appkit/issues/258) 验收 | `internal/acceptance` | 待验 |
| 36 | 以 Contract 为唯一事实源，自动生成 Go Client、OpenAPI、接口文档及其他支持的语言 SDK | 手写SDK | [#250](https://github.com/forgeplex/appkit/issues/250) 契约 | `internal/gen` | 待验 |
| 37 | 集成到 AppKit CLI 和 Viz，检查所有项目的版本、规则覆盖、架构违规和技术债 | 文档与检查漂移 | [#258](https://github.com/forgeplex/appkit/issues/258) 验收 | `internal/acceptance` | 待验 |
| 38 | 完成真实项目验证后，全部强制迁移并删除旧实现，不长期保留兼容层 | 并存旧入口 | [#259](https://github.com/forgeplex/appkit/issues/259) 迁移 | `internal/upgradeplan` | 待验 |
| 39 | 自有商户接口整体切换，第三方强制协议由适配器保持 | 自有协议豁免 | [#252](https://github.com/forgeplex/appkit/issues/252) 入口 | `httpserver` | 待验 |
| 40 | 新增能力必须融入已有开发路径，需要替换技术方案时统一迁移 | 多技术路线 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 41 | 建立真实 Domain、Gateway 和 System 验证矩阵，发布前验证受影响消费者，破坏性版本进行全量验证 | 仅跑样例 | [#259](https://github.com/forgeplex/appkit/issues/259) 迁移 | `internal/upgradeplan` | 待验 |
| 42 | 所有项目使用统一的架构基线。破坏性升级强制全量迁移，普通补丁按影响范围升级 | 混用基线 | [#259](https://github.com/forgeplex/appkit/issues/259) 迁移 | `internal/upgradeplan` | 待验 |
| 43 | 强制领域状态变更通过聚合或领域对象的方法执行，关键字段私有化 | 外部改状态 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 44 | 固定使用 New 和 Restore 两种受控构造入口，禁止外层随意构造非法领域对象 | 字面量恢复 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 45 | 禁止共享领域实体。跨域只共享 Contract 类型，领域内部拥有各自的业务模型 | 共享实体 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 46 | Command 经过聚合和受管写事务，Query 通过只读端口直接返回查询投影，无需为查询强制加载完整聚合 | 查询写库 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 47 | AppKit 提供统一 Job 声明和调度机制，禁止 Domain 自行启动后台 goroutine 和定时器 | 自启调度 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 48 | AppKit 统一管理重试、退避、超时、最大次数、死信和恢复，Domain 声明业务错误是否可重试 | 无限重试 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 49 | AppKit 提供持久化流程执行所需的通用机制，Domain 定义业务状态机、步骤和补偿语义 | 内存丢进度 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 50 | 领域对象记录待发布的领域事件，Application 负责映射为对外契约事件，框架负责持久化和投递 | 事务外投递 | [#253](https://github.com/forgeplex/appkit/issues/253) 领域 | `internal/assembly` | 待验 |
| 51 | 区分业务文件与工作区访问，按决策 82 分配职责 | 绕过文件域 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 52 | AppKit 统一管理 PostgreSQL、SQLite、DuckDB 各自适用的迁移、版本、校验和及升级测试，允许不同 SQL 方言 | 篡改迁移 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 53 | 允许，但必须明确一个主事务存储，其他存储通过框架受管的暂存、提交后动作、补偿和恢复机制协调 | 假设跨库原子 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 54 | 禁止业务层直接使用文件系统 API，统一通过受管文件端口，基础设施适配器除外 | 任意文件访问 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 55 | AppKit 提供统一 HTTP Client，管理超时、连接池、追踪、网络策略、错误和受控重试。Domain 只实现外部协议适配 | 裸客户端 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 56 | 入站适配器按协议验签并确认，框架提供防重放与幂等机制 | 未验签处理 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 57 | AppKit 提供标准 Clock、ID 生成和安全随机能力，业务层通过固定接口使用，方便测试和重放 | 业务直取时钟 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 58 | AppKit 管理配置加载、校验、环境变量映射、Secret 引用和脱敏。业务代码禁止直接读取环境变量 | 明文密钥 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 59 | 框架自动管理访问日志、Trace、Metrics 和通用错误日志，Domain 只声明业务审计事件及必要的业务指标 | 日志泄漏 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 60 | AppKit 固定一套传输规范，包括 UUID、UTC 时间、精确十进制字符串和超出 JavaScript 安全范围的整数表示 | 时间无时区 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 61 | Contract 声明业务错误，框架生成强类型错误及 HTTP、RPC 映射，业务代码禁止自行构造外部错误结构 | 未声明错误 | [#251](https://github.com/forgeplex/appkit/issues/251) 校验 | `apperr` | 待验 |
| 62 | 允许破坏性迁移，保留 apidiff 报告、迁移说明和消费方验证 | 旧版阻断升级 | [#259](https://github.com/forgeplex/appkit/issues/259) 迁移 | `internal/upgradeplan` | 待验 |
| 63 | 从 Contract、Migration 和应用声明生成 API 文档、ER 图、事件目录、权限目录和依赖关系图，禁止重复手写技术事实 | 手填关系图 | [#258](https://github.com/forgeplex/appkit/issues/258) 验收 | `internal/acceptance` | 待验 |
| 64 | 将架构规范、正确示例、错误解释集成到 AppKit CLI，支持结构化 JSON 输出 | 规则无法定位 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 65 | 支持 `appkit fix`，自动修复确定性的结构、格式、生成物和规则漂移问题，禁止自行修改业务语义、权限及数据 | 自动猜业务意图 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 66 | 提供统一闭环，并复用现有生成和检查能力，Makefile 作为同一套能力的薄入口 | 两套生成结果 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 67 | 强制包含规则编号、ADR、文件位置、违规原因、正确位置、修复建议及示例 | 无修复指引 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 68 | 通过依赖、调用、生成物及已知重复实现检查尽可能阻止，并对重复技术能力进行集中治理 | 复制基础设施 | [#249](https://github.com/forgeplex/appkit/issues/249) 工具链 | `internal/archcheck` | 待验 |
| 69 | 建立一个持续通过全部架构检查的官方参考项目，同时使用真实业务仓作为回归验证对象 | 样例漂移 | [#258](https://github.com/forgeplex/appkit/issues/258) 验收 | `internal/acceptance` | 待验 |
| 70 | 由 AppKit 提供统一状态定义、强类型代码生成、转换检查和自动化测试 | 自建状态机 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 71 | 在 Domain 聚合目录中使用 `state.yaml` 声明，生成状态类型、动作和转换矩阵 | 手写转换表 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 72 | 具有持久化业务生命周期的聚合必须通过状态机管理状态变化，普通属性和无状态对象无需虚构状态机 | 持久状态绕过生成器 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 73 | 完全禁止，状态字段私有化，只允许受控构造、恢复和生成的转换方法写入 | 直接赋值 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 74 | Domain 编写固定签名的纯函数 Guard，AppKit 自动绑定和执行，所需外部事实由 Application 提供 | 副作用守卫 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 75 | 支持多个明确命名的状态维度，由聚合统一维护跨维度业务不变量，同一次业务动作原子更新 | 破坏维度不变量 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 76 | 强制持久化状态转换携带并发版本或等价的原子条件检查，框架统一处理冲突，涉及其他数据时增加必要的事务锁和约束 | 旧版本覆盖 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 77 | 所有持久化业务聚合自动记录状态变化历史，按统一的数据治理策略管理保留期限 | 缺失历史 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 78 | 每次状态变化自动产生内部转换事实，真正需要对外发布的业务事件由 Domain 明确声明，框架负责 Outbox | 默认外发 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 79 | 框架提供统一的重复、冲突、过期事件处理机制，Domain 明确业务事实判断规则，禁止自动忽略冲突 | 重复生效 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 80 | 自动生成 Mermaid 状态图、转换矩阵、Guard 清单和测试覆盖报告，集成 AppKit Viz | 图与实现漂移 | [#254](https://github.com/forgeplex/appkit/issues/254) 状态机 | `internal/gen` | 待验 |
| 81 | 先评估现有工作流领域的能力，复用其编排职责 | 重建编排引擎 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 82 | 业务文件及对象存储归已有文件领域，工作区通过受管文件端口访问 | 重复文件服务 | [#256](https://github.com/forgeplex/appkit/issues/256) 存储 | `pgtx` | 待验 |
| 83 | 出站投递复用已有通知领域，入站协议归集成适配器 | 重复投递服务 | [#257](https://github.com/forgeplex/appkit/issues/257) 运行时 | `job` | 待验 |
| 84 | 逐项证明业务中立、无法复用既有域、可强制、依赖可裁剪且没有第二条路径 | 框架引入业务规则 | [#248](https://github.com/forgeplex/appkit/issues/248) 架构 | `docs/adr` | 待验 |
| 85 | 支持多个相互关联的状态维度，通过业务动作协调转换，统一维护业务不变量 | 维度部分提交 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 86 | 主状态由领域规则推导，允许持久化查询投影，禁止其他代码独立修改 | 手改投影 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 87 | 框架提供通用事实接收、去重、持久化和恢复机制，Domain 定义业务事实及其有效性 | 相同事实二次生效 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 88 | 外部请求结果未知时进入明确的 Unknown 处理路径，禁止自动推断业务失败 | 超时即失败 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 89 | 支持等待前置证据、后续重新处理、主动核对和异常恢复，禁止静默丢弃有效事实 | 丢弃先到通知 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 90 | 仅允许通过生成的业务动作及事实接口触发状态转换 | 调用者指定终态 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 91 | 退款与退回使用独立对象，支持多次、部分、全额退回及独立账务结果，原交易保留完整历史 | 覆盖原交易 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |
| 92 | 框架生成通用测试矩阵，Domain 补充具体业务事实和预期业务效果 | 缺冲突用例 | [#255](https://github.com/forgeplex/appkit/issues/255) 恢复 | `internal/acceptance` | 待验 |

## 阶段 0 复验记录

2026-12-14 对升级清单中的 62 个现役仓库、84 个独立模块按默认分支提交取样，84 个均声明 v0.24.0。按模块分别保留入口、协议、操作、类型、引用、存储、状态赋值和 CI 文件证据。排除测试、样例和依赖副本后，观察到 90 处生成的 main、684 组协议声明、0 个普通操作声明。非生成源码按类型名后缀匹配 1458 个 DTO 候选，按 State 或 Status 字段直接赋值匹配 587 处候选。静态匹配用于安排迁移，不代表活跃接口、违规或实际流量。测试内的调用次数单列。

[独立模块原型及测量](../../examples/catalog/README.md) 已串联本地与远程读写、签名入口及消息重放。原型通过后仍需在最终实现复测。对新能力采用以下准入记录。

| 能力 | 中立性及现有职责 | 强制点 | 依赖及选择 |
|---|---|---|---|
| 契约和调用边界 | 与目录示例业务无关，复用现有契约生成器 | 接口编译、边界包装及服务路由 | 调用者只引用契约，宿主绑定目标 |
| 事务及消息 | 重用受管 Writer、Inbox 和 Outbox | 事务作用域及数据库角色测试 | 无库消费者不编入 pgx |
| 业务键与冲突语义 | 具体领域决定哪些事实等价 | 提供方测试验证同键冲突 | 不向框架添加业务策略开关 |
| 文件、投递和编排 | 保留已有专业领域所有权 | 接入阶段按职责验证适配器 | 不在核心复制存储服务、投递服务或流程引擎 |

后续每项提案都须说明上述四列，并列出新增选择。无法证明框架职责或无法约束调用路径的提案保留在领域或独立适配器。
