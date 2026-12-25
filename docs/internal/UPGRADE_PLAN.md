# 跨仓升级顺序和契约包差异

在固定提交的检出目录里运行。`-root` 指向一个 Go 模块根，`-domain` 可以重复传入其他根。单独检查一个域时，直接把该域作为 `-root`。在可信步骤中预先准备各消费方锁定的模块归档。

```sh
APPKIT_CONTRACT_CACHE=/opt/review/modcache \
  appkit viz -upgrade -root ./shop -domain ./catalog -domain ./billing -json
```

命令读取各根的 `go.mod`、`go.sum`、已有的 `.appkit.yml` 和直属 `contract/` 模块。逐仓获取工作区读锁，不扫描相邻仓库，不执行 Go 命令或项目代码，不联网，不修改文件或创建标签。读锁不覆盖跨仓的同时编辑。各根使用不同模块名，嵌套契约的模块名应为根名加 `/contract`，传入其所属项目的根目录。

若仓库没有父 `go.mod`，或共享契约在独立的 `go/` 里，用可重复的 `-contract-root DIR` 显式传入契约模块目录。命令会对它执行相同的包比较。只传 `-contract-root` 时不加入当前目录。已有父项目的直属契约随项目一起传入，重复输入同一模块会失败。共享契约若按普通模块传入则仅参与排序，清单引用它的边仍标记 `shared_contract_unverified`。

## 复核同一批模块的升级前后差异

使用同一版 CLI 对升级前后两个检出目录分别运行。在受保护的作业里固定旧提交、根目录清单和缓存，将第一次生成的 JSON 存在候选仓外。审阅后把该文件作为 `-baseline`。基线文件最多 16 MiB。命令会核对结构和重复项，文件的来源与初始范围仍由调用方保证。

```sh
export APPKIT_CONTRACT_CACHE=/opt/review/modcache
appkit viz -upgrade -root ./before/shop -domain ./before/catalog \
  -contract-root ./before/shared/go -target v0.25.5 -json > before.json
appkit viz -upgrade -root ./after/shop -domain ./after/catalog \
  -contract-root ./after/shared/go -target v0.25.6 -json \
  -baseline before.json -strict-new > after.json
```

- `modules[].pins` 按完整模块路径列出已声明的 AppKit 根、`cache/redis` 和 `lint` 版本，含间接依赖。`appkit_require` 保留根模块版本。`-target` 接受正式版本 `vX.Y.Z`，只核对实际声明的项。没有声明任何一项记为 `target_missing`，版本不同记为 `target_mismatch`。不要求每个模块引入全部三个依赖。
- `delta.added` 列出新增问题或正文再次变化的包，`existing` 列出存量，`resolved` 列出当前证据支持解除的问题。模块、角色、声明、依赖边、包或核验能力丢失记入 `lost`。同名方法在不同使用方或不同包里分别计数。同名方法再次改签名或只改数据结构时，差异包的 `change_sha256` 仍能识别两个版本的 Go 正文变化。没有使用方或锁定归档不可核验时，契约模块的 `go_sha256` 只能说明候选正文是否变化。旧报告缺少必要摘要时，`missing_baseline_digest` 提醒用同版 CLI 重扫旧提交。
- `-strict-new` 必须配合 `-baseline`，不能与 `-strict` 同用。它在出现新增或丢失项时返回 3。指定 `-target` 后，错版、无声明及存在 `replace` 或 `exclude` 的模块即使在基线里也会返回 3。只有存量问题时可返回 0，完整报告中的 `needs_review` 仍保留为真。存量的 `unverified` 仍需复核，收录基线不会证明兼容。

## 从报告安排工作

1. 核对 `modules` 的模块、角色和声明的 AppKit 版本。`dependencies` 列出输入之间的 require，含间接依赖，以及清单指明的宿主模块和契约引用。`outside_inputs` 表示缺少被引用的根。补入使用方和依赖后重跑。没有提供的外部调用方无法自动发现，`scope` 固定为 `explicit_roots_only`。
2. 按 `waves` 从依赖到使用方复核，同一批可以并行。例子中，若只有域根依赖自己的契约、宿主依赖两个域根，则先复核两个契约，再构建域，最后验证宿主。`blocked` 包含环及仍依赖环的模块。先解决循环并重新检查，不给这部分猜测顺序。顺序只针对已知依赖，协议切换还须依据双向互调结果决定先更新客户端还是服务端。
3. 在每条契约依赖上检查 `require`。只有本地缓存归档的模块名和内容摘要均匹配使用方声明时，才有 `baseline: zip_matches_go_sum` 和 `sum`。`APPKIT_CONTRACT_CACHE` 指向 Go 模块缓存根，未设置时沿用[固定契约检查](../reference/EVENTS_AND_CONTRACTS.md)的缓存选择。归档不可读、摘要不符或有替换时基线未核验。只接受已有可信基线，不用候选仓生成的摘要替代原审批。
4. 按包查看 `packages`。`same` 是参与比较的 Go 文件相同。`ownership_only` 仅有经过路径和摘要验证的生成标记差异。`added`、`removed` 和 `go_changed` 逐包列出源码增删改，另列公开接口直接声明的方法名增删及签名文本变化。`missing_in_candidate` 列出候选缺少的清单包、服务接口或显式消费方法。签名文本会受参数名和导入别名影响，不能代替类型检查。嵌入接口、条件编译或不可解析的源码等标为 `unverified`。测试文件和非 Go 文件不参与比较。
5. 用 [`appkit doctor -modules`](../APPLICATIONS.md) 诊断实际选版，再按目标在独立构建环境核对版本、编译使用方并运行[双向互调](../reference/EVENTS_AND_CONTRACTS.md)和[装配预检](../reference/OPERATIONS.md)。报告中的 `require` 是模块声明。实际最小版本选择和线上报文均未执行，`mvs`、`wire` 固定为 `not_verified`。按[独立边界流程](../reference/SECURITY.md)审阅新旧提交，保留原版本、校验和及匹配的生成物，回退时一起恢复并重新验证。

默认输出缩进 JSON，`-json` 输出紧凑 JSON。`-strict` 在 `needs_review` 为真时输出同一报告并返回 3，覆盖包增删改、无法核验的包、缺失引用、模块问题及阻塞。完整报告仍需核对范围。缺少有效根、重复模块、符号链接等读取错误直接失败。
