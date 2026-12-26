package httpserver

import (
	"context"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
)

// ErrHostTenantNotFound 表示请求 Host 或子域 slug 对应的租户不存在或已停用。
// ResolveBySlug / ResolveByDomain 返回该错误（或 apperr.CodeNotFound）时，
// ResolveHostTenant 会将其规范化为 NOT_FOUND 交给 OnError 处理。
var ErrHostTenantNotFound = errors.New("httpserver: host tenant not found")

// HostTenantInfo 是按 Host / 自定义域名解析出的最小租户标识。
type HostTenantInfo struct {
	TenantID     string
	Slug         string
	Host         string
	CustomDomain bool
	// Extra 可由解析回调携带业务层最小引用（如 RealmID），供 OnResolved 写入
	// 领域 context；httpserver 本身不解释该字段。
	Extra any
}

// HostTenantOrigin 记录本次请求命中租户的归一化主机来源。
type HostTenantOrigin struct {
	TenantID     string
	Slug         string
	Host         string // 小写去空白后的 r.Host（保留端口）
	Scheme       string // 协议名，默认 "https"
	CustomDomain bool   // true 表示经自定义域名命中，false 表示经 {slug}.{BaseDomain} 命中
}

// BaseURL 返回规范化来源 URL（"<scheme>://<host>/"，带尾斜杠）。
// Host 为空时返回空串。
func (o HostTenantOrigin) BaseURL() string {
	if o.Host == "" {
		return ""
	}
	scheme := o.Scheme
	if scheme == "" {
		scheme = "https"
	}
	return scheme + "://" + o.Host + "/"
}

type hostTenantOriginKey struct{}

// WithHostTenantOrigin 把解析后的主机来源写入 context。
func WithHostTenantOrigin(ctx context.Context, origin HostTenantOrigin) context.Context {
	return context.WithValue(ctx, hostTenantOriginKey{}, origin)
}

// HostTenantOriginFrom 读取 ResolveHostTenant 写入的主机来源信息。
func HostTenantOriginFrom(ctx context.Context) (HostTenantOrigin, bool) {
	o, ok := ctx.Value(hostTenantOriginKey{}).(HostTenantOrigin)
	return o, ok && o.Host != ""
}

// HostTenantConfig 配置 ResolveHostTenant 中间件。
type HostTenantConfig struct {
	// BaseDomain 是平台基础域名（如 "sso.example.com" 或 "localhost:8081"）。
	// 当请求 Host 匹配 "{slug}.{BaseDomain}" 时优先调用 ResolveBySlug。
	BaseDomain string

	// Scheme 是 HostTenantOrigin.Scheme 的默认值，留空默认 "https"。
	Scheme string

	// ResolveBySlug 按从子域提取的合法 slug 查找租户。
	// 未找到时返回 ErrHostTenantNotFound（或 apperr.CodeNotFound）。
	ResolveBySlug func(ctx context.Context, slug string) (HostTenantInfo, error)

	// ResolveByDomain 在子域未命中时按去端口后的主机名查找自定义域名租户。
	// 为 nil 时不启用自定义域名解析。
	ResolveByDomain func(ctx context.Context, host string) (HostTenantInfo, error)

	// OnResolved 在租户解析成功、callctx 与 HostTenantOrigin 已写入 ctx 后调用（可选），
	// 供业务层补充日志字段或领域 context（如 RealmID）。
	OnResolved func(ctx context.Context, info HostTenantInfo, origin HostTenantOrigin) context.Context

	// OnError 处理租户解析失败。为 nil 时默认用 apperr.WriteProblem 写出 RFC 9457 响应。
	OnError func(w http.ResponseWriter, r *http.Request, err error)
}

// ResolveHostTenant 从请求 Host 解析租户：先尝试匹配 "{slug}.{BaseDomain}"，
// 未命中时回退到自定义域名查找（若已配置 ResolveByDomain）。
//
// 解析成功后：
//   - 若 info.TenantID 非空，通过 callctx.Merge 写入 callctx.Meta{TenantID}；
//   - 将 HostTenantOrigin 写入 ctx（经 HostTenantOriginFrom 读取）；
//   - 若配置了 OnResolved，调用它继续丰富 ctx。
func ResolveHostTenant(cfg HostTenantConfig) func(http.Handler) http.Handler {
	base := strings.ToLower(strings.TrimSpace(cfg.BaseDomain))
	scheme := strings.ToLower(strings.TrimSpace(cfg.Scheme))
	if scheme == "" {
		scheme = "https"
	}
	onError := cfg.OnError
	if onError == nil {
		onError = func(w http.ResponseWriter, _ *http.Request, err error) {
			apperr.WriteProblem(w, err)
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, hostname, validHost := parseValidHost(r.Host)
			ctx := r.Context()

			var (
				info   HostTenantInfo
				custom bool
				err    error
			)
			if !validHost {
				err = ErrHostTenantNotFound
			} else if slug, ok := TenantSlugFromHost(host, base); ok && cfg.ResolveBySlug != nil {
				info, err = cfg.ResolveBySlug(ctx, slug)
				if err == nil && info.Slug == "" {
					info.Slug = slug
				}
			} else if cfg.ResolveByDomain != nil && hostname != "" {
				info, err = cfg.ResolveByDomain(ctx, hostname)
				custom = err == nil
			} else {
				err = ErrHostTenantNotFound
			}

			if err != nil {
				if errors.Is(err, ErrHostTenantNotFound) && !apperr.Is(err, apperr.CodeNotFound) {
					err = apperr.NotFound("unknown tenant host").WithCause(err)
				}
				onError(w, r, err)
				return
			}

			if info.Host == "" {
				info.Host = host
			}
			info.CustomDomain = info.CustomDomain || custom

			origin := HostTenantOrigin{
				TenantID:     info.TenantID,
				Slug:         info.Slug,
				Host:         host,
				Scheme:       scheme,
				CustomDomain: info.CustomDomain,
			}

			if info.TenantID != "" {
				ctx = callctx.Merge(ctx, callctx.Meta{TenantID: info.TenantID})
			}
			ctx = WithHostTenantOrigin(ctx, origin)
			if cfg.OnResolved != nil {
				ctx = cfg.OnResolved(ctx, info, origin)
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

const (
	minTenantSlugLen = 2
	maxTenantSlugLen = 63
)

// TenantSlugFromHost 从请求 Host 中提取相对于 baseDomain 的单级子域 slug。
//
// 两侧均做小写与去空白归一化；优先直接按含端口形态匹配（如 dev.localhost:8081
// 对 localhost:8081），未命中时再去掉端口重试（兼容反代/配置一侧带端口的情况）。
// 仅当提取出的前缀满足 ValidTenantSlug 时返回 (slug, true)。
func TenantSlugFromHost(host, baseDomain string) (string, bool) {
	canonicalHost, hostname, ok := parseValidHost(host)
	if !ok {
		return "", false
	}
	canonicalBase, baseHostname, ok := parseValidHost(baseDomain)
	if !ok {
		return "", false
	}

	slug, ok := trimDomainSuffix(canonicalHost, canonicalBase)
	if !ok {
		slug, ok = trimDomainSuffix(hostname, baseHostname)
		if !ok {
			return "", false
		}
	}

	if !ValidTenantSlug(slug) {
		return "", false
	}
	return slug, true
}

// ValidTenantSlug 校验 s 是否为合法的单级租户 DNS 标签：
// 长度 2-63，仅含小写 ASCII 字母、数字或连字符，且首尾不能为连字符。
func ValidTenantSlug(s string) bool {
	if len(s) < minTenantSlugLen || len(s) > maxTenantSlugLen {
		return false
	}
	if s[0] == '-' || s[len(s)-1] == '-' {
		return false
	}
	for i := range len(s) {
		ch := s[i]
		isAllowed := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-'
		if !isAllowed {
			return false
		}
	}
	return true
}

func trimDomainSuffix(host, baseDomain string) (string, bool) {
	if baseDomain == "" {
		return "", false
	}
	suffix := "." + baseDomain
	if !strings.HasSuffix(host, suffix) {
		return "", false
	}
	return strings.TrimSuffix(host, suffix), true
}

// parseValidHost validates an HTTP Host header (hostname or hostname:port)
// and rejects malformed ports, userinfo (@), percent-escapes, paths, queries,
// fragments, non-ASCII, or control characters.
func parseValidHost(raw string) (canonicalHost, hostname string, ok bool) {
	host := strings.ToLower(strings.TrimSpace(raw))
	if host == "" {
		return "", "", false
	}
	if strings.ContainsRune(host, ':') {
		h, port, err := net.SplitHostPort(host)
		if err != nil {
			if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
				ip := host[1 : len(host)-1]
				if !strings.ContainsRune(ip, '%') && net.ParseIP(ip) != nil {
					return host, host, true
				}
			}
			return "", "", false
		}
		p, err := strconv.Atoi(port)
		if err != nil || p <= 0 || p > 65535 || strconv.Itoa(p) != port || h == "" {
			return "", "", false
		}
		if strings.ContainsRune(h, ':') {
			if strings.ContainsRune(h, '%') || net.ParseIP(h) == nil {
				return "", "", false
			}
			return host, "[" + h + "]", true
		}
		if !isValidHostname(h) {
			return "", "", false
		}
		return host, h, true
	}
	if !isValidHostname(host) {
		return "", "", false
	}
	return host, host, true
}

func isValidHostname(h string) bool {
	if h == "" {
		return false
	}
	for i := range len(h) {
		ch := h[i]
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '.') {
			return false
		}
	}
	return true
}
