# appkit —— AI Agent 操作规程（框架本体仓库）

这是 forgeplex 的 Go 后端框架本体。改动影响全部下游域仓库，规则比业务仓库更严。
- 人类快速阅读：[docs/GUIDE.md](docs/GUIDE.md) · [docs/DESIGN.md](docs/DESIGN.md)
- 业务仓 Agent 规范入口：[docs/agent/INDEX.md](docs/agent/INDEX.md)

## 不可破坏的承诺

1. **公开 API 演进纪律**：appkit 经 MVS 被全部下游共享。0.x 阶段允许在 minor 版本做显式破坏性清理（发版说明须写清迁移路径）；日常新能力优先用加法表达，避免无必要的签名震荡。
2. **根包与 `tx` 零第三方依赖**：`appkit` 根包与 `tx` 不得引入 gin/pgx/otel 等第三方类型，由 `stdlib_only_test.go` 自动守卫。
3. **约束左移**：按 编译器 > 代码生成 > 运行时守卫 > lint/CI > 约定 落点，并在 [DESIGN.md §7](docs/DESIGN.md#7-约束落地对照表诚实分级) 诚实标注强度。
4. **进程内 ≠ 裸调用**：不得削弱 `contract.Call` 四件套（事务守卫 / ctx 防火墙 / 超时 / 错误规范化）。

## 代码布局速查

- **运行时**：根包（Module/Registry/Run）、`contract`（含 `contract/wire`）、`config`、`apperr`、`health`、`telemetry`、`httpserver`、`authn`、`tx`/`pgtx`、`pgmigrate`、`outbox`、`idem`、`money`、`audit`、`refs`、`cache`
- **v2 声明与生成**：`internal/manifest`（解析 `.appkit.yml`）、`internal/gen`（解析 `.appkit` DSL 与契约渲染）、`internal/assembly`（应用生成与归属检查）、`internal/boundary`（独立边界比对）
- **工具链**：`cmd/appkit` + `internal/cli`（薄壳）+ `internal/{scaffold,archcheck,doctor,workspace}`
- **规则与嵌套 module**：
  - `ruleset/`：golangci/arch-lint/CI 模板（**改模板必跑 `make test-rules`**）
  - `lint/`：独立嵌套 module（`go/analysis` 检查器，见 [lint/README.md](lint/README.md)）
  - `cache/redis/`：独立嵌套 module
  - `internal/scaffold/templates/`：脚手架模板（**改模板必跑 `internal/scaffold` 测试**）

## 验证门禁

```sh
make check                                      # fmt + vet + build + test（DB 集成测试默认 skip）
make test-db TEST_DATABASE_URL=postgres://...   # -race 且含 DB 集成测试
make test-lint                                  # 独立嵌套 module：lint/
make test-cache-redis                           # 独立嵌套 module：cache/redis/
make test-rules                                 # 改 ruleset/templates 后必跑（需网络）
make ci TEST_DATABASE_URL=postgres://...        # CI 全量聚合入口
go run ./cmd/appkit new domain t -dir /tmp/t    # 改脚手架后验证生成物可编译且过 check
```

> 基础设施表 DDL 从 `MigrationSQL` 生成，禁止在模板/文档中复制建表定义。`make check` 会自动检查文档中引用的 `make` / `appkit` 命令、DSL/HTTP/System/YAML 范例以及 `lint` 规则引用。

## 发版纪律

版本说明的事实源是 **annotated tag message**，`CHANGELOG.md` 与 GitHub Releases 均为其镜像。`main` 受保护，所有改动必须经 PR + required `ci` 合入：

```sh
make tag VERSION=vX.Y.Z MSG=/tmp/msg                            # 1. 原子创建 vX.Y.Z、lint/vX.Y.Z、cache/redis/vX.Y.Z
git push --atomic origin vX.Y.Z lint/vX.Y.Z cache/redis/vX.Y.Z  # 2. 先推远端 tags
gh release create vX.Y.Z --verify-tag --title vX.Y.Z --notes-file /tmp/msg  # 3. 创建 Release
make changelog && git add CHANGELOG.md                          # 4. 另开 PR 同步 CHANGELOG 镜像
```

- `lint/vX.Y.Z` 与 `cache/redis/vX.Y.Z` 必须与主 tag 锁步指向同一 commit，否则下游按版本号解析会失败。
- 0.x 版本节拍：纯加法/修复/内部重构一律 patch；改默认语义或需升级者必读的节点才升 minor（tag 正文须含「实质变更：」段落）。
