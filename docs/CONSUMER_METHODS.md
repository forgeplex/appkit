# 限定消费方可调用的方法

在受管应用的 `.appkit.yml` 中，给需要缩小依赖的服务实例填写 `methods`。
例如订单域只查询库存，主实例需要查单条和查列表，西区副本只查单条。

```yaml
version: 2
kind: domain
domain: order
module: github.com/forgeplex/domain-order
packages:
  - path: github.com/forgeplex/domain-stock/contract/api
    consumes:
      - type: Service
        field: Stock
        methods: [Fetch, Lookup]
      - type: Service
        field: WestStock
        name: west
        optional: true
        methods: [Fetch]
```

示例假定已发布的库存契约在 `api.Service` 上提供这两个方法。包路径、
服务类型、实例和导出字段沿用[受管应用](APPLICATIONS.md)的唯一性规则。
方法名区分大小写，顺序无关。省略 `methods` 保留整服务依赖。
显式空列表、空值、重复、非本服务的方法及有歧义的声明都会报错。
仅支持 `Service` 和 `ServiceV2` 上的一元方法，首参为
`context.Context`，末返回值为 `error`，可以分别带一个同包导出请求和
响应 DTO。流式方法和嵌入接口不受支持。

请求与响应必须是同包具名的非泛型数据结构体。选择的方法不能通过返回
服务接口、类型别名、回调或在嵌套字段中携带服务而再次提供完整依赖。
核对会追踪结构体字段，支持基础数据、数组、切片、映射、指针、嵌套
结构体、`time.Time` 和 `refs.Values`。匿名嵌入、递归和其他外包类型
缺少可核验的数据结构依据。服务接口或所需 DTO 依赖构建标签、
操作系统、处理器架构或 cgo 时，检查会报告未核验。

## 固定版本与生成

应用根模块的 `go.mod` 需要明确列出契约模块的版本。保留对应模块内容的
`go.sum` 记录，只有 `/go.mod` 摘要无法确认方法签名。例如应用依赖
`github.com/forgeplex/domain-stock/contract v1.0.0` 时，在自己的开发环境
确认版本和来源后，按以下步骤准备缓存并检查生成物。

```sh
export GOWORK=off
go mod download github.com/forgeplex/domain-stock/contract@v1.0.0
export APPKIT_CONTRACT_CACHE="$(go env GOMODCACHE)"
appkit gen app
appkit gen app -check
appkit check
go test ./...
```

生成器从固定版本的 Go 模块 zip 读取契约包，核对模块名和完整的
`h1:` 摘要，静态解析该包的接口。模块缓存路径按 `APPKIT_CONTRACT_CACHE`、
`GOMODCACHE`、首个 `GOPATH` 下的 `pkg/mod`、`$HOME/go/pkg/mod`
依次取首个已配置值，必须是绝对路径。归档和解压总量各限 64 MiB。
契约模块存在替换、排除了指定版本、缺少归档或校验失败时，生成和检查
均报告“未核验”并停止。已核验的契约中缺少某个方法时，错误列出声明
位置、服务、方法和版本。两种情况都不会补回全服务。这里核验的是根模块
声明的契约版本，完整依赖图和实际编译仍由普通构建验证。

## 业务代码实际得到什么

- 独立域和组合应用的 `Dependencies.Stock` 使用生成的 `StockConsumer`
  接口，`WestStockConsumer` 只有 `Fetch`。调用 `s.deps.WestStock.Lookup`
  会编译失败。可选实例缺席时先判断依赖是否为 `nil`，构造失败仍会中止。
- 使用协议适配器的域继续通过装配层的 `resolveStock` 取得
  `domain.StockConsumer`。有运行选项的数据库域可将默认实例的声明换成
  `{type: Service, field: Stock, nameFrom: Region, methods: [Fetch]}`。
  `Region` 为空时按默认实例解析，设置名称后精确匹配，即使可选也不回退。
- 生成的装配层先从注册表解析原契约，再把选中方法绑定到私有适配器。
  未选方法不会随原实现传给业务层。本地和远程继续经过既有契约边界，
  保留事务守卫、上下文隔离、超时和错误规范化。
- 这项限制约束受管依赖的编译期方法集合。它不授予 RPC 暴露范围、
  调用方身份、对象访问权或其他运行时权限。提供方的 `internalRPC`
  与对象授权分别生效。

## 升级与独立复核

受保护任务应预先提供基线和候选所需的、已独立核准的模块归档，
缓存由受信环境维护，置于两份检出目录之外。受保护任务不运行上述开发
命令，不执行候选 Go 代码，不根据候选声明联网下载依赖。按
[边界核对流程](BOUNDARY.md)传入两份完整检出并使用同一个固定工具。
任何一侧缺少必要证据时没有可批准的摘要。

| 变更 | 核对结果 |
| --- | --- |
| 仅重排列表 | 方法集合和生成结果不变 |
| 契约新增未选择的方法 | 固定版本与摘要变化，受限接口不扩大 |
| 已选方法更名或删除 | 原声明定位到缺失的方法，修订后重新生成 |
| 已选方法改变请求或响应类型 | 重新生成后报告新旧签名和声明位置。DTO 内部字段兼容性仍由契约检查负责 |
| 新增、移除消费或方法，修改实例、可选性 | 分别展示绑定和范围变化，按差异复核 |
| 删除 `methods` | 明确报告扩大至全服务 |

回退时一起恢复清单、模块版本、校验和及匹配的生成物，重新执行检查。
旧工具无法读取新字段，先恢复兼容声明再切换工具版本。
