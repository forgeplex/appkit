# 持久任务的判定与观测

从领域存储读取同一条任务的最新快照和修订号。受管宿主拿到 `*job.Work` 后，按项目中该任务的超时、退避和上限构造相同策略。下例对应超时 3 秒、初始退避 1 秒、最多 3 次的声明。

```go
func explain(work *job.Work, now time.Time) job.Decision {
    policy := job.Policy{
        Timeout: 3 * time.Second, Backoff: time.Second, MaxAttempts: 3,
        Save: work.Save, Dispatch: work.Dispatch, Verify: work.Verify,
    }
    return policy.Inspect(work.Execution, now)
}
```

`Inspect` 检查回调是否齐备，不执行回调，不取锁，不写指标，结果不含任务键。判定假定调用上下文仍有效。快照可能已过期，真正的首次派发必须先由 `Save` 成功比较并更新修订号。

## 值班时如何处理

| Action | 判断依据 | 下一步 |
| --- | --- | --- |
| `wait` | 未到 `Due`，原因为 `waiting_dispatch` 或 `waiting_verify` | 等待后台调度。到期时间用 UTC 表示，恰好到期即可推进 |
| `dispatch` | `Ready` 已到期且尚有派发预算 | 由原流程保存 `Checking` 成功后派发一次 |
| `verify` | `Checking` 已到期 | 使用原任务标识查证结果。只有领域明确返回 `SafeToRetry` 且有预算时才能回到 `Ready` |
| `stop` | 已经 `Complete` 或 `Dead` | 读回已提交结果，或检查人工恢复资格 |
| `invalid` | 策略、时间、键、阶段、计数或修订号异常，或预算已耗尽但记录仍处于活跃阶段 | 核对 `Reason`、持久化记录和策略版本。不要根据异常推断外部执行失败 |

例如，一条 `Checking` 记录已派发 3 次，查证 1 次，下一次到期时间为 10:05 UTC。10:04 的判定为 `wait`，原因是 `waiting_verify`。10:05 的判定为 `verify`。即使重启或调整了预算也不能直接重发。若新上限小于已有次数，判定为 `invalid_counts`，需复核调整。

`CanRecover` 独立核对 `Recover` 的入参要求。只有有效策略和具备原键、既往尝试及可用修订号的 `Dead` 记录可以重开。重开会清零查证次数并回到 `Checking`。它保留派发次数，若该值超过调整后的上限，仍需先复核策略。授权、实际修订号和保存结果由宿主确认。为防止版本回绕，认领或重开须预留两次修订，查证须预留一次。遇到修订号无法继续递增的异常记录时先处理存储数据。

## 如何区分外部成功与已保存完成

计数器 `appkit.job.execution` 按每次返回的阶段结果加一。仅有三个标签。来源 `appkit.job.source` 为 `caller`（直接推进，含生成的 `awaitJob` 首发，以及人工恢复）或 `scheduler`（`job.Register` 调度）。其余两个标签如下。

| `appkit.job.stage` | `appkit.outcome` | 证据 |
| --- | --- | --- |
| `decision` | `not_due`、`terminal`、`invalid`、`canceled`、`timeout` | 本轮在调用前停止。取消也可能发生在认领后 |
| `claim` | `checking` 或保存失败分类 | 派发前保存结果。保存失败不会调用派发 |
| `dispatch`、`verify` | `succeeded`、`safe_to_retry`、`permanent_failure`、`unknown`、`canceled`、`timeout` | 领域回调返回时的判定。上下文已失效时按原流程视为未知 |
| `save` | `complete`、`dead`、`ready`、`checking` 或保存失败分类 | 仅当结果保存成功时记录实际目标状态 |
| `recover` | `checking`、`invalid` 或保存失败分类 | 人工重开的保存结果或入参拒绝 |

保存失败分为 `conflict`、`error`、`timeout` 和 `canceled`。只有确定比较修订号失败时，才让 `Save` 返回或包装 `job.ErrRevisionConflict`。框架原样返回错误，不根据错误文本推断冲突。读回新的修订号再判断。存储超时或取消时也应查证是否已经提交。

若出现 `dispatch/succeeded` 和 `save/error`，不能把该次外部成功算作已完成。先读回任务，再按实际阶段查证。单次推进可有多条阶段计数，指标中没有任务键，聚合数据不能关联到某一条任务。进程退出前指标可能来不及上报。旧指标 `appkit.job.run.duration` 继续按后台调度轮次计量。同步请求只读回已完成结果时不增加执行阶段或轮次计数。
