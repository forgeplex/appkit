# appkit —— AI Agent 操作规程（框架仓库）

这是 forgeplex 的 Go 后端框架本体。改这里的代码影响所有下游域仓库，
规则比业务仓库更严。设计原理见 docs/DESIGN.md，使用方视角见 docs/GUIDE.md。

## 不可破坏的承诺

1. **公开 API 演进纪律**：appkit 经 MVS 依赖钻石被全部域仓库共享。0.x 阶段
   在清理旧兼容面时允许通过 minor 版本做显式破坏性清理（CI 的 `apidiff`
   以非阻断报告呈现变更明细，发版说明须写清迁移指引）；日常新能力仍优先
   用「新增」表达，避免无必要的签名震荡。
2. **根包只依赖标准库**：appkit.go/registry.go/app.go/run.go 的 API 面
   不得出现 gin/pgx/otel 等第三方类型（http.Handler、fs.FS、context 级抽象）。
   `tx` 包同样零驱动依赖（pgx 实现在 `pgtx`）。由 `stdlib_only_test.go` 在
   `make check` 中自动守卫。
3. **约束左移**：新增架构规则时按 编译器 > 代码生成 > 运行时守卫 > lint/CI >
   约定 的顺序找落点，并在 docs/DESIGN.md §7 的对照表里诚实标注强度。
4. **进程内 ≠ 裸调用**：contract 边界的四件套（事务守卫/ctx 防火墙/超时/
   错误规范化）保证单体与微服务语义一致，任何改动不得削弱。

## 布局速查

- v2 项目声明由 `internal/manifest` 解析，应用生成与归属检查在 `internal/assembly`，独立边界比对在 `internal/boundary`。日常开发路径见 [受管应用开发](docs/APPLICATIONS.md)。
- 修改受管生成流程时同步验证 `internal/acceptance` 的独立域、组合仓、真实数据库读写与投递。领域规则归消费方。

- 运行时：根包（Module/Registry/Run）、`contract`、`config`、`apperr`、
  `health`、`telemetry`、`httpserver`、`authn`、`tx`/`pgtx`（含租户
  RLS 机制件）、`pgmigrate`、`outbox`、`idem`、`money`、`audit`
- 工具链：`cmd/appkit` + `internal/cli`（薄壳）+ `internal/{scaffold,archcheck,gen,doctor}`
- 规则分发：`ruleset`（golangci/arch-lint/CI 模板，appkit sync 物化到各仓库）
  ——appkit 只生产、自己不消费，golden 测试只锁「模板文本没变」，锁不住
  「规则从写下来那天就是错的」；**改规则模板必跑 `make test-rules`**
- `lint/`：独立嵌套 module（go/analysis analyzer），有自己的 go.mod
- `internal/scaffold/templates/`：生成骨架的模板——**改模板必改
  internal/scaffold 的测试**，且生成物必须自身通过 appkit check 与编译

- 使用分离声明的仓库，先核对域的 `contract/*.appkit`、目标的 `http/*.appkit` 和独立批准的会话权限上限。用 `appkit gen app -fmt -check` 检查格式，按 [操作解释](docs/APPLICATIONS.md#按业务能力拆分契约和-http-入口) 核对各目标和授权责任。不要为解决越权报错扩大上限。

## 规则入口

- 规则及其覆盖边界见 [DESIGN §7](docs/DESIGN.md#7-约束落地对照表诚实分级)，
  检查器清单见 [lint/README.md](lint/README.md#检查器)，无需在这里重复维护。
- 基础设施表 DDL 从 `MigrationSQL` 生成，禁止在模板/文档中复制建表定义。
  `make check` 会检查这类副本及 GUIDE 中受支持的 `make` / `appkit` 命令引用；
  外部依赖和示例的行为仍需要实际验证。
- 生成物（sqlc/golden）禁手改，CI 检查漂移。

## 验证

```sh
make check                      # fmt + vet + build + test（DB 集成测试缺省 skip）
make test-db TEST_DATABASE_URL=postgres://...   # -race 且含 DB 集成测试
make test-lint                  # lint/ 是嵌套 module，不在 ./... 里，必须单独跑
make test-rules                 # 改 ruleset/templates 后：真跑两个检查器验规则（需网络）
make ci TEST_DATABASE_URL=postgres://... # CI 聚合入口：race 全仓测试 + lint + rules，需一次性 DB
go run ./cmd/appkit new domain t -dir /tmp/t   # 改脚手架后：生成物可编译且自过 check
```

完成的定义：上述全绿 + 若动了公开 API，对最新 tag 运行 apidiff。0.x 破坏性 minor 要逐项解释有意移除的接口及替代路径，拒绝计划外差异。

## 发版

版本更新说明的事实源是 **annotated tag message**——正文要写清这一版干了
什么、为什么；CHANGELOG.md 与 GitHub Releases 都是它的镜像。main 已受保护：
实现和文档先通过 PR + required `ci` 合并，不直接推 main 或绕过检查。
从已通过验收的 main 提交建立发版工作分支，再按以下顺序制作三件套：

```sh
make tag VERSION=vX.Y.Z MSG=/tmp/msg     # 1. tag：annotated 主 tag 正文即事实源；
                                         #    lint/vX.Y.Z 与 cache/redis/vX.Y.Z 一并打
                                         #    （两者都是嵌套 module，Go 要各自前缀 tag
                                         #    才能按版本解析——lint 工具与 cache/redis）
make changelog && git add CHANGELOG.md   # 2. 重生成镜像（禁手改），提交到发版分支
# 将 CHANGELOG 镜像通过 PR + required ci 合并到 main，再由发版负责人创建远端 tags。
# tag 指向此前已验收的实现提交，不因后续纯文档镜像提交而移动。
git push --atomic origin vX.Y.Z lint/vX.Y.Z cache/redis/vX.Y.Z # 3. 先推——gh 的 --verify-tag 只认远端 tag
gh release create vX.Y.Z --verify-tag \
  --title vX.Y.Z --notes-file /tmp/msg   # 4. Release 正文 = tag message
```

lint 与 cache/redis 的路标 tag 与主 tag 锁步、指同一 commit（即使对应子
module 该版没动）：域仓库 CI 按 go.mod 钉的 appkit 版本号装 appkit-lint、
require cache/redis，缺这些 tag 就是 unknown revision 或落到 pseudo-version
（后者会被 psp 供应链门禁拒绝）。`make tag` 把三个 tag 绑成一个动作，不允许
单独打主 tag。
GitHub tag ruleset 只允许发版负责人创建；正常发版仅使用该既有权限创建新 tags，
不修改保护配置，不移动或删除历史 tags。发布前再次核对各远端 tag 的目标与
Release 正文，发布后验证主 module、lint module 与 cache/redis module 均能
按版本解析。

版本号走 SemVer，但 0.x 期间号是节拍不是承诺：**minor 留给改默认行为/
语义、或值得每个升级者读一遍说明的节点**（v0.5.0 焊金额边界是例），
纯加法的可选注入口（新 Option 字段、新运维命令）、内部重构与修 bug
一律 patch——每个小注入口都 minor 会让号虚涨，读者看到 minor 该期待
实质节点。`make tag` 对抬升 minor 号的发版强制要求 tag 正文含
「实质变更：」段落，把这条纪律做成机检。apidiff 生成差异报告，破坏性清理必须列出迁移步骤。
