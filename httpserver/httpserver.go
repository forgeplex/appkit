// Package httpserver 提供根 HTTP 中间件链，标准库风格：接缝只出现
// http.Handler，与 appkit.Middleware(httpserver.Base(log)...) 组合使用。
// 模块内部选用什么 web 框架是模块自己的事，本包不出现 gin 类型。
package httpserver

import (
	"bufio"
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

const headerRequestID = callctx.HeaderRequestID

// isProbe 判断探针路径。AccessLog 与 OTel 共用：kubelet 每几秒打一次，
// 既不该刷日志也不该产生 span。
func isProbe(path string) bool {
	return path == "/healthz" || path == "/readyz"
}

// Base 返回推荐的根中间件链，外层在前（与 appkit.Middleware 的约定一致）：
// RequestID → Recover → AccessLog → OTel。
func Base(log *slog.Logger) []func(http.Handler) http.Handler {
	return []func(http.Handler) http.Handler{
		RequestID(),
		Recover(log),
		AccessLog(log),
		OTel(),
	}
}

// RequestID 从请求头提取跨边界元数据白名单并存进 ctx，request id 缺省时
// 生成 uuid 并回写响应头。identity boundary 统一位于本链之外，
// 已先清除 unsigned 租户/caller 头，因此这里只会读到可追踪但不授权的
// request id。
// 放在链最外层，保证 Recover/AccessLog 的日志都带 request id。
func RequestID() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m := callctx.Extract(r.Header.Get)
			m.RequestID = ensureRequestID(m.RequestID)
			w.Header().Set(headerRequestID, m.RequestID)
			next.ServeHTTP(w, r.WithContext(callctx.Merge(r.Context(), m)))
		})
	}
}

func ensureRequestID(id string) string {
	if id == "" || !utf8.ValidString(id) || strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return uuid.NewString()
	}
	return id
}

// RequestIDFrom 取出当前请求的 request id；不存在时返回空串。
// 需要租户等其它字段时用 callctx.From(ctx)。
func RequestIDFrom(ctx context.Context) string {
	return callctx.From(ctx).RequestID
}

// Recover 捕获下游 panic：记录 error 级日志（含堆栈），并以 problem+json
// 写出 500。http.ErrAbortHandler 是 net/http 认可的中止方式，原样上抛。
// 若响应头已发出，这里的 WriteHeader 无效但无害（net/http 忽略并告警）。
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				p := recover()
				if p == nil {
					return
				}
				if p == http.ErrAbortHandler {
					panic(p)
				}
				log.LogAttrs(r.Context(), slog.LevelError, "panic recovered", withMeta(r,
					slog.Any("panic", p),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.String("stack", string(debug.Stack())),
				)...)
				apperr.WriteProblem(w, apperr.Internal(fmt.Errorf("panic: %v", p)))
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// AccessLogOptions 配置 AccessLogWithOptions 的可选行为。
// 零值与 AccessLog 行为完全一致：跳过 /healthz、/readyz，不记录查询串。
type AccessLogOptions struct {
	// LogQuery 为 true 时，对非空查询串执行 RedactQuery 脱敏后写入 query 字段。
	LogQuery bool

	// SensitiveQueryKeys 在 RedactQuery 默认敏感键集基础上追加需要脱敏的参数名
	// （大小写不敏感）。仅在 LogQuery 为 true 时生效。
	SensitiveQueryKeys []string

	// Skip 返回 true 时跳过该请求的访问日志。
	// 为 nil 时默认跳过探针路径（/healthz、/readyz）；非 nil 时由调用方接管跳过策略。
	Skip func(*http.Request) bool
}

// AccessLog 每请求记录一条访问日志：method/path/status/bytes/duration/request_id。
// 探针路径（/healthz、/readyz）不记录。日志在 defer 里落，panic 上抛的请求
// 也会留下记录（此时状态按 500 记——外层 Recover 会写 500）。
func AccessLog(log *slog.Logger) func(http.Handler) http.Handler {
	return AccessLogWithOptions(log, AccessLogOptions{})
}

// AccessLogWithOptions 是 AccessLog 的可配置变体，支持敏感查询串脱敏日志与自定义跳过规则。
func AccessLogWithOptions(log *slog.Logger, opts AccessLogOptions) func(http.Handler) http.Handler {
	if log == nil {
		log = slog.Default()
	}
	skip := opts.Skip
	if skip == nil {
		skip = func(r *http.Request) bool { return isProbe(r.URL.Path) }
	}
	logQuery := opts.LogQuery
	extraSensitive := buildSensitiveKeySet(opts.SensitiveQueryKeys)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if skip(r) {
				next.ServeHTTP(w, r)
				return
			}
			sw := &statusWriter{ResponseWriter: w}
			start := time.Now()
			panicking := true
			defer func() {
				status := sw.status
				if status == 0 {
					// 未显式写状态：正常返回时 net/http 隐式 200。
					status = http.StatusOK
					if panicking {
						status = http.StatusInternalServerError
					}
				}
				attrs := make([]slog.Attr, 0, 9)
				attrs = append(attrs,
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
				)
				if logQuery && r.URL.RawQuery != "" {
					attrs = append(attrs, slog.String("query", redactRawQuery(r.URL.RawQuery, extraSensitive)))
				}
				attrs = append(attrs,
					slog.Int("status", status),
					slog.Int64("bytes", sw.bytes),
					slog.Duration("duration", time.Since(start)),
				)
				log.LogAttrs(r.Context(), slog.LevelInfo, "http access", withMeta(r, attrs...)...)
			}()
			next.ServeHTTP(sw, r)
			panicking = false
		})
	}
}

// withMeta 给日志属性追加 callctx 白名单里的非空字段（request_id / tenant_id /
// caller）——这三样是把一次请求在各服务日志里串起来的钥匙，每条日志都该带。
func withMeta(r *http.Request, attrs ...slog.Attr) []slog.Attr {
	return append(attrs, callctx.From(r.Context()).LogAttrs()...)
}

// statusWriter 捕获状态码与响应字节数。只记录第一次终态 WriteHeader
// （与 net/http 忽略后续调用的行为一致）。中间态 1xx（如 103 Early Hints）
// 不记为最终状态——最终状态必须是最终响应的 2xx/3xx/4xx/5xx。
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 && code >= 200 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// Unwrap 供 http.ResponseController 透传 Flush/Hijack 等能力。
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Hijack 显式透传 WebSocket 所需的 http.Hijacker。第三方升级器通常直接
// 做接口断言；仅实现 Unwrap 并不能满足这些升级器（ResponseController 才会
// 自动沿 Unwrap 链查找）。
func (w *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return http.NewResponseController(w.ResponseWriter).Hijack()
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// OTel 用 otelhttp 包装下游，span 名为 "METHOD pattern"。探针路径不产生
// span（与 AccessLog 同一套 isProbe 判断）。
// formatter 会被调用两次：span 起始时 ServeMux 尚未匹配（r.Pattern 为空，
// 先以 method 起名），handler 返回后 otelhttp 用它按 pattern 重命名。
// 带方法的 pattern（含空格）不再重复拼 method。
func OTel() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return otelhttp.NewHandler(next, "http.server",
			otelhttp.WithFilter(func(r *http.Request) bool {
				return !isProbe(r.URL.Path)
			}),
			otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
				pat := r.Pattern
				switch {
				case pat == "":
					return r.Method
				case strings.Contains(pat, " "):
					return pat
				default:
					return r.Method + " " + pat
				}
			}))
	}
}

// ClientIP 在链上解析一次真实客户端 IP 存进 ctx（callctx.ClientIP 读取），
// 之后模块任意深度可取、不可重算——信任决策只发生在这里。
//
// trusted 是可信代理网段（如负载均衡、内部服务网段）：
//   - 对端不在可信网段：直接用 TCP 对端地址，请求头一律不信——
//     转发头是调用方可以随便写的，信了等于把限流、风控、审计的
//     IP 全部交给伪造方；
//   - 对端在可信网段：依次信 X-Client-IP（可信代理或内部跳写入的
//     原始客户端 IP）、X-Forwarded-For 从右往左第一个不可信地址
//     （可信代理逐跳追加，最右是最近的跳；伪造的注入永远在最左，
//     走不到答案）；全链可信时取最左（起点本身是可信代理）。
//
// 零个可信网段 = 永远用 TCP 对端地址，是安全默认：直连部署直接可用，
// 前面有代理时组合根把网段配上（配置解析与校验留在组合根，启动期失败）。
//
// 建议放在 Base 链之后挂（appkit.Middleware 里追加），任何需要 IP 的
// 中间件与 handler 之前。
// ClientIPOptions 配置 ClientIPWithOptions 的可信代理网段与头提取策略。
//
// 仅当 TCP 对端（经 IPv4-mapped 归一后）落在 TrustedProxies 网段内时才采信请求头；
// TrustedProxies 为空时一律使用 TCP 对端地址（安全默认）。
//
// 对端可信时的提取优先级：
//  1. DirectHeaders（按顺序检查，首个含合法 IP 的单值头胜出，如 CF-Connecting-IP、X-Client-IP）
//  2. X-Forwarded-For（当 TrustForwardedFor 为 true 时，合并同名多行头后从右往左取首个不可信地址；
//     全链可信时取最左；遇到非法条目中止并回退）
//  3. FallbackHeaders（按顺序检查，如 X-Real-IP，仅在前两步未命中时兜底）
//  4. TCP 对端地址
type ClientIPOptions struct {
	// TrustedProxies 是可信代理 CIDR 网段列表（如负载均衡、内部反代网段）。
	TrustedProxies []netip.Prefix

	// DirectHeaders 是在 X-Forwarded-For 之前优先采信的单值 IP 请求头列表
	// （如 []string{"CF-Connecting-IP"} 或 []string{"X-Client-IP", "X-Real-IP"}）。
	DirectHeaders []string

	// TrustForwardedFor 为 true 时，从右往左解析 X-Forwarded-For。
	TrustForwardedFor bool

	// FallbackHeaders 是在 X-Forwarded-For 缺席或无效时回退检查的单值 IP 请求头列表
	// （如 []string{"X-Real-IP"}）。
	FallbackHeaders []string
}

func ClientIP(trusted ...netip.Prefix) func(http.Handler) http.Handler {
	return ClientIPWithOptions(ClientIPOptions{
		TrustedProxies:    trusted,
		DirectHeaders:     []string{headerClientIP},
		TrustForwardedFor: true,
	})
}

// ClientIPWithOptions 是 ClientIP 的可配置变体，支持自定义直出头（如 CF-Connecting-IP、
// X-Client-IP）、回退头（如 X-Real-IP）以及显式开关 X-Forwarded-For 解析。
func ClientIPWithOptions(opts ClientIPOptions) func(http.Handler) http.Handler {
	cfg := ClientIPOptions{
		TrustedProxies:    slices.Clone(opts.TrustedProxies),
		DirectHeaders:     slices.Clone(opts.DirectHeaders),
		TrustForwardedFor: opts.TrustForwardedFor,
		FallbackHeaders:   slices.Clone(opts.FallbackHeaders),
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ip, ok := resolveClientIPWithOptions(r, cfg); ok {
				r = r.WithContext(callctx.WithClientIP(r.Context(), ip))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// headerClientIP 是可信代理/内部跳写入原始客户端 IP 的约定头。框架自身
// 不产生它；多进程部署的组合根可用自己的出站中间件设置，让下游进程的
// 本中间件接力。
const headerClientIP = "X-Client-IP"

func resolveClientIPWithOptions(r *http.Request, opts ClientIPOptions) (netip.Addr, bool) {
	peer, ok := peerAddr(r.RemoteAddr)
	if !ok {
		return netip.Addr{}, false
	}
	if !containsAddr(opts.TrustedProxies, peer) {
		return peer, true
	}
	if ip, ok := firstValidHeaderIP(r.Header, opts.DirectHeaders); ok {
		return ip, true
	}
	if opts.TrustForwardedFor {
		if ip, ok := xffClientHeaders(r.Header.Values("X-Forwarded-For"), opts.TrustedProxies); ok {
			return ip, true
		}
	}
	if ip, ok := firstValidHeaderIP(r.Header, opts.FallbackHeaders); ok {
		return ip, true
	}
	// 可信代理本机发起、或没带可解析的转发头：对端就是它自己。
	return peer, true
}

func firstValidHeaderIP(h http.Header, names []string) (netip.Addr, bool) {
	for _, name := range names {
		if name == "" {
			continue
		}
		// 单值 IP 头必须恰好一条值：多值（代理链追加、客户端注入后被转发）
		// 无法判断哪条可信，宁可跳过该头、交给 XFF/回退链处理，不猜测。
		values := h.Values(name)
		if len(values) != 1 {
			continue
		}
		if raw := strings.TrimSpace(values[0]); raw != "" {
			if ip, err := netip.ParseAddr(raw); err == nil {
				return ip.Unmap(), true
			}
		}
	}
	return netip.Addr{}, false
}

// xffClientHeaders 合并同名 X-Forwarded-For 头并从右往左走：第一个不可信地址即客户端。
// 途中遇到不可解析的条目即中止并返回 false——它右侧都是可信代理追加的，链在此处断裂后
// 左边不再可信，交由调用方继续回退。全链可信时取最左（起点本身是可信代理）。
func xffClientHeaders(values []string, trusted []netip.Prefix) (netip.Addr, bool) {
	if len(values) == 0 {
		return netip.Addr{}, false
	}
	parts := strings.Split(strings.Join(values, ","), ",")
	leftmost := netip.Addr{}
	for i := len(parts) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(parts[i]))
		if err != nil {
			return netip.Addr{}, false
		}
		ip = ip.Unmap()
		leftmost = ip
		if !containsAddr(trusted, ip) {
			return ip, true
		}
	}
	return leftmost, leftmost.IsValid()
}

// peerAddr 解析 RemoteAddr（host:port 形态，IPv6 带方括号），并将 IPv4-mapped IPv6
// 归一为 IPv4，保证双栈监听下与 IPv4 可信网段一致匹配。
func peerAddr(remote string) (netip.Addr, bool) {
	host := strings.TrimSpace(remote)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap(), true
}

func containsAddr(prefixes []netip.Prefix, ip netip.Addr) bool {
	unmapped := ip.Unmap()
	for _, p := range prefixes {
		if p.Contains(unmapped) || p.Contains(ip) {
			return true
		}
	}
	return false
}

// WriteError 是服务端错误响应的统一出口：规范化为 apperr 后写 RFC 9457
// 响应；5xx 时记录一条 error 日志（含完整错误链）。整条请求路径只应在
// 这里 log 一次错误——上游层 wrap 后原样上抛即可，不要边 log 边返回。
func WriteError(log *slog.Logger, w http.ResponseWriter, err error) {
	e := apperr.From(err)
	if e.Status() >= 500 {
		if log == nil {
			log = slog.Default()
		}
		log.LogAttrs(context.Background(), slog.LevelError, "request failed",
			slog.String("code", e.Code()),
			slog.Int("status", e.Status()),
			slog.Any("err", err),
		)
	}
	apperr.WriteProblem(w, e)
}
