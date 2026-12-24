# 盘点迁移前后的 HTTP 入口

在域与宿主的**固定版本工作副本**上运行。盘点读取声明和必要的本地契约缓存，输出 JSON。不会执行项目代码、运行服务、修改工作副本、下载模块、生成审批摘要或应用迁移。

```sh
# 盘点独立域，包括已有顶层 exposure 的项目
appkit gen app -inspect-migration -dir ../catalog

# 对比独立入口
appkit gen app -inspect-migration -dir ../catalog -compare ../catalog-next

# 对比宿主中同一域的各目标
appkit gen app -inspect-migration -dir ../shop -domain ../catalog \
  -compare ../shop-next -compare-domain ../catalog-next
```

宿主一次指定一个已声明的域模块。省略 `-compare-domain` 时，两个宿主使用相同的域快照。省略 `-domain` 时，只能核对本地操作和绑定声明。其他域的绑定保留为 `missing_declaration`，逐域补查。宿主只使用自己的目标绑定。依赖域的独立入口即使选择了该操作，也不会替宿主开放它。

宿主盘点的 `adapters` 按包和声明顺序列出本地接口和引用的域协议，包括访问策略、条件和中间件。盘点输出沿用 `targets[].handlers` 表示 `applications` 中程序、服务包、所属模块和监听入口的展开关系。另核对显式任务选择、一次性命令参数及入口保护。旧侧只有声明而没有目标选择时，不能据此断定入口已启用。调整包内声明会产生 `adapter_changed`，调整目标选择会产生 `target_changed`。实际监听和运行顺序请用 `Routes()` 验证。

## 先看变化，再查明细

- `baseline` 和可选的 `candidate` 各列出目标 `targets`、入口 `entries` 和待复核项目 `review`。按目标和完整操作名查找，例如 `shop`、`catalog.GetItem`。同一协议可以有多条路径。
- `changes` 汇总目标、依赖声明、复核项和操作组的差异。逐项核对 `added`、`removed`、`mounted`、`unmounted`、`unverified` 和 `changed`。没有候选时列表为空。声明位置变化也可能触发差异。列表为空不证明业务或报文等价。
- 查看 `selection`、`source`、`bindingSource`、方法、路径和 `bind`。未绑定的 YAML 操作仍显示原路径和输入来源。分离式 DSL 通过宿主 HTTP 声明提供路径和实际绑定。核对 `fields`、`rules`、`output`、`envelope` 和成功状态码，特别留意路径参数、可信身份字段、嵌套对象和分页响应。
- 核对受众、提供方、方案、策略、权限、作用域选择器、逐笔确认和每个目标的权限上限。目标的 `presets` 指向兄弟程序，`roles` 记录部署声明的模块归属。宿主 `requires` 仅列出其声明模块在 go.mod 中的版本要求。缺少固定版本、有替换或已排除的版本显示为空。必须另行验证实际解析版本和工作副本的对应关系。

| status | 可以得出的结论 |
| --- | --- |
| `mounted` | 目标静态选择了该入口，适用的声明检查通过。仍须验证实际注册、运行配置与授权。 |
| `unmounted` | 目标声明未选择该操作。对比候选并验证未开放的地址仍返回 404。 |
| `unverified` | 需要核对 `reason`，例如缺少声明、权限上限不符、条件协议或旧格式。 |

`next` 给出后续工作。`check_dsl` 需验证新 DSL 与调用方。遇到 `review` 应人工审阅绑定、策略和协议。遇到 `verify` 应先补齐证据。签名、条件启用、适配器载荷、动态作用域、嵌套字段和确认器等风险列在 `review` 或 `reason` 中。逐笔确认与目标身份不匹配时标记为 `confirmation_audience_mismatch`。平台命令和 `dispatch` 需要用户身份，普通租户命令也可使用签名 API。业务代码决定的字段裁剪、对象授权和实际验签需另行测试。

## 验证边界

- 使用现行生成器解析 `contract/contract.yaml`、`contract/*.appkit`、`http/*.appkit`、项目声明和 RPC 契约。指定消费方法的项目还需要生成器要求的离线模块缓存。仅读取受管业务入口和声明的协议组，框架隐式探针、手写路由和运行时动态装配另行核对。
- 对仍有可解析 v2 项目声明和旧 `api/http.yaml` 的域，只能提取支持的 version 1 声明供人工比对。旧操作标记为 `legacy_http`，旧版平铺响应与当前 `data` 包装分别列出。保持[旧基线的独立复核要求](BOUNDARY.md)。无法解析入口或获取必要归档时命令失败。
- 历史域可能同时保留旧 HTTP 路由和先行发布的契约。只有用 `-compare` 明确替换该域时，才允许旧侧同时有 `api/http.yaml` 和 `contract/contract.yaml`。宿主替换依赖还须指定 `-compare-domain`。此时仅从旧 HTTP 声明提取入口，另一份契约仅记录文件摘要 `parallelContractSHA256` 和 `parallel_contract_unverified`，不解析其内容或推断哪个版本已上线。单独盘点、候选侧和生成仍拒绝这种并存输入。
- 退出码 0 表示报告生成成功，允许有差异或未核验项。工作副本分别加读锁，多个目录间没有原子快照。报告含项目接口与权限信息，按源项目的可见范围保管。
- 早期 YAML 及 `syntax = "v1"` 的 `.appkit` 文件仅可在提供替换副本后作为旧侧读取。工具直接提取原声明及位置，保留原始资源名和类型名。单独盘点、候选、格式化和生成都要求当前语法。
- 盘点命令独立使用，不能与 `-fmt`、`-check` 或导出选项组合。按[宿主入口检查流程](APPLICATIONS.md#核对宿主-http-入口)核对本地处理器、手写候选和实际监听面。用新旧客户端和真实处理器逐目标测试成功、拒绝和未挂载场景，核对状态码、响应体和调用次数。
