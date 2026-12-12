# appkit-lint

forgeplex 自研 `go/analysis` 检查器集合（独立嵌套 module，避免把 `golang.org/x/tools`
依赖污染进业务依赖图）。规则定位见 appkit `docs/DESIGN.md` §7。

## 检查器

| 检查器 | 规则 | flag |
|---|---|---|
| `moneyfloat` | 禁止 `float32`/`float64` 出现在 struct 字段类型、变量/常量声明类型、函数参数与返回值、显式类型转换中。金额与业务数值改用 `money.Money` 或 `decimal` | `-scope`：正则，仅检查 import path 匹配的包；为空检查全部包 |
| `ctxstruct` | 禁止 struct 字段类型为 `context.Context`（ctx 只走函数参数，Go 官方反模式） | 无 |
| `decjson` | 禁止 decimal 包类型出现在带 json tag 的 struct 字段上：金额的 JSON 形态必须是字符串（DTO 层显式转换）。裸 decimal 出站受 `MarshalJSONWithoutQuotes` 全局开关影响（任何依赖翻掉它，全进程金额静默变 JSON number），入站会接受 JSON number（0.1 走 float64 语义） | 无 |
| `nogoroutine` | 禁止生产代码直接使用裸 `go` 语句；后台任务请改用 `reg.Worker` 托管（关停等待、超时与异常退出上报） | `-scope`：正则，为空检查全部包 |
| `authheader` | 禁止直接从 `http.Header` 读取受框架保护的身份/凭证头（`Authorization`、`X-Step-Up`、`X-Tenant-Id`、`X-Caller`、`X-Actor-*`）；请改用 `appkit.ActorFrom(ctx)` 或 `callctx.From(ctx)` | `-scope`：正则，为空检查全部包 |
| `errcmp` | 禁止对 `err.Error()` 做字符串比对（`==`/`!=`/`strings.Contains`/`HasPrefix`/`HasSuffix`/`EqualFold`/`Compare`）；错误判定必须用 `apperr.Is` 或 `errors.Is`/`errors.As`（日志输出不受影响） | `-scope`：正则，为空检查全部包 |
| `pgtxbypass` | 禁止绕过 `pgtx.Bound(ctx, pool)` 直接在 `*pgxpool.Pool` 上调用 `Query`/`QueryRow`/`Exec`/`SendBatch`/`CopyFrom`（会逃出事务与租户 RLS GUC；`Ping`/`Begin` 等管理方法放行） | `-scope`：正则，为空检查全部包 |
| `jsonany` | 禁止 `json.Unmarshal` 直接解码到 `any` / `map[string]any` / `[]any`（JSON number 会静默转成 `float64` 绕过金额防护）；请改用具名 DTO struct 或 `json.NewDecoder` + `UseNumber()` | `-scope`：正则，为空检查全部包 |
| `canonicalmoney` | 禁止在 HTTP 入站层直接调用 `decimal.NewFromString`/`RequireFromString`，强制使用 `money.ParseCanonical` 或 `money.ParseCanonicalDecimal` | `-scope`：正则，默认匹配 `internal/http` |
| `txparam` | 禁止在函数参数或 struct 字段中显式传递/持有 `pgx.Tx`（事务句柄须经 `tx.Do` 藏在 `ctx` 中，经 `pgtx.Bound(ctx, pool)` 获取） | `-scope`：正则，为空检查全部包 |
| `callctxwrite` | 禁止在 HTTP 层直接调用 `callctx.With` 覆写身份上下文（身份只能由 `authn` 重建） | `-scope`：正则，默认匹配 `internal/http` |
| `apperronly` | 业务包禁止直接调用 `errors.New` / `fmt.Errorf`；使用 `apperr`，用 `WithCause` 保留原始错误。不证明所有返回错误都有错误码 | `-scope`：默认 `.appkit.yml` 声明的 `internal/<domain>` 及子包 |
| `sqlstatic` | 在受识别的 pgx / `pgtx.DB` SQL 实参中禁止内联动态 `+` / `fmt.Sprintf`；值用占位符，动态标识符可用 `pgx.Identifier.Sanitize()` 拼接。不是数据流分析，不检查事先存入变量的 SQL | `-scope`：默认域的 `internal/postgres` 及子包 |
| `timenow` | 核心业务包禁直接调用 `time.Now()`，请注入时钟 | `-scope`：默认 `.appkit.yml` 声明的 `internal/<domain>` 及子包 |

全部检查器默认**只查生产代码**（`_test.go` 不查），`-<name>.tests=true` 连测试一起查——
测试夹具低一档，且 `domain-ci.yml` 随版本推送到各域仓库，规则升级不该让测试文件一夜变红。
其中 `apperronly`、`sqlstatic`、`nogoroutine`、`authheader`、`errcmp`、`pgtxbypass`、`jsonany`、`canonicalmoney`、`txparam`、`callctxwrite`、`timenow`
同时自动跳过带标准 Go 生成头（`// Code generated ... DO NOT EDIT.`）的文件（如 `sqlc` / `schematool`）。

三个按域默认圈定的规则在无域配置的模块不默认运行；`-<name>.scope=<正则>` 可覆盖默认范围。
若驱动未提供 Go 模块元数据（部分编辑器或 `-vettool` 驱动），同样请显式传 `-scope`。

### 行级带理由豁免

确有合理例外时，可在目标行尾或紧邻上一行写统一豁免注释（缺理由会直接报错，与 `nolintlint` 对齐）：

```go
//appkit:ignore nogoroutine -- 有界并发 fan-out，由 errgroup 等待回收
go func() { ... }()
```

多个检查器可用逗号分隔：`//appkit:ignore nogoroutine,authheader -- <理由>`。

注意：`moneyfloat` 故意不区分"金额"与"合法数学计算"——time 换算、统计学
代码里的 float 同样会被报告。它提供两个过滤开关：

- `-moneyfloat.scope=<正则>`：**只查**匹配的包（正向圈定）
- `-moneyfloat.skip=<正则>`：**排除**匹配的包（优先于 scope）

指标、遥测、基准包天然只有延迟/速率/分位数，不是金额。`scope` 无法表达
"除这些包以外"（Go 的 regexp/RE2 不支持负向断言），所以规则集统一用
`skip` 排除它们，域仓库的 `make lint` 与 `domain-ci.yml` 保持同值：

```
(?:^|[-/])(?:bizmetrics|metrics|metricsprobe|telemetry|observability|benchmark)(?:/|$)
```

`skip` 不设置时不排除任何包——排除是显式选择，不是默认放开。

### 存量基线（棘轮）

仓库第一次接入时通常带着上百条历史发现。用基线把存量冻结，规则立即生效，
新债立刻变红：

```sh
# 生成/刷新基线（把当前全部发现登记为存量）
go run github.com/forgeplex/appkit/lint/cmd/appkit-lint@"$V" -json ./... \
  | go run github.com/forgeplex/appkit/lint/cmd/appkit-lint-baseline@"$V" \
      -root . -o .appkit-lint-baseline.json

# 日常检查：只放行登记过的诊断
go run github.com/forgeplex/appkit/lint/cmd/appkit-lint@"$V" \
  -baseline .appkit-lint-baseline.json -baseline-root . ./...
```

条目键是 `analyzer + 文件 + 消息 + 次数`，**不含行号**：行号会被无关改动整体
推移，基线随之频繁失效，团队就会养成批量刷新的习惯，棘轮也就形同虚设。
同一条消息在一个文件里出现多次时按登记次数放行，超出部分照旧报错——因此
在同一文件里加一行新违规同样会失败。

基线是**偿还清单**，不是免检名单：修完存量后收窄基线（重新生成并提交 diff），
不要让条目长期漂在上面。

## CI 接入（已生效）

`domain-ci.yml` 有一步 `appkit-lint`，版本随域仓库 `go.mod` 钉的 appkit 走
（`go list -m` 取版本）；域仓库的 `make lint` 用同一套取法——本地与 CI 跑的是同一个二进制。

## 用法：go vet -vettool

```sh
go install github.com/forgeplex/appkit/lint/cmd/appkit-lint@latest

# 全部规则
go vet -vettool=$(go env GOPATH)/bin/appkit-lint ./...

# moneyfloat / timenow 圈定业务包
go vet -vettool=$(go env GOPATH)/bin/appkit-lint \
    -moneyfloat.scope='^github\.com/forgeplex/ledger/internal/ledger' \
    -timenow.scope='^github\.com/forgeplex/ledger/internal/ledger' ./...
```

也可以直接运行（multichecker 支持单独开关某个检查器）：

```sh
appkit-lint -ctxstruct=false -moneyfloat.scope='^scoped/pay$' ./...
```
