package httpserver

import "net/http"

// 安全响应头的默认强化值。
const (
	DefaultContentTypeOptions    = "nosniff"
	DefaultFrameOptions          = "DENY"
	DefaultReferrerPolicy        = "no-referrer"
	DefaultContentSecurityPolicy = "default-src 'none'; frame-ancestors 'none'; base-uri 'none'"
	DefaultPermissionsPolicy     = "geolocation=(), camera=(), microphone=(), payment=()"
	DefaultHSTS                  = "max-age=31536000; includeSubDomains"
)

// SecurityHeadersOptions 配置 SecurityHeaders 中间件下发的安全响应头。
// 零值即启用全套强化默认值（除 HSTS 外；HSTS 仅在 HTTPS 场景显式开启，
// 避免在纯 HTTP 开发环境误下发）。
type SecurityHeadersOptions struct {
	// ContentTypeOptions 覆盖 X-Content-Type-Options，留空默认 DefaultContentTypeOptions。
	ContentTypeOptions string

	// FrameOptions 覆盖 X-Frame-Options，留空默认 DefaultFrameOptions。
	FrameOptions string

	// ReferrerPolicy 覆盖 Referrer-Policy，留空默认 DefaultReferrerPolicy。
	ReferrerPolicy string

	// ContentSecurityPolicy 覆盖 Content-Security-Policy，留空默认 DefaultContentSecurityPolicy。
	ContentSecurityPolicy string

	// DisableCSP 为 true 时不下发 Content-Security-Policy。
	DisableCSP bool

	// PermissionsPolicy 覆盖 Permissions-Policy，留空默认 DefaultPermissionsPolicy。
	PermissionsPolicy string

	// DisablePermissionsPolicy 为 true 时不下发 Permissions-Policy。
	DisablePermissionsPolicy bool

	// EnableHSTS 为 true 时无条件下发 Strict-Transport-Security（适用于 TLS
	// 终结在负载均衡/反代、全站强制 HTTPS 的生产环境）。
	EnableHSTS bool

	// AutoHSTS 为 true 时，仅当当前请求直接携带 TLS（r.TLS != nil）才下发 HSTS。
	// 若 TLS 终结在反代之后，请直接使用 EnableHSTS: true。
	AutoHSTS bool

	// HSTSHeader 覆盖 Strict-Transport-Security 的值，留空默认 DefaultHSTS。
	// 仅在 EnableHSTS 为 true 或 AutoHSTS 命中 TLS 请求时下发。
	HSTSHeader string
}

// SecurityHeaders 在进入下游 handler 前附加与内容无关的安全响应头。
// 下游 handler 如需为特定页面（如登录 HTML）覆盖 CSP 等头，可直接调用
// w.Header().Set(...) 覆盖默认值。
func SecurityHeaders(opts SecurityHeadersOptions) func(http.Handler) http.Handler {
	contentTypeOptions := defaultString(opts.ContentTypeOptions, DefaultContentTypeOptions)
	frameOptions := defaultString(opts.FrameOptions, DefaultFrameOptions)
	referrerPolicy := defaultString(opts.ReferrerPolicy, DefaultReferrerPolicy)
	csp := defaultString(opts.ContentSecurityPolicy, DefaultContentSecurityPolicy)
	permissionsPolicy := defaultString(opts.PermissionsPolicy, DefaultPermissionsPolicy)
	hsts := defaultString(opts.HSTSHeader, DefaultHSTS)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", contentTypeOptions)
			h.Set("X-Frame-Options", frameOptions)
			h.Set("Referrer-Policy", referrerPolicy)
			if !opts.DisableCSP {
				h.Set("Content-Security-Policy", csp)
			}
			if !opts.DisablePermissionsPolicy {
				h.Set("Permissions-Policy", permissionsPolicy)
			}
			if opts.EnableHSTS || (opts.AutoHSTS && r.TLS != nil) {
				h.Set("Strict-Transport-Security", hsts)
			}
			next.ServeHTTP(w, r)
		})
	}
}

func defaultString(v, fallback string) string {
	if v == "" {
		return fallback
	}
	return v
}
