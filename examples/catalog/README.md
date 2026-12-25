# AppKit 官方参考项目 · Catalog

在框架仓根目录运行 `make test-acceptance`，准备条件见[完整验收说明](../../docs/internal/FRAMEWORK_ACCEPTANCE.md#本地执行)。
下方命令只用于复测阶段 0 的目录业务基线。执行入口在 [TestCatalogExample](../../internal/acceptance/catalog_test.go)。运行一条命令即可生成独立契约模块，构建提供方和两个独立消费者，启动临时数据库并回收。

```sh
GOWORK=off bash scripts/test-db-local.sh go test -count=1 -v ./internal/acceptance -run '^TestCatalogExample$'
```

依赖沿用框架 CI 的模块缓存。测试内关闭工作区和网络下载，在临时目录用本地模块替换模拟尚未发布的版本。单独运行 go test 且未提供 TEST_DATABASE_URL 时只执行无库消费者。

1. [契约](testdata/contract.yaml) 生成 RPC 接口、客户端和 Handler。它使用当前生成器，不冻结下一阶段的 YAML。
2. [提供方](testdata/provider.go) 实现创建和读取。同键同值重放返回原结果，值冲突返回 409。
3. [消费者](testdata/consumer_test.go) 将签名校验和内部服务路由组合起来。缺凭据返回 401。通过进程内边界写入后经 HTTPS 读取，再反向测试。消息入口重放相同创建命令，复用同一个 Service。
4. [存储测试](testdata/postgres_test.go) 使用临时角色，只授予业务表读和插入，验证不能删除。误用外层上下文必须返回 ErrWriterScope 且没有发出插入语句。正确调用累计六次尝试，最终两行。

这里的消息入口直接调用事件处理函数。真实 Inbox、Outbox、受管 sqlc 和回滚由同包 TestManagedSQLCAndDelivery 另测。示例中的建表、授权和内存替身只服务于隔离测试。签名使用临时密钥，不携带委托权限。

## 阶段 0 测量

2026-12-14，Darwin arm64，Go 1.27.5，PostgreSQL 18.7。依赖数来自 go list -deps -test，构建时间为缓存预热后 go test -c 一次。串行 100 次读取，包含解码和本机 HTTPS 回环成本。只记录一个样本，不据此设性能承诺。

| 目标 | 手写文件与行数 | 命令 | 测试依赖包 | 构建 | 本地读 p50 / p95 | 远程读 p50 / p95 |
|---|---|---|---|---|---|---|
| 无库 | 3 个文件 176 行 | 1 | 270 | 362 ms | 0.96 / 3 µs | 147 / 199 µs |
| 受限 PostgreSQL | 4 个文件 280 行 | 1 | 312 | 475 ms | 37 / 149 µs | 255 / 414 µs |

行数按 testdata 下契约、提供方和测试源码的物理行计算，排除公共测试执行器和生成物。目标是在相同工作量下无需手改宿主、无需重复声明 DTO、无库目标不带 pgx。#258 使用同样的命令与环境记录最终实现的变化，分别列出业务编辑量和测试夹具成本。
