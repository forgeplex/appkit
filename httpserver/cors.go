package httpserver

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// CORSPolicy 定义跨域请求与预检（OPTIONS）的放行策略。
type CORSPolicy struct {
	// AllowOrigin 动态判定某个 Origin 是否被允许（如按租户 web_origins 白名单校验）。
	// 与 AllowedOrigins 同时配置时，任一命中即放行。
	// 两者皆空时默认拒绝所有跨域 Origin。
	AllowOrigin func(r *http.Request, origin string) bool

	// AllowedOrigins 静态允许的 Origin 白名单（精确匹配，如 "https://app.example.com"）。
	// 仅当 AllowCredentials 为 false 时允许使用 "*" 通配符；AllowCredentials 为 true 时
	// 会忽略 "*"，绝不将任意 Origin 反射为可携凭证响应。
	AllowedOrigins []string

	// AllowedMethods 预检响应通告的允许方法，留空默认 GET, POST, OPTIONS。
	AllowedMethods []string

	// AllowedHeaders 预检响应通告的允许请求头，留空默认 Authorization, Content-Type, X-Request-Id。
	AllowedHeaders []string

	// ExposedHeaders 允许浏览器脚本读取的响应头，留空默认 X-Request-Id。
	ExposedHeaders []string

	// AllowCredentials 为 true 时下发 Access-Control-Allow-Credentials: true，
	// 且始终精确回显已通过校验的 Origin（永不输出 "*"）。
	AllowCredentials bool

	// MaxAge 预检响应缓存时长；<= 0 时默认 10 分钟。
	MaxAge time.Duration

	// RejectDisallowedPreflight 为 true 时，对未获准 Origin 的预检请求（OPTIONS）
	// 直接返回 403 Forbidden，避免穿透到下游路由或泄露端点存在性。
	// 为 false 时不写任何 Access-Control-* 响应头并交由下游处理。
	RejectDisallowedPreflight bool
}

// CORS 按给定策略处理浏览器跨域请求与 OPTIONS 预检。
// 对所有受 Origin 影响的响应都会正确附加 Vary: Origin（预检请求额外附加
// Access-Control-Request-Method 与 Access-Control-Request-Headers），防止
// 中间缓存跨源串味。
func CORS(policy CORSPolicy) func(http.Handler) http.Handler {
	exactOrigins := make(map[string]struct{}, len(policy.AllowedOrigins))
	allowAny := false
	for _, raw := range policy.AllowedOrigins {
		o := strings.TrimSpace(raw)
		if o == "" {
			continue
		}
		if o == "*" {
			if !policy.AllowCredentials {
				allowAny = true
			}
			continue
		}
		exactOrigins[o] = struct{}{}
	}

	methods := strings.Join(defaultStrings(policy.AllowedMethods,
		[]string{http.MethodGet, http.MethodPost, http.MethodOptions}), ", ")
	headers := strings.Join(defaultStrings(policy.AllowedHeaders,
		[]string{"Authorization", "Content-Type", headerRequestID}), ", ")
	exposed := strings.Join(defaultStrings(policy.ExposedHeaders,
		[]string{headerRequestID}), ", ")

	maxAge := policy.MaxAge
	if maxAge <= 0 {
		maxAge = 10 * time.Minute
	}
	maxAgeStr := strconv.Itoa(int(maxAge.Seconds()))

	allowFn := policy.AllowOrigin
	allowCreds := policy.AllowCredentials
	rejectDisallowed := policy.RejectDisallowedPreflight

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			// CORS 响应（含通配策略下是否带 Origin 头时的差异）始终依赖 Origin，
			// 统一声明 Vary: Origin 防止共享缓存把无 ACAO 的响应错发给跨域请求。
			addVary(h, "Origin")

			origin := r.Header.Get("Origin")
			if origin == "" {
				next.ServeHTTP(w, r)
				return
			}

			var matchedExact, matchedWildcard bool
			if !strings.ContainsAny(origin, "\r\n") {
				if _, ok := exactOrigins[origin]; ok {
					matchedExact = true
				} else if allowFn != nil && allowFn(r, origin) {
					matchedExact = true
				} else if allowAny {
					matchedWildcard = true
				}
			}

			if !matchedExact && !matchedWildcard {
				if r.Method == http.MethodOptions {
					addVary(h, "Access-Control-Request-Method")
					addVary(h, "Access-Control-Request-Headers")
					if rejectDisallowed {
						w.WriteHeader(http.StatusForbidden)
						return
					}
				}
				next.ServeHTTP(w, r)
				return
			}

			if matchedExact {
				h.Set("Access-Control-Allow-Origin", origin)
				if allowCreds {
					h.Set("Access-Control-Allow-Credentials", "true")
				}
			} else {
				h.Set("Access-Control-Allow-Origin", "*")
			}
			if exposed != "" {
				h.Set("Access-Control-Expose-Headers", exposed)
			}

			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", methods)
				h.Set("Access-Control-Allow-Headers", headers)
				h.Set("Access-Control-Max-Age", maxAgeStr)
				addVary(h, "Access-Control-Request-Method")
				addVary(h, "Access-Control-Request-Headers")
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

func defaultStrings(v, fallback []string) []string {
	if len(v) == 0 {
		return fallback
	}
	out := make([]string, 0, len(v))
	for _, s := range v {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}

// addVary 追加 Vary 项并避免重复（大小写不敏感）。
func addVary(h http.Header, value string) {
	for _, existing := range h.Values("Vary") {
		for _, token := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(token), value) {
				return
			}
		}
	}
	h.Add("Vary", value)
}
