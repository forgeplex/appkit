# 让必需的事件订阅可检查

先用[事件清单](EVENT_INVENTORY.md)确认宿主、目标、参与域和离线契约。普通项目不需要策略文件。检查任务显式传入经审阅的策略，读取同一次扫描的结果。保护 CI 的工具版本、参与域列表、缓存及策略来源，避免候选分支自行更换核对范围。

```sh
appkit viz -events -root ./shop -domain ./catalog -domain ./billing \
  -event-policy ./reviewed/shop-events.yml -json
```

```yaml
version: 1
host: shop
requirements:
  - target: shop
    producer: catalog
    topic: catalog.item.created.v1
    version: v0.8.0
    subscribers:
      - {name: billing.CreateInvoice, version: v0.7.0}
```

每条要求由目标、生产域和主题唯一定位。这里的版本分别是宿主锁定的生产和消费契约模块版本。程序同时核对本地归档、校验和及源码中的契约声明，策略里不再定义字段。必需项缺少证据时检查失败。修改策略以外的主题不会自动增加消费要求。

## 谁负责消费

- `subscribers` 列出必需的受管订阅。扇出时逐个列出不同逻辑处理器。相同处理器的多个副本只登记一次。两个启用的处理器意外共享同一个 Inbox 去重键时检查失败。
- 外部责任可与受管订阅并存。示例为 `external: [{name: partner, proof: review-17, until: '2030-01-01T00:00:00Z', revoked: false}]`。给出非空的审阅记录引用和明确时区的到期时间。到期当刻起或标记撤销后检查失败。负责人在仓外核实证明并及时登记撤销。工具不会访问外部服务来验证证明内容或探测订阅状态。
- 无需消费时仅写 `noConsumerReason: 只记录供人工导出的事件`，与上述两种要求互斥。仍核对生产操作和固定契约。
- 生产方必须挂载并能定位到发布调用。生产域的 `DisableWorkers` 控制消费工作进程，写入 Outbox 和配置总线有各自的条件。消费方未挂载、关闭工作进程或启用情况不明都不能满足订阅要求。

## 字段升级顺序

从生产者能发出的数据出发，核对接收方能否解码。Inbox 使用 `wire.DecodeFields`，未声明的键会被拒绝。

按 JSON 编码后的类型核对。清单中的 `type` 保留声明，`wireType` 表示编码类型。普通 Inbox 标量只接受 JSON 字符串。事件中的 `decimal` 和 `timestamp` 按字符串传输，`int64`、`int` 和 `bool` 分别产生数字或布尔值，不能交给字符串输入。可选时间指针省略时不能满足必填输入。列表按元素检查，命名对象按实际 JSON 字段递归检查，例如 `entries[].id`。

| 变更 | 对旧版本的影响 |
| --- | --- |
| 消费方先增加可选字段 | 旧消息可以省略，随后再升级生产方 |
| 生产方先增加字段，即使可省略 | 旧接收方收到该键会拒绝 |
| 消费方新增必填项或生产方开始省略必填项 | 检查失败 |
| 改名、类型改变、生产枚举超出消费枚举 | 检查失败 |
| 缺少枚举范围、存在无法推断的约束或手工组装负载 | 无法证明兼容，必需项失败 |

字段结构兼容仍需验证实际值。事件类型本身不保证消息大小、列表长度、字符串内容或键值总字节数。未初始化的列表和映射可能编码为 `null`，不能被 Inbox 当作空容器读取。需要保留空集合时，生产方应显式初始化并对照接收方规则做实投测试。

## 排查与撤回

带策略的 JSON 包含 `inventory` 和 `findings`。每个问题标出从 1 开始的要求序号、目标、主题、生产与消费位置。源码位置缺失时回指要求。先核对 `*_unknown`、`*_version` 及 `*_snapshot_mismatch` 的锁定输入，再核对 `subscriber_missing`、`subscriber_disabled`、`subscriber_conflict` 和 `field_*`。修复后重新运行相同命令。输入无效时输出 `error`。检查失败和输入无效均返回非零。

去掉 `-event-policy` 即恢复只读盘点。命令不会启动服务、写库或回放消息。静态要求通过后，单独核对注册表、Outbox、Inbox 和消费方业务记录，再核实业务终态。
