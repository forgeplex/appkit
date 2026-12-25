// Package cache 提供实验性的进程内 TTL 缓存、租户键与失效入口。
// 只依赖标准库与框架的 callctx。共享适配器在 cache/redis 独立模块。
//
// [NewKeyBuilder] 默认要求上下文带租户，缺失时返回 [ErrNoTenant]。
// [KeyBuilder.WithoutTenant] 仅允许全局数据使用独立命名空间。
// 无租户对象范围键使用 [NewScopedKeyBuilder]：显式传入非空对象 scope 与至少一个
// 非空子段（Key(scope, key, segments...)），不读取 callctx 租户，确保同作用域全部键
// 均被 Prefix(scope) 整组失效且不误清相邻作用域；空段、纯空白段或含 NUL 返回 [ErrInvalidKey]。
// 键的组成部分含 NUL 时返回 [ErrInvalidKey]。直接传入 Get 的字符串
// 不会自动补齐或验证租户。
//
// 数据属主负责选择允许短暂陈旧的值、TTL 和提交后的失效时机。
// 必须立即生效的控制项应始终读权威来源。[Cache.Invalidate] 和
// [Cache.InvalidatePrefix] 隔开新旧加载，已开始的请求仍可能收到旧值。
// [Stats] 统计缓存内年龄，无法测量源端变更到失效的完整时延。
//
// 公开 API 暂不承诺稳定，范围和待验证项见 docs/internal/STABILITY.md。
package cache
