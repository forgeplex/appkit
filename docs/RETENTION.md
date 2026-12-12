# v2 PostgreSQL 数据保留运行手册

[ADR-0010](adr/0010-retention.md)给出各类数据的时间依据、分区约束和迁移方案。默认全部保留。使用前先确认业务唯一性、最大重投和灾备窗口、允许复用 HTTP 键的时间、归档及暂停要求。条件不明时保持对应天数为零。

## 接入

仅在拥有表的 PostgreSQL 域的 `.appkit.yml` 中声明一次。以下是示例，实际窗口需由使用方确认。

```yaml
retention:
  outboxDays: 14
  inboxDays: 90
  completedDays: 30
  auditDays: 0
  batch: 100
```

天数取 0 至 36500，零表示保留。每类每分钟最多一批，默认 100 行，最大 500。没有声明的域保持原有装配。声明后运行 `make gen` 和 `make verify`。第一次生成追加编号迁移，已有的基础设施表须来自框架迁移，缺失列先用追加迁移补齐。后续修改窗口或移除声明不会重写已应用文件。旧宿主先核对投递即删、脚本、定时任务和归档目的地，切换前停用重叠逻辑。禁止历史版本和新版本分别启用相反的投递策略。

**租户域先分两次部署。** 第一次只升级到能识别保留表的框架版本（v0.21.0 起），不声明 `retention`。用真实应用角色验证启动，保存这份可回退的应用。所有同库实例升级后，第二次才加入声明并应用追加迁移。先在隔离库验证这两份应用都能在迁移后启动。v0.20.0 的租户校验会拒绝 `retention_control` 和 `retention_log`，暂停清理也无法直接降回该版本。不要删表、手加豁免或跳过隔离检查。

以独立所有者应用迁移。应用池至少两条连接。按实际启用类别在现有权限声明中配置必要的读写权限，并使用 `appkit db-access verify` 核对。

- 调度角色对控制表 `retention_control` 仅需 SELECT 和 `next_at` 列 UPDATE。启用的源表要有 SELECT、DELETE 和行锁所需的至少一列 UPDATE。归档需要只追加表 `retention_log` 的 SELECT 和 INSERT。禁止授予调度角色归档所有权或更改、删除、清空及创建触发器的权限。
- 运维角色可预览相关源表并读取控制表。批准、暂停需要锁定和修改控制表及写入处置记录。最终处置另需锁定、读取和删除死信、写入并回读处置记录。使用实际运维登录，记录取数据库 `session_user`。运维命令仅从 `APPKIT_RETENTION_URL` 读取连接。由运行环境注入，避免在参数和日志中显示连接。
- 只追加归档在同一数据库内，不承担异地备份或独立不可变介质的职责。归档存放原始内容，权限和备份保护须覆盖这些数据。未满足要求时保持 `auditDays: 0`。

## 演练、报警、暂停与恢复

在域根目录执行。初始暂停。预览按每类上限计数，只读，不返回业务内容。`keep` 表示无限保留，`paused` 表示未批准，`different-policy` 表示数据库内有另一份生效摘要。旧副本仍可能执行旧规则，修改配置前先暂停，再部署新版本。

```sh
appkit retention preview
appkit retention resume -digest "$REVIEWED_DIGEST" -reason "$CHANGE_RECORD"
appkit retention preview
appkit retention pause -reason "$HOLD_RECORD"
appkit retention preview
```

`REVIEWED_DIGEST` 取自目标域审核过的预览。使用变更单号或保留依据填写原因，不能包含个人资料或凭据。暂停与批次串行，超时或错误时应重试并复查状态。再次批准不会重置限速。每批锁等待上限 250 毫秒，单条 SQL 上限 3 秒，每类整个批次 5 秒。超时先暂停、检查执行计划和索引，再评估限速及维护窗口。取消、并发持锁或进程退出后从剩余记录重试。分区表按行处理。

- `appkit.outbox.pending` 和 `appkit.outbox.oldest_pending.age` 一起升高时，先查 Relay、下游确认和未解决死信。清理永远不会自动处理这些记录。
- 观察 `appkit.job.run.duration` 的任务结果，结合 `appkit.retention.operations` 按固定类别、行动、结果查看成功归档和移除的行数、失败批次及回读结果。失败或积压持续增长时暂停，检查只追加约束、权限、控制状态、数据差异与实际恢复结果。指标需配置采集端，短命 CLI 的结果另存执行回执。
- 一次性数据库验收可执行 `bash scripts/test-db-local.sh go test -race -count=1 -v ./internal/retention ./internal/cli ./outbox`。包含普通表、双分区与双连接池、投递中断、重复、归档异常及回读演练。计时包括抢锁和提交，仅作为本机批次锁持有时间的上界。

先用已有只读列表定位事件。确认原因修复且重投安全时使用既有重试入口。列表和重试沿用 `TEST_DATABASE_URL` 或原有显式连接设置。以下两种处置分别对应不同终态，最终处置仅用于明确不再重试的单条死信，须有生效的批准且未暂停。

```sh
appkit outbox -schema "$DOMAIN"
appkit outbox -schema "$DOMAIN" "$RETRY_EVENT"
appkit outbox -schema "$DOMAIN" -dispose -reason "$CHANGE_RECORD" "$FINAL_EVENT"
```

只读恢复按记录引用回读并验证摘要。审计和死信还要按源表类型复原校验。把回读内容保存在受控位置，禁止输出到公开流水线或自动重发。

```sh
umask 077
appkit retention restore -kind dead_letter -id "$FINAL_EVENT" > dead-letter.json
appkit retention restore -kind audit -id "$AUDIT_ID" > audit-copy.json
```

核对时间、操作者、依据与原内容。在隔离库验证恢复后，重新预览、批准，再核对 `active` 和下个周期结果。保留要求未解除时继续暂停。回退前先暂停并复查状态，使用上面验证过的应用版本，保留历史迁移、审批和已归档数据。应用回退不会恢复已删除的去重记录，必要时从备份隔离恢复并按业务唯一键核对效果。
