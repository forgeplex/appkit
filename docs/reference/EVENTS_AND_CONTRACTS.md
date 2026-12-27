# 事件清单、契约兼容性、消费方法与业务引用

本页整合跨仓事件核对、契约兼容性检查、受限消费方法生成与可选业务引用 `refs`。

---

## 1. 事件清单与消费策略（`viz -events`）

离线核对组合宿主下各目标的事件生产、声明、Inbox 消费处理器与契约版本证据（不执行代码、不连数据库）：

```sh
appkit viz -events -root ./shop -domain ./catalog -domain ./billing -json
appkit viz -events -root ./shop -domain ./catalog -domain ./billing -event-policy policy.yaml
```

关键字段：
- `kind`：`schema`（声明事件）、`publish`（源码 `Publish` 调用）、`inbox`（受管消费处理器）、`dynamic`（手工/动态调用，不计入受管处理器）。
- `inboxId`：格式为 `<domain>.<topic>`，与事件 ID 共同完成同事务去重。
- `contractEvidence`：通过宿主 `go.sum` 离线校验模块缓存归档，输出 `verified` / `mismatch` / `unverified`；加上 `-event-policy` 可将必需订阅、固定版本与字段解码方向作为 CI 门禁。

---

## 2. 契约兼容性检查（`contract-check`）

保守比较两个版本契约 YAML 的结构性破坏（不写文件，输出 JSON）：

```sh
appkit contract-check -base old/contract.yaml -candidate new/contract.yaml
appkit contract-check -directions -base old/contract.yaml -candidate new/contract.yaml
```

- 检查 V1 方法/字段/路径/重试语义，以及 V2 调用形态、方向字段、`cursor` 与终态元数据。
- `-directions` 区分服务端升级与客户端升级的双向风险；集成测试可配合 `apptest.CheckRPCMatrix` 验证跨版本矩阵。

对 V1 `internalRPC: service` 方法，可在请求的顶层非必填 `string` 字段显式声明 `omit: empty`。生成客户端在字符串为空时省略该 JSON 成员，非空时仍以原字段名发送字符串。只有缺省和空字符串语义相同的字段才应使用此声明。它不改变响应、解码严格性、必填字段或其他零值。声明需要支持该能力的生成器；不支持的固定版本会拒绝生成。

---

## 3. 受限消费方法（`methods`）

在 `.appkit.yml` 的 `packages` 中显式列出 `methods` 时，生成器从固定契约版本为消费方生成窄接口与适配器，限制业务包只能调用已批准的特定方法，而不是注入整个上游 `Service`。离线证据缺失时拒绝生成；服务端授权仍独立执行。

---

## 4. 可选业务引用（`refs`）

`refs` 包提供跨产品复用的具名业务引用（严格 JSON、版本化资源规范、完整/更新/筛选校验），适用于同一模型在不同产品线需要绑定不同外键集合的场景（例如 PSP 订单绑定 4 个引用，而门店订单无 merchant）。

- 关键边界：`refs` 只负责强类型引用校验与序列化，**不代替**身份认证、权限检查或真实数据存储归属。
- 零数据库可运行示例见 [examples/refsorder](../../examples/refsorder)。
