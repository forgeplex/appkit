# Agent 工作流：命名实例与 AppKit 安全升级

本页定义 AI Agent 在业务仓库执行模块复用与 AppKit 版本升级的标准流程。

## 1. 命名实例与多实现扩展

当一个 System 需要挂载同一契约的多个实例或扩展集合时：
- **精确命名绑定**：使用 `ProvideContractNamed` / `ResolveNamed`，按 `(Go 类型, 实例名)` 精确匹配，**绝不**静默回退到无名绑定；缺失、重复与循环依赖在启动预检阶段 fail-fast。
- **扩展集合**：多实现贡献使用 `Contribute` / `ResolveContributions`，与普通 binding 命名空间隔离，按注册模块稳定排序。
- **注意**：实例名仅用于装配区分，不提供租户隔离或权限边界。

## 2. 升级已发布的 AppKit

在受管仓库升级 AppKit 版本时，在独立分支/worktree 中遵循固定顺序：

```sh
go get github.com/forgeplex/appkit@vX.Y.Z
go mod tidy
appkit sync
appkit gen app
appkit check
make verify
```

规则：
- 必须使用与 `go.mod` 同版本的已发布 `appkit` CLI（`go install github.com/forgeplex/appkit/cmd/appkit@vX.Y.Z`），禁止用本地未打标 `(devel)` 二进制执行 `appkit sync`，否则会写出非法 CI workflow 引用触发 `AK013`。
- 升级后如产生 `internal/boundary` 差异（如新增权限/公开路由），不得自动放宽基线，须交由独立维护者审批。
- 排查本地模块来源与 `go.work` 替换可用 `appkit doctor -modules`。
