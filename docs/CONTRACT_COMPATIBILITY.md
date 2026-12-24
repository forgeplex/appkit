# 分方向核对一元 RPC

滚动升级时，旧客户端会调用新服务，新客户端也可能遇到旧服务。先看声明差异，再用准备上线的两套 SDK 和服务验证请求。两种检查都不修改契约。

## 读取静态报告

```sh
appkit contract-check -base old/contract.yaml -candidate new/contract.yaml
appkit contract-check -base old/contract.yaml -candidate new/contract.yaml -directions
```

第一条命令保留原有的声明兼容规则，例如扩大 Service 接口会影响旧实现。第二条命令独立检查两个调用方向，按客户端的方法名查找对应服务。它不会下载模块、加载 SDK 或发起请求。只看第二条命令会漏掉 Go 包改名等源码差异。

在已有请求上增加可选字符串 `locale` 时，第一条命令可以通过。当前生成的客户端连空字符串也会发送，旧服务会拒绝未知字段。第二条命令输出的 `data` 如下。

```json
{
  "runtime": "not_verified",
  "directions": [
    {"client": "base", "server": "candidate", "issues": [], "unverified": []},
    {"client": "candidate", "server": "base", "issues": [
      {"location": "methods.Greet.request.locale", "reason": "unknown_request_field_if_sent"}
    ], "unverified": []}
  ]
}
```

- `issues` 包括系统、版本、方法、路径、权限、内部调用身份、重试承诺、请求或响应结构、字段类型和必填约束的风险。响应按服务到客户端的方向检查。服务省掉客户端声明的可选字段时，客户端可能在 HTTP 200 下读到零值，报告会给出 `response_field_unavailable`。
- 普通 V1 和 V2 声明分别检查，跨版本只报告版本风险。进程内模式、受管 operations、无 RPC 方法、流式和大报文 invocation 不在完整检查范围，见 `unverified`。混合契约仍检查其中能识别的普通一元方法。
- 退出码 0 表示静态范围内未发现风险，3 表示发现风险或有未核验项。参数错误返回 2，快照读取或解析失败返回 1。读取报告时始终核对 `runtime`，静态通过也保留 `not_verified`。旧生成器是否发送显式 `null`、外部鉴权策略和业务语义需要单独验证。

## 验证实际组合

在隔离测试模块里使用 [apptest.CheckRPCMatrix](../apptest/rpc_matrix.go)。[可执行样例](../internal/acceptance/testdata/rpc_matrix_test.go.tmpl) 展示了两套生成客户端、Handler、临时服务凭证和完整期望。每个样例依次运行旧对旧、旧对新、新对旧、新对新四组本地 TLS 调用。

1. 固定两套构建的模块版本、校验和与生成器版本。在独立 Go 包路径下提供各自的 SDK 和 Handler，避免 Go 的版本选择让两边共用同一个包。核对来源后把短版本标识写入 `RPCVersion.Name`。使用测试身份和合成数据。
2. 在 `Call` 中用传入的上下文、地址和 HTTP 客户端执行一次真实请求，返回客户端解码后的关键业务字段和原始错误。两版返回值应投影为相同的 Go 类型，保留字段层级、空值和存在性差异。
3. 在 `Handler` 中为每个组合新建服务和中间件。进入业务实现时用 `observe` 记录一次解码后的输入快照，包含切片或映射时避免随后修改。授权前置拒绝应为零次调用。
4. 逐对声明 `RPCExpectation`。成功时比较 HTTP 状态、调用次数、参数和解码值。失败时比较状态、应用错误码和调用记录。没有请求或意外重试都会失败。日志仅列组合、状态、错误码和调用次数，避免在版本标识或错误码中写入敏感数据。

测试通过表示观察结果符合期望。预期返回 422 的组合即使测试通过也无法正常互调。

| 实际失败的方向 | 优先验证的升级顺序 |
| --- | --- |
| 新客户端调用旧服务 | 先升级服务，确认旧客户端仍能调用新服务 |
| 旧客户端调用新服务 | 先升级客户端，并验证新客户端可调用旧服务 |
| 两个混合方向均失败 | 协调切换或设计明确的过渡协议，单边回退也需重新验证 |
| 旧对旧或新对新失败 | 先核实版本、测试输入与各自部署条件 |

## 复跑框架样例

```sh
GOWORK=off go test -race -count=1 -v ./internal/acceptance -run '^TestDownstreamRPCMatrix$'
make test-acceptance
```

第一项在隔离模块内用当前生成器构建两份固定声明。七种输入覆盖缺省、空列表、非空列表、新增列表、手工构造的显式 `null` 请求、可选字符串的空值和非空值。测试也检查响应中新增字段在双方客户端下的解码差异。该样例只验证这两份声明和当前生成器，不能代表某个历史 SDK。

第二项还会运行有真实 PostgreSQL 的受管 HTTP 验收。写命令的 `Idempotency-Key`、确认、相同请求重放和撤权后的再次拒绝由 [TestContractDSL](../internal/acceptance/dsl_test.go) 在生成宿主上验证。这些约束取决于宿主配置和持久化，普通一元 RPC 的 `idempotent` 只描述重试承诺。
