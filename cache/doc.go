// Package cache 提供多级缓存的机制骨架：L1 进程内 TTL 缓存、可插拔 L2 后端、
// 租户 key 纪律与失效入口。零驱动依赖——本包不 import 任何 Redis/KV/消息客户端，
// 与 tx、ratelimit 同属「机制归框架、语义归域」的接口面。
//
// 分层与依赖拓扑（ADR-0049）：
//
//   - 机制骨架（本包）：L1 TTL（可配 Jitter 展开过期）、Key 构造、Inflight
//     singleflight、失效入口（单 key 与前缀批量）、命中/陈旧指标钩子。
//     只依赖标准库。
//   - L2 适配器：appkit/cache/redis 嵌套 module，复用 lint/ 的锁步 tag 发版，
//     不污染主模块。
//   - 失效传输接线：归域侧组装（psp 用 outbox+NATS 喂 Invalidate）。本包不
//     import 任何具体 Bus/消息实现，防止驱动依赖从后门进主模块。
//
// 纪律（对应 ADR-0049 决策提案）：
//
//   - 租户 key 焊入：[NewKey] 从 callctx 取租户身份自动加前缀，使「漏带租户」
//     在类型上做不到。无租户身份时按 [WithoutTenant] 显式 opt-in，不静默全局。
//   - 失效只暴露入口：[Cache.Invalidate]（单 key）与 [Cache.InvalidatePrefix]
//     （按实体前缀批量，如「商户 42 的费率变了」）；传输归域——本包不 import
//     任何 Bus/消息实现。
//   - 安全边界：安全开关类数据（killswitch 等）不得进缓存，调用方须强制穿透；
//     [Stats] 暴露陈旧窗口（OldestEntryAge）与命中率（HitRatio），使「用旧
//     状态做准入」可见、可关。
//   - 语义归域：TTL、失效策略、是否缓存、预热与否归域决策，本包不预设默认值。
//
// 本包处于实现切片阶段：核心机制语义已按 ADR-0049 冻结，但公开 API 的名称与
// 签名仍须经 #171 实现切片审查，未依既有稳定性政策取得消费者与运行时证据前
// 不得宣称稳定。
package cache
