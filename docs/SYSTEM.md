# 程序、入口和服务

一个 System 在根目录维护一份 `.appkit.yml`。`applications` 中的每个键都是一个可独立启动的程序。HTTP 入口引用已有服务包，程序可以同时运行后台任务。监听地址和启动时启用的子集由运行配置决定。

## 一份服务声明，多处使用

```yaml
version: 2
kind: system
system: shop
module: example.org/shop
applications:
  shop:
    http:
      default:
        services: [internal/receipts]
      office:
        services: [internal/receipts, {service: internal/reports, module: reporting}]
    tasks: [orders.Reconcile]
  shop-gateway:
    http:
      default:
        services: [internal/receipts]
    tasks: []
  shop-worker:
    tasks: [orders.Reconcile, orders.invoice.created.v1]
adapters:
  transport: [internal/receipts, internal/reports]
```

- `adapters.transport` 划定允许实现 HTTP 的 Go 目录。`services` 只引用包路径。每个包的路由只在一份 `http/*.appkit` 声明。目录末段通常是模块名，若不同则写出 `module`。同一程序内复用服务时，所属模块相同。仅用 `@expose` 引用域协议的包省略 `module`。
- `default` 是现有默认监听入口。在运行时以空字符串表示。其余键对应同名的 `appkit.Surface`。例如 `office` 必须有独立的监听配置。入口名称不会自动创建端口，端口号不进入清单。
- 本地服务在所属模块的 Setup 之后通过现有 Registry 构造。相同服务只调用一次 `NewHandler`，相同的 `when` 条件只求值一次。各入口独立绑定路由与准入链。先按模块顺序，再按该模块在本入口的服务顺序，最后按文件内声明顺序注册本地方法。应用不能再手写挂载函数。
- 公开或签名的域协议由原模块实现，`@expose` 保留原始路径与访问规则。引用相同协议时，多个入口共享处理器。协议声明与本地方法都不允许覆盖域的访问策略。选择性发布带用户权限的操作沿用 `exposure`。自定义该类操作的 HTTP 输入时用 `http.default.contract` 和 `session`。
- 必须在实际启用的模块中提供权限、身份验证、依赖及回调。沿用模块过滤和 `WithoutHTTP` 的限制。声明替代不了运行时的凭证和授权。

## 按配置启用子集

用现有运行配置生成一次 `appkit.SelectHTTP`，在 `bootstrap.Options.AppOptions` 或嵌入式程序的生成入口中传入。下面的函数只做运行配置到既有选项的转换，不组装 Handler。配置读取方应拒绝未知角色和缺少必填项，避免错误配置变为启用全部入口。

```go
func selected(public, office bool) appkit.Option {
    var entries []appkit.HTTPSelection
    if public {
        entries = append(entries, appkit.HTTPSelection{Entry: ""})
    }
    if office {
        entries = append(entries, appkit.HTTPSelection{
            Entry: "office", Services: []string{"internal/receipts"},
        })
    }
    return appkit.SelectHTTP(entries...)
}
```

这里 `office` 仅开放收据，报表未选中。可分别启用两个入口，也可同时启用。若要在该入口上使用全部已启用模块的服务，省略 `Services`。明确指定服务时，空列表、重复项、未知入口、未知服务、所属模块未启用都会报错。多次传入 `SelectHTTP` 同样报错。

省略整个选项时使用清单声明的各个入口。`SelectHTTP()` 关闭清单中的服务选择。已被显式筛选的域即使没有选中任何协议也不会恢复隐式路由。此选项不改变其他域的默认路由、已授权操作和监听配置。具名入口仍按原有规则启动。没有挂载路由时，只有显式设置了 `SurfaceAlwaysServe`、`SurfaceFallback` 或启用 pprof 才启动该入口的监听。仅有探针不会启动具名入口。

`exposurePresets` 继续支持已有的操作授权预设。预设引用子程序的服务及操作授权，实际程序仍负责提供模块、守卫、观测和任务。子程序不能扩大操作范围、改变访问策略或通过主程序丢掉必需的守卫。不要为每个开关组合创建一个程序。

## 只运行后台任务

`tasks` 中的引用按第一个点拆为模块名和任务名。用 `Registry.Worker` 的名字、`NamedConsumer` 的消费组名，或 `Consumer` 的完整主题，例如 `orders.invoice.created.v1` 对应模块 `orders` 的主题 `invoice.created.v1`。只引用现有注册，任务实现和消费协议仍归模块。

| 声明 | 启动行为 |
| --- | --- |
| 省略 `tasks` | 保留已选模块原有的 Worker 和消费者 |
| `tasks: []` | 不启动上述 Worker 和消费者 |
| `tasks: [orders.Reconcile]` | 只启动这一项。未启用模块、找不到任务、名称不唯一都会使启动失败 |

应用只声明任务即可省去业务 HTTP 服务。任务选择不删除生命周期回调，也不改变框架投递、域的隐式入口或监听配置。只需探针时保留原有监听，并对不提供 HTTP 的模块使用 `WithoutHTTP`。完全不需要默认监听时在运行配置中显式使用 `Headless`，同时停用依赖该监听的路由和 pprof。上线前核对编排系统的健康检查。

## 从旧声明升级

这是 System 清单及生成绑定的不兼容变更。框架、生成器和项目里生成的 Go 文件要在同一次升级中匹配。旧版项目先用原版本保存检查结果和真实请求基线。新的检查工具只给出位置与修正提示，不自动重写清单、Go 源码或 DSL。

| 原声明 | 修改方法 |
| --- | --- |
| `targets` 中的 `name` | 作为 `applications` 的键，保留原程序名与模式。省略模式默认为 `postgres` |
| `handlers` 的 `adapter`、`surface`、`module` | 在程序的 `http.<入口>.services` 引用服务。原先空的入口写成 `default`。模块名不同则显式填写 |
| `http: ops` | `http: {default: {contract: ops}}`，保留原有 `session` 与授权上限 |
| `tasks: true` | `commandFlags: true`，保留一次性命令的参数注册。后台任务使用上面的列表 |
| `@server` 中的 `middleware` 字段 | 在 `@server(...)` 与 `service` 之间声明 `@middleware(...)`，操作级声明仍在方法前 |
| 程序 YAML 中的 `middleware` 名单 | 把业务检查移到对应的分组或操作，保留顺序。路由匹配前就必须执行的入口保护使用 [requestGuard](APPLICATIONS.md#区分入口保护与业务中间件)，包括原来受保护的未匹配路径 |
| 测试手工调用生成的注册函数 | 优先通过同一程序的生成绑定启动。自备依赖时保留生成后的 `Modules` 和 `AppOptions`，只取前者将缺失入口声明 |

执行 `appkit gen app` 和 `appkit gen app -check`。核对边界摘要、[只读盘点](MIGRATION_INSPECTION.md)和 [OpenAPI](HTTP_RESPONSES.md)。输出中的 `target` 代表程序，`surface` 代表入口。按原角色逐个比对 `Routes()`、`SurfaceRoutes(name)`、真实请求、拒绝原因和探针，另测同时启用和只启用部分服务。
