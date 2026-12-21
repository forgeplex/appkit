# 按目标检查 HTTP 操作和运行依赖

每个目标用与启动相同的模块和选项执行一次 `appkit.InspectOperations`。例如独立域只开放读取，组合宿主另外开放写入，后者需要会话策略和命令确认器。可在宿主测试里分别检查两套配置。

```go
func checkTarget(t *testing.T, modules []appkit.Module, opts ...appkit.Option) {
    t.Helper()
    report, err := appkit.InspectOperations(modules, opts...)
    if err != nil {
        t.Fatal(err)
    }
    if report.HasFailures() {
        t.Fatalf("target %s failed registration checks: %+v", report.Target, report)
    }
}
```

传入的 `appkit.Target` 控制启用哪些模块，默认值为 `all`。若两套配置用了相同的模块选择，保存报告时另记宿主入口名。将 `operations` 中的 `operation` 和 `bound` 同旧版对照，另行断言本目标应开放的集合。移除一条选择可以导致原来的 401 变成 404，未选择本身不会报错。存活探针也无法发现这种变化。

## 判断结果

1. 返回 `error` 说明检查未完成。核对目标、模块、重复或无效的绑定、代理配置以及模块的 `Register`。此时丢弃报告。
2. `operations` 按 `模块名.操作名` 排序，来自宿主传入的绑定和启用模块实际尝试登记的入口。完全未登记、宿主也未声明的操作不可见。操作的 `selection` 为 `selected`、`not_exposed`、`module_excluded` 或 `provider_excluded`，依次表示已选择、宿主未声明、模块未启用、策略提供方未启用。
3. `bound` 表示注册阶段已加入 HTTP 挂载。已挂载仍可能缺少命令确认器。结合 `issues` 判断是否可装配。`policy` 是路由策略，`confirmation` 和 `scope` 来自命令的确认要求。未选命令可保留要求信息，不会要求注入确认器。
4. `dependencies` 来自同一次注册，字段同 [依赖检查](APPLICATIONS.md)。`HasFailures()` 汇总非空的 `issues`、缺失的必需依赖、环和失败的 `RequireRuntime`。确认器失败也计入模块的 `runtimeFailures`，两个数字有重合。可选依赖缺席允许通过。
5. `runtime` 固定为 `not_verified`。在一次性环境再调用 `BuildHandlers` 或 `Start`，验证真实凭证、跨租户拒绝、成功后撤权及重放。两者均可能构造服务并执行迁移。订阅和监听需要用 `Start` 验证。

## 诊断码

| 代码 | 核对内容 |
| --- | --- |
| `operation_unbound` | 已选操作未完成登记。核对操作名、声明、输入映射与权限上限 |
| `operation_duplicate` | 同一操作被重复挂载 |
| `operation_suppressed` | 宿主选择了操作，但 `WithoutHTTP` 抑制了实际挂载。这个额外提示只影响检查结果 |
| `session_missing`、`session_duplicate`、`session_provider_mismatch` | 用户会话策略不存在、重复登记或由其他模块登记 |
| `api_provider_missing` | 指定 API 提供方未同时登记方案包装器和路由策略 |
| `confirmation_missing`、`confirmation_duplicate` | 找不到有效的确认函数，或同一策略与身份绑定有多个确认器 |
| `confirmation_mismatch` | 作用域与身份来源冲突，或同名策略仅有其他身份绑定。API 还需匹配方案和路由策略 |
| `surface_missing` | 已选操作在 `Headless()` 下缺少对应的具名操作监听面。即使没有声明任何监听面，检查也会报告不可达的选择 |
| `security_invalid`、`surface_invalid` | 检查目标的安全模式和监听面声明 |
| `permission_missing`、`consumer_invalid`、`migration_invalid` | 检查权限声明、订阅端和迁移配置。此处按启动所需条件检查订阅端 |
| `route_invalid` | 在前述检查无具体问题时，启动流程的路由预检仍失败。检查模式、监听面、认证声明和路由冲突 |

目标级问题不含 `operation`。修复后再次运行以发现被前置错误挡住的检查。常规启动仍按原顺序处理错误。

检查使用独立注册表。框架只执行声明，不解析实例、不运行迁移、Setup、探针、认证包装器、确认函数或业务处理器，也不订阅和监听。模块自身的 `Register` 必须遵守只声明资源的约定。手写模块使用 `reg.InspectingDependencies()` 跳过对宿主共享对象的修改，保留所有声明。有状态的旧模块请用独立副本。底层错误文本不会写入报告，目标、模块、绑定、策略和作用域名称会原样出现，须使用不含敏感信息的标识。
