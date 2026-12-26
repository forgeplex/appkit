// Package redis 提供实验性的多进程共享缓存，依赖留在独立模块。
// [Store.Get] 回源前捕获版本。无法读取版本时只回源，不写回。
// 业务提交后对准确的键调用 [Store.Invalidate]，它与
// [Store.BumpAndInvalidate] 使用相同的单键原子操作。
// 失效失败返回包装 [ErrUnavailable] 的错误，调用方应记录并恢复失效，
// 不得因此重复提交业务。版本标记不可在读请求完成前被逐出或清理。
// 前缀扫描只处理已建索引的键，不覆盖首次回源中的键。
//
// 本模块不注册传输层，不为普通 v2 项目提供独立装配路径。
// 兼容范围和运营前提见主模块 docs/internal/STABILITY.md。
package redis
