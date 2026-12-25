# 运维、启动预检、诊断与数据保留手册

本页整合操作启动预检（`InspectOperations`）、Outbox Relay / Job 诊断、故障恢复、迁移盘点与数据保留策略（Retention）。

---

## 1. 按目标检查 HTTP 操作与运行依赖（`InspectOperations`）

测试中用与启动相同的模块与选项调用 `appkit.InspectOperations(modules, opts...)`，不启动监听、不跑迁移、不构造业务实例即可在注册期发现配置错误：

```go
report, err := appkit.InspectOperations(modules, opts...)
if err != nil {
    t.Fatal(err)
}
if report.HasFailures() {
    t.Fatalf("target %s failed: %+v", report.Target, report)
}
```

### 常见诊断码

| 诊断码 | 排查方向 |
|---|---|
| `operation_unbound` / `operation_duplicate` / `operation_suppressed` | 核对操作名、声明、输入映射、权限上限、重复挂载或 `WithoutHTTP` 抑制 |
| `session_missing` / `session_duplicate` / `session_provider_mismatch` | 用户会话策略未注册、重复注册或模块归属不匹配 |
| `api_provider_missing` | 指定 API 提供方未同时注册认证方案包装器与路由策略 |
| `confirmation_missing` / `confirmation_duplicate` / `confirmation_mismatch` | 确认器缺失、重复，或作用域/身份来源/API 策略不匹配 |
| `surface_missing` / `surface_invalid` / `security_invalid` | `Headless()` 下缺少具名操作监听面，或监听面/安全模式无效 |
| `permission_missing` / `consumer_invalid` / `migration_invalid` / `route_invalid` | 权限声明、订阅端、迁移配置或路由模式冲突 |

---

## 2. Outbox Relay、Job 诊断与故障恢复

- **Outbox Relay**：短事务领取一批事件并逐条 `Bus.Publish`；遇错立即停止本批，先标记已发送行、写入失败行，再释放未尝试行。关注指标 `appkit.outbox.pending` 与 `appkit.outbox.oldest_pending.age`。
- **死信查看、重试与最终处置**：

```sh
appkit outbox -schema "$DOMAIN"                                    # 列出死信
appkit outbox -schema "$DOMAIN" "$RETRY_EVENT"                     # 确认安全后重投
appkit outbox -schema "$DOMAIN" -dispose -reason "$CHANGE" "$ID"   # 终态处置（需已批准保留策略）
```

- **周期任务（`job.Every`）**：使用 Postgres 会话级 advisory lock 避免多副本重跑；抢锁结果不明或释放失败时丢弃连接。关注 `appkit.job.run.duration`，业务仍须保证幂等。
- **故障恢复原则**：出站调用遇 `apperr.CallInterrupted`（取消/超时/EOF/网络错误）表示结果未知，禁止盲目重试，须通过幂等键、查询接口或对账确认最终状态。

---

## 3. 迁移盘点（`viz`）

升级或拆分宿主前，用只读盘点核对域与宿主的声明、选用和未核验入口：

```sh
appkit viz -root . -lint -category declaration -strict
```

重点检查 `mountCandidates`（源码手写路由候选）、未关联的 `@protocol` 与生成漂移（`appkit gen app -check`）。

---

## 4. 数据保留与归档（Retention）

- 租户域首次启用 `retention` 需分两次部署：先升级到支持保留表的版本并验证启动，再开启声明并应用追加迁移。
- 运维连接通过环境变量 `APPKIT_RETENTION_URL` 注入，避免出现在命令行参数与日志中。
- 默认初始状态为 `paused`；预览、批准生效、暂停与只读恢复命令如下：

```sh
appkit retention preview
appkit retention resume -digest "$REVIEWED_DIGEST" -reason "$CHANGE_RECORD"
appkit retention pause -reason "$HOLD_RECORD"
umask 077 && appkit retention restore -kind dead_letter -id "$FINAL_EVENT" > dead-letter.json
appkit retention restore -kind audit -id "$AUDIT_ID" > audit-copy.json
```

关注指标 `appkit.retention.operations`；超时或异常时先 `pause` 检查执行计划、索引与数据库角色权限（调度角色仅允许 `retention_control` SELECT/`next_at` UPDATE 与 `retention_log` SELECT/INSERT，严禁 DELETE/TRUNCATE）。
