# 核对宿主的事件声明与订阅

在组合宿主旁准备参与核对的域源码。用同一条命令列出所有目标下的生产操作、事件声明和消费处理器。每个 `-domain` 指向一个独立的受管域。

```sh
appkit viz -events -root ./shop -domain ./catalog -domain ./billing
appkit viz -events -root ./shop -domain ./catalog -domain ./billing -json
```

命令只读本地声明、Go 源文件和已缓存的模块归档，不执行项目代码，不启动工作进程，不发送消息，也不连接数据库。它不会扫描相邻仓库来补齐消费方。相同输入下改变 `-domain` 的顺序不影响文本和 JSON。

## 先看范围

要把指定目标下的订阅及字段兼容性作为必需检查，请参见[事件消费要求](EVENT_POLICY.md)。

`host`、`targets` 和 `domains` 列出宿主、目标和本次提供的域。未声明自定义目标时使用宿主名。`coverage` 按目标和主题列出静态启用的受管处理器。比如 `enabledSubscribers=[billing.CreateInvoice,shipping.ShipItem]` 表示两个独立订阅。同一个处理器在不同目标出现时仍使用相同的逻辑身份，不能据此断定副本数。

`enabledSubscribers=[]` 只说明在本次提供的源码和该目标下，没找到能确认启用的受管订阅。先查看 `unknown` 中缺少的模块、动态调用和契约证据。外部消费方、明确无需内置消费的主题应由宿主策略标明，不能从空列表推出责任归属。

## 逐行追溯证据

| 列 | 含义 |
| --- | --- |
| `kind=schema` | 生成器核准的事件类型。即使没有发现发布调用也会列出。 |
| `kind=publish` | 受管命令在源码中调用写入作用域的 `Publish`。用 `operation`、`source` 定位调用，`contract`、`declaration` 定位事件包及声明。 |
| `kind=inbox` | 由操作声明生成的处理器。订阅方的声明和版本独立于生产方。 |
| `kind=dynamic` | 手工注册、间接调用或无法可靠关联的源码站点。仅记录可识别的主题及相对位置，不计入受管处理器。 |
| `workers`、`workerSource` | 是否有静态启用依据及其位置。可能为 `enabled`、`disabled`、`unmounted`、`unknown`。 |
| `published`、`registration`、`consumed` | 实际发布、运行时注册、消费成功需要分别取证。离线结果均为 `unknown`。 |

`subscriber` 用域名和操作名标识逻辑处理器。生成器写入的 `inboxId` 是域名加主题，和事件 ID 一起去重。例如 `billing.CreateInvoice` 消费 `catalog.item.created.v1` 时，去重标识为 `billing.catalog.item.created.v1`。同域不同处理器复用主题时可能共享去重键。没有消息系统配置证据时，`group` 固定为 `unknown`，不采用处理器名、注册名或去重键猜测。

## 版本和字段

`format` 是生成器的声明格式。`version` 和 `versionSource` 标出宿主 `go.mod` 对该行所属域的 `/contract` 模块的固定要求及位置。替换、排除、缺少或含混的要求会导致版本或证据未知。即使要求明确，也不能据此推断完整依赖图最终选择的版本或线上实例使用的版本。

`contractEvidence` 使用宿主 `go.sum` 校验本地缓存中的模块 ZIP，并对照生成器此次实际读取的 `contract.yaml`、命名包声明和 `*.appkit` 文件。可在受信任务中通过 `APPKIT_CONTRACT_CACHE` 指定绝对路径的 Go 模块缓存根目录。

- `verified` 表示归档摘要、模块路径和声明文件集及其字节内容一致。核对范围不含域的业务实现、生成的 Go 代码及部署制品。
- `mismatch` 表示发现模块归属或声明内容冲突。
- `unverified` 表示证据不足，例如缓存缺失、摘要无法核准或归档缺少声明。清单仍可读取。

JSON 的 `fields` 使用事件字段及 Inbox 解码器接收的名字。`[]` 表示声明的空集合，`null` 表示未确认。直接使用生成事件类型构造消息，且生产操作中局部变量没有额外使用或改写，才能沿该调用核对字段。手工组装 `appkit.Event` 即使能关联主题，也无法证明负载满足声明。同主题多个声明无法唯一确定字段时保留未知。

## 静态检查的边界

Go 忽略的文件不提供证据。平台专用文件、构建约束、依赖 cgo 的源文件以及被替换或取址的写入作用域无法提供通用的装配或发布证据。命令内部的分支是否实际执行仍需运行时验证。

默认组合使用宿主的 `modules`。自定义 PostgreSQL 目标仅识别 `cmd/<目标>/` 中 `options` 直接返回的 `bootstrap.Options`，其中 `Modules` 回调直接返回模块列表。显式 `DisableWorkers: true` 记为禁用，列表中缺少的模块记为未挂载。条件分支、辅助函数、自定义启动命令和计算得到的开关缺少充分证据时记为未知。清单按声明和源码判断，不做完整的 Go 类型检查、控制流分析或实际启动参数求值。

要核对框架的真实行为，可运行仓库的 `TestManagedSQLCAndDelivery` 验收。它使用一次性 PostgreSQL，核对真实生成模块关闭和开启工作进程时的注册表差异，向 DirectBus 投递样例，再通过独立连接按去重标识、事件 ID 和主题读取已提交的 Inbox 记录及业务结果。该验收只证明测试宿主的行为。
