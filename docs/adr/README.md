# Architecture Decision Records

ADR 记录供实现和兼容审查使用的架构决策。状态为 `Proposed` 的 ADR 在对应 PR 合并前仍可调整；后续实现子 Issue 应引用已合并的 ADR。

**编号说明**：ADR 编号跟随其来源 Epic/Issue 的编号，因此不保证从 0001
起连续——现存编号均对应 GitHub issue，缺号不是文档丢失。

- [ADR-0010 基础设施数据的保留、处置和恢复](0010-retention.md)（Accepted）
- [ADR-0047：应用宿主与流式契约](0047-app-host-and-streaming.md)
  - [ADR-0047 补充：WebSocket 连接与速率边界](0047-websocket-resource-bounds-proposal.md)（Accepted；是 0047 的组成部分，因独立评审而单独成文）
- [ADR-0048：出站客户端与配置驱动观测](0048-outbound-clients-and-telemetry.md)（Accepted）
- [ADR-0049：多级缓存组件（机制归框架、语义归域）](0049-multilevel-cache.md)（Accepted）
- [ADR-0194　领域独立开发与唯一实现路径](0194-single-development-path.md)（Accepted）
- [ADR-0248　统一开发路径的验收基线](0248-baseline.md)（Proposed）

- [ADR-0417 领域操作与实例 HTTP 入口分开声明](0417-domain-and-http.md)（Proposed）
