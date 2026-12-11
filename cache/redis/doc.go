// Package redis 提供 appkit/cache 的 Redis 后端适配器（ADR-0049 §一致性与
// L2 启动）。独立嵌套 module：go-redis 依赖只落在消费方依赖图里，主模块
// 与 cache 机制件保持零驱动（stdlib_only 守卫同规）。
//
// 定位：数据属主层的共享缓存锚点（ADR-0049 二次修订）。写路径在事务提交后
// 同步失效（Del/InvalidatePrefix），TTL 是陈旧上限的保底；本包不绑定任何
// 事件传输——失效由调用方在写路径上驱动。
//
// 降级纪律（fail-open）：Redis 故障不得影响正确性。读路径上 Redis 错误按
// miss 处理（回源 loader），写路径上失效失败只记录不阻断业务——缓存是优化，
// 不是依赖。
//
// 后端能力契约见 backend.go；实现见 shared.go。
package redis
