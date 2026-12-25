# Agent 工具链：Plan/Apply、命名实例与安全升级

本页定义 AI Agent 在业务仓库执行受控文件变更、模块复用与版本升级的精确协议。

## 1. 两阶段变更：`plan` → 审查 → `apply`

涉及批量生成、规则同步或临时库迁移推导时，优先使用 `plan`（只读输出 JSON 变更计划，绑定输入与输出快照）再 `apply`（在协作锁内校验漂移后落盘）：

```sh
appkit plan app -out /tmp/app.plan.json
appkit plan sync -out /tmp/sync.plan.json
appkit plan contract -out /tmp/contract.plan.json
appkit plan schema -allow-temp-db -out /tmp/schema.plan.json
appkit apply -plan /tmp/app.plan.json
```

关键保证与边界：
- **防覆盖漂移**：`plan` 记录输入文件及目标输出文件摘要；若在 `plan` 到 `apply` 之间文件被修改，`apply` 直接拒绝，不会用旧计划覆盖手写改动。
- **故障恢复与幂等重放**：`apply` 使用同文件系统暂存 + 备份 + 持久日志，中途崩溃可回滚或用同一计划文件安全重放。
- **Schema 计划隔离**：`plan schema -allow-temp-db` 在临时库执行迁移并绑定迁移目录快照；`apply` 阶段完全离线，不再连接数据库。
- **非安全沙箱**：协作锁不约束外部编辑器，且 `plan schema` 执行的是可信迁移 SQL，不得对不可信来源执行。

## 2. 命名实例与多实现扩展

当一个 System 需要挂载同一契约的多个实例或扩展集合时：
- **精确命名绑定**：使用 `ProvideContractNamed` / `ResolveNamed`，按 `(Go 类型, 实例名)` 精确匹配，**绝不**静默回退到无名绑定；缺失、重复与循环依赖在启动预检阶段 fail-fast。
- **扩展集合**：多实现贡献使用 `Contribute` / `ResolveContributions`，与普通 binding 命名空间隔离，按注册模块稳定排序。
- **注意**：实例名仅用于装配区分，不提供租户隔离或权限边界。

## 3. 升级已发布的 AppKit

在受管仓库升级 AppKit 版本时，遵循固定顺序：

```sh
go get github.com/forgeplex/appkit@vX.Y.Z
go mod tidy
appkit plan sync -out /tmp/sync.plan.json
appkit apply -plan /tmp/sync.plan.json
appkit plan app -out /tmp/app.plan.json
appkit apply -plan /tmp/app.plan.json
appkit check
```

规则：
- 必须使用与 `go.mod` 同版本的已发布 `appkit` CLI（`go install github.com/forgeplex/appkit/cmd/appkit@vX.Y.Z`），禁止用本地未打标 `(devel)` 二进制执行 `appkit sync`，否则会写出非法 CI workflow 引用触发 `AK013`。
- 升级后如产生 `internal/boundary` 差异（如新增权限/公开路由），不得自动放宽基线，须交由独立维护者审批。
- 排查本地模块来源与 `go.work` 替换可用 `appkit doctor -modules`。
