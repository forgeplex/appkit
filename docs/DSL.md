# .appkit 声明与操作级准入

`appkit new domain merchant` 会创建 `contract/merchant.appkit`。新项目把业务能力写在 `contract/*.appkit`，把每个入口如何调用这些能力写在 `http/*.appkit`。两类文件都用 `syntax = "v1"` 开头。生成、格式化、检查、解释和导出共享解析器与操作模型。项目清单 `.appkit.yml` 继续使用 YAML，负责选择目标、依赖、会话提供方和权限上限。

## 从旧 .appkit 迁移

这是源文件语法的不兼容变更。先在干净分支用新工具分别预览域仓和宿主仓。

```sh
appkit gen app -dir . -migrate-syntax
```

检查 JSON 的 `Changes`，将本次 `Digest` 的完整值填入下列命令。`AlreadyApplied` 为 true 时跳过写入。无需改扩展名或维护新旧两份声明。

```sh
appkit gen app -dir . -migrate-syntax -apply 'sha256:...'
appkit gen app -fmt -check
appkit gen app
appkit gen app -check
make verify
```

- 迁移器只转换原来以 YAML 编写的 `.appkit` 文件。它保留注释文本并集中放到文件头。新语法文件原样保留。转换后重新解析，逐个比较类型、操作、权限、事件、错误和路由，再对整个项目做引用校验。若输入已变，重新预览。未知字段、锚点、空值、多个文档或不能无损表示的内容会中止计划。
- `-fmt` 统一空白、声明顺序和注释位置。`-inspect-migration` 对比时可读取旧基线。常规生成拒绝旧语法。`contract/contract.yaml`、项目清单、数据库声明和 Go 源码不在语法转换范围。已有独立 YAML 契约的项目按[领域与宿主迁移流程](APPLICATIONS.md)评估操作和 SDK 差异。禁止同时维护两份操作源。
- 验收时对照调用方、授权范围和生成物。回退时一起恢复本次变更前的源文件、生成物和工具版本。不移动标签，不改 SQL。旧版基线无法由新工具读取时，按[首次接入与破坏性升级](BOUNDARY.md#首次接入与破坏性升级)独立复核。单独提交准入策略的变化，便于审查。

## 一个操作，两处职责

领域定义谁有资格调用、操作做什么、是否要求逐笔确认。下例节选自[完整领域](../internal/gen/testdata/roles/contract/merchant.appkit)。

```text
syntax = "v1"

domain merchant

permission fee_update "修改商户费率"

type UpdateFeeReq {
    id uuid
    merchant_rate decimal(precision=6, scale=4)
}

type FeeUpdateReceipt {
    id uuid
}

@permission(fee_update)
@confirmation(update_fee)
command UpdateMerchantFee(UpdateFeeReq) returns (FeeUpdateReceipt) on "merchants" patch
```

读取用 `query`，写入用 `command`。动作沿用已有操作定义。字符串使用双引号，可写 `//` 和 `/* */` 注释。字段默认必填，例有 `string(optional, max_length=64)`、`string(enum=["open", "closed"])`、`list<uuid>(max_items=20)` 和 `object { id uuid }`。`@inbox("topic")`、`@awaitJob("name")` 沿用既有执行器约束。事件写作 `event Updated "merchant.updated" { id "string" required }`，错误写作 `error INVALID_RATE 400 "费率无效"`。

宿主在一个 `@handler` 前用一次 `@middleware` 选择有序检查。下面只给修改费率加两步检查，其他操作沿用各自的策略。

```text
syntax = "v1"

@server(auth: "opsSession")
service user {
    @middleware(CheckSession, CheckLimit)
    @handler merchant.UpdateMerchantFee
    patch "/v1/merchants/{id}/fee" {
        id = path.id
        merchant_rate = body.merchant_rate
    }
}
```

1. 目标通过 `http: ops` 选中 `http/ops.appkit`，配好 `session`。运行 `appkit gen app`。在 PostgreSQL 宿主的 `options(f entry.Flags, checks *targetMiddleware)` 内给 `checks.CheckSession` 和 `checks.CheckLimit` 赋值，使用[同一套 Admission 回调](APPLICATIONS.md)。嵌入式目标通过生成的 `newHTTPApp` 传入同一类型。缺少回调会阻止服务正常启动。
2. 所有操作都需要的检查放在目标级 `middleware`。同名检查可以在不同操作间共用，重复声明在同一操作或同时声明在目标和操作上都会被拒绝。禁止在回调中另建路由表或手写第二条绑定链。
3. 请求先经过目标检查、路由权限和会话检查，再按顺序执行操作检查。失败后立即停止，清理函数逆序执行。此时请求体尚未经过领域校验，`ReadBody` 只提供有限副本。逐笔确认仍交给 `@confirmation`，对象授权、幂等和事务复核仍由原执行器负责。操作中间件只覆盖该 HTTP 绑定。非 HTTP 入口所需的业务约束应由领域实现。
4. 用 `appkit viz -root . -domain ../merchant -explain merchant.UpdateMerchantFee -json` 核对各目标的绑定和操作检查顺序。框架只识别回调名称与类型。身份提供方、宿主和领域各自负责身份凭证、准入判断和业务规则。
