package cache

// Version 是围栏（防回填竞态）的规范版本类型（ADR-0049 §一致性与 L2 启动）。
//
// 纪律：**机制里的版本表示只有 int64**。所有捕获、标记、比较都是 int64；
// 域的天然版本若是其他形态（时间戳、ULID、DB rowversion），必须在域的边界
// 换算成单调 int64——机制不接受、也不产生 string 版本。表示漂移（一会
// int64 一会 string）会让比较静默失真，类型别名就是防这个的：它让「版本」
// 在编译期只有一种形态。
type Version = int64

// 围栏协议（写路径与读路径各自持有义务的一半）：
//
//  1. 读侧在发起权威（DB）读取**之前**捕获键的当前 Version。
//  2. 写侧在业务变更提交后递增（INCR）该键的版本标记。标记必须**存活于
//     数据失效**——若标记随数据一起删除，在途读侧会对空标记通过比较，
//     围栏形同虚设（ADR-0049 §一致性与 L2 启动）。
//  3. 写回时仅当捕获的 Version 与当前标记一致才写入缓存；不一致说明读
//     期间发生过写入、加载值可能陈旧——放弃写回（值仍可返回调用方）。
//
// 版本标记由共享锚点适配器（cache/redis 嵌套 module）维护；本包固定类型
// 与比较规则，使 L1、L2 与域三方的版本语义不会各自漂移。
//
// VersionChanged 报告「以 captured 为快照读到的值，在当前标记为 current
// 时是否已不可信」。捕获与写回之间标记变过（current != captured）即陈旧。
func VersionChanged(captured, current Version) bool {
	return captured != current
}
