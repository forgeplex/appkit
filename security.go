package appkit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/delegation"
)

// SecurityMode 声明进程 HTTP 面的身份边界。零值不是安全模式：每个会监听
// HTTP 的 App 都必须显式选择，避免漏配时退化为匿名服务。
type SecurityMode string

const (
	SecurityUnspecified     SecurityMode = ""
	SecurityDisabled        SecurityMode = "disabled"
	SecurityUserFacing      SecurityMode = "user_facing"
	SecurityInternalService SecurityMode = "internal_service"
	SecurityMixed           SecurityMode = "mixed"
)

// Security 设置 HTTP 安全模式。SecurityDisabled 只用于 dev/test；bootstrap
// 会结合 env 强制这一限制。直接构造 App 的调用方也必须显式选择模式。
func Security(mode SecurityMode) Option {
	return func(c *appConfig) { c.securityMode = mode }
}

func validateSecurityMode(mode SecurityMode) error {
	switch mode {
	case SecurityDisabled, SecurityUserFacing, SecurityInternalService, SecurityMixed:
		return nil
	case SecurityUnspecified:
		return errors.New("appkit: 未声明 HTTP 安全模式——请显式注入 appkit.Security；仅 dev/test 可选择 SecurityDisabled")
	default:
		return fmt.Errorf("appkit: 未知 HTTP 安全模式 %q", mode)
	}
}

type routeSecurity string

const (
	routePublic          routeSecurity = "public"
	routeAuthenticated   routeSecurity = "authenticated"
	routePermission      routeSecurity = "permission"
	routeInternalService routeSecurity = "internal_service"
	routeAuthScheme      routeSecurity = "auth_scheme"
)

// ServicePrincipal 是验签后的服务身份与委托快照。只有服务凭证验证中间件应
// 注入它；网络输入本身永远不能直接构造可信 principal。
//
// TenantID/MerchantID 是服务凭证中已签名且已授权的委托范围，不是 unsigned
// X-Tenant-Id/X-Merchant-Id 请求头。authn.ServiceVerifier 验证服务 JWT 后
// 注入本结构；具体业务权限仍由路由与服务实现判定。
type ServicePrincipal struct {
	// OperationPermissions is assigned by the recipient after scope verification.
	// It applies to generated service operations and permission-bound tenant RPCs.
	OperationPermissions []string
	Subject              string
	Issuer               string
	Audience             []string
	KeyID                string
	IssuedAt             time.Time
	ExpiresAt            time.Time
	TenantID             string
	MerchantID           string
}

type servicePrincipalKey struct{}

type identityExpiryKey struct{}

type untrustedIdentityHeadersKey struct{}

// UntrustedIdentityHeadersFrom 返回严格 HTTP 边界剥离的原始身份头副本。
// 这些值始终不可信，只供服务验签器拒绝 header 与签名声明冲突，绝不能据此
// 授予身份或租户权限。只保存 tenant/caller/merchant，既不包含
// 凭证，也不穿过 contract 的 ctx 防火墙。返回值可修改，不会改变边界快照。
func UntrustedIdentityHeadersFrom(ctx context.Context) http.Header {
	h, _ := ctx.Value(untrustedIdentityHeadersKey{}).(http.Header)
	return h.Clone()
}

// WithServicePrincipal 把已验证的服务身份放进 ctx。正常路径仅供服务凭证
// 验证中间件使用；测试可用它构造授权场景。
func WithServicePrincipal(ctx context.Context, p ServicePrincipal) context.Context {
	p.Audience = slices.Clone(p.Audience)
	p.OperationPermissions = slices.Clone(p.OperationPermissions)
	ctx = context.WithValue(ctx, servicePrincipalKey{}, p)
	return delegation.BindRPC(ctx, authorizeRPC)
}

// ServicePrincipalFrom 读取已验证服务身份。Subject 为空视为未认证。
func ServicePrincipalFrom(ctx context.Context) (ServicePrincipal, bool) {
	p, ok := ctx.Value(servicePrincipalKey{}).(ServicePrincipal)
	p.Audience = slices.Clone(p.Audience)
	p.OperationPermissions = slices.Clone(p.OperationPermissions)
	return p, ok && p.Subject != ""
}

// RequireVerifiedTenant 校验当前请求已具备非空用户身份且与 callctx 租户严格一致。
func RequireVerifiedTenant(ctx context.Context) error {
	actor, ok := ActorFrom(ctx)
	tenant := callctx.From(ctx).TenantID
	if !ok || actor.UserID == "" || strings.TrimSpace(tenant) == "" || tenant != actor.TenantID {
		return apperr.PermissionDenied("verified tenant required")
	}
	return nil
}

// CheckUserScope 校验普通用户作用域（用于 handshake/dispatch），拒绝 API/服务主体与继承事务。
func CheckUserScope(ctx context.Context, platform bool, perm string, inTx, readsAllTenants bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	actor, ok := ActorFrom(ctx)
	tenant := callctx.From(ctx).TenantID
	_, api := AuthPrincipalFrom(ctx)
	_, service := ServicePrincipalFrom(ctx)
	tenantMismatch := strings.TrimSpace(tenant) == ""
	if platform {
		tenantMismatch = tenant != ""
	}
	if !ok || api || service || strings.TrimSpace(actor.UserID) == "" || actor.TenantID != tenant ||
		tenantMismatch || inTx || readsAllTenants || !Check(ctx, perm) {
		return apperr.PermissionDenied("verified user scope required")
	}
	return nil
}

// CheckPlatformScope 校验平台无租户主体及权限。
func CheckPlatformScope(ctx context.Context, perm, scopePerm string, inTx, readsAllTenants bool) error {
	actor, ok := ActorFrom(ctx)
	if !ok || strings.TrimSpace(actor.UserID) == "" || actor.TenantID != "" || callctx.From(ctx).TenantID != "" ||
		inTx || readsAllTenants || !Check(ctx, perm) || (scopePerm != "" && !Check(ctx, scopePerm)) {
		return apperr.PermissionDenied("platform scope required")
	}
	return nil
}

// CheckCommandScope 校验带代办/共享表额外权限的命令作用域。
func CheckCommandScope(ctx context.Context, perm, scopePerm string, needScopePerm, inTx, readsAllTenants bool) error {
	actor, ok := ActorFrom(ctx)
	tenant := callctx.From(ctx).TenantID
	if inTx || readsAllTenants || !ok || strings.TrimSpace(actor.UserID) == "" ||
		strings.TrimSpace(tenant) == "" || actor.TenantID != tenant ||
		!Check(ctx, perm) || (needScopePerm && !Check(ctx, scopePerm)) {
		return apperr.PermissionDenied("command scope denied")
	}
	return nil
}

// ValidateTenantOwner 校验对象归属租户主键合法且不与已固定租户冲突。
func ValidateTenantOwner(owner, pinned string) error {
	if owner == "" || owner == "00000000-0000-0000-0000-000000000000" ||
		strings.TrimSpace(owner) != owner || !utf8.ValidString(owner) ||
		strings.ContainsRune(owner, 0) || (pinned != "" && pinned != owner) {
		return apperr.PermissionDenied("invalid tenant command scope")
	}
	return nil
}

// RunGuardedWrite 在外部同步守卫回调内只执行一次受管写事务，防止漏调或重入。
func RunGuardedWrite(ctx context.Context, guard func(func() error) error, write func() error) (guardErr error) {
	var mu sync.Mutex
	open := true
	var result error = apperr.Unavailable(nil)
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		open = false
		if guardErr == nil {
			guardErr = result
		}
	}()
	return guard(func() error {
		if !mu.TryLock() {
			return apperr.Unavailable(nil)
		}
		defer mu.Unlock()
		if !open {
			return apperr.Unavailable(nil)
		}
		open = false
		if e := ctx.Err(); e != nil {
			result = e
		} else {
			result = write()
		}
		return result
	})
}

// WithIdentityExpiry records an expiry from a successfully verified user
// credential without widening Actor's public struct. Only trusted authentication
// middleware should call it; network headers and request bodies are never sources.
func WithIdentityExpiry(ctx context.Context, expiresAt time.Time) context.Context {
	return context.WithValue(ctx, identityExpiryKey{}, expiresAt)
}

// IdentityExpiryFrom returns the expiry attached by trusted user authentication
// middleware. Service credentials carry ExpiresAt on ServicePrincipal instead.
func IdentityExpiryFrom(ctx context.Context) (time.Time, bool) {
	expiresAt, ok := ctx.Value(identityExpiryKey{}).(time.Time)
	return expiresAt, ok && !expiresAt.IsZero()
}

// MountPublic 挂载无需身份的公开路由。公开是显式安全决策，不是“忘了包
// 鉴权”的默认结果。
func (r *Registry) MountPublic(pattern string, h http.Handler) {
	r.mount(pattern, h, routePublic, "")
}

// MountAuthenticated 挂载只要求有效用户身份、无需具体权限码的路由。
func (r *Registry) MountAuthenticated(pattern string, h http.Handler) {
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	r.mount(pattern, requireUser(h), routeAuthenticated, "")
}

// MountPermission 挂载要求指定权限码的用户路由；code 必须已由某模块声明。
func (r *Registry) MountPermission(pattern, code string, h http.Handler) {
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	r.mount(pattern, r.Require(code, h), routePermission, code)
}

// MountInternalService 挂载只接受已验证服务身份的内部路由。
func (r *Registry) MountInternalService(pattern string, h http.Handler) {
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	r.mount(pattern, requireService(h), routeInternalService, "")
}

func requireUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		actor, ok := ActorFrom(req.Context())
		if !ok || actor.UserID == "" {
			apperr.WriteProblem(w, apperr.Unauthenticated("authentication required"))
			return
		}
		next.ServeHTTP(w, req)
	})
}

func requireService(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, ok := ServicePrincipalFrom(req.Context()); !ok {
			apperr.WriteProblem(w, apperr.Unauthenticated("service authentication required"))
			return
		}
		next.ServeHTTP(w, req)
	})
}

func (r *Registry) validateRouteSecurity(mode SecurityMode, pprof bool) error {
	return r.validateRouteSecurityForSurface("", mode, pprof)
}

func (r *Registry) validateRouteSecurityForSurface(surface string, mode SecurityMode, pprof bool) error {
	if mode == SecurityDisabled {
		return nil
	}
	var problems []string
	for _, m := range r.mounts {
		if m.surface != surface {
			continue
		}
		prefix := fmt.Sprintf("模块 %q 的路由 %q", m.module, m.pattern)
		if surface != "" {
			prefix = fmt.Sprintf("模块 %q 在 Surface %q 的路由 %q", m.module, surface, m.pattern)
		}
		switch {
		case mode == SecurityUserFacing && m.security == routeInternalService:
			problems = append(problems, prefix+" 声明为 InternalService，但当前模式是 user_facing（需要 mixed 或 internal_service）")
		case mode == SecurityInternalService && (m.security == routeAuthenticated || m.security == routePermission):
			problems = append(problems, prefix+" 是用户身份路由，但当前模式是 internal_service（需要 mixed 或 user_facing）")
		case mode == SecurityInternalService && m.security == routeAuthScheme:
			problems = append(problems, prefix+" 是外部 API 鉴权路由（"+m.authScheme+"），但当前模式是 internal_service（需要 mixed 或 user_facing）")
		}
	}
	if pprof && mode == SecurityUserFacing {
		if surface != "" {
			problems = append(problems, fmt.Sprintf("Surface %q 的 pprof 只允许 internal_service/mixed 模式并按 InternalService 保护；user_facing 模式禁止挂载", surface))
		} else {
			problems = append(problems, "pprof 只允许 internal_service/mixed 模式并按 InternalService 保护；user_facing 模式禁止挂载")
		}
	}
	if len(problems) > 0 {
		return errors.New("appkit: HTTP 路由安全配置不完整：\n  " + strings.Join(problems, "\n  "))
	}
	return nil
}

// identityBoundary 是所有严格模式的最外层信任边界：网络请求自带的可信
// ctx 与 unsigned 身份头一律清空，后续验签中间件只能从凭证重建身份。
// RequestID 保留；它用于追踪，不授予数据或调用权限。
func identityBoundary(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		untrusted := make(http.Header)
		for name, values := range req.Header {
			for _, identity := range []string{callctx.HeaderTenantID, callctx.HeaderCaller, "X-Merchant-Id"} {
				if strings.EqualFold(name, identity) {
					key := http.CanonicalHeaderKey(identity)
					untrusted[key] = append(untrusted[key], values...)
				}
			}
		}
		meta := callctx.From(req.Context())
		meta.TenantID = ""
		meta.Caller = ""
		ctx := context.WithValue(callctx.With(req.Context(), meta), untrustedIdentityHeadersKey{}, untrusted)
		// 遮蔽可能由边界外代码带入的主体；后续验签器只能重新注入新值。
		ctx = clearActor(ctx)
		ctx = context.WithValue(ctx, serviceOperationKey{}, false)
		ctx = WithServicePrincipal(ctx, ServicePrincipal{})
		ctx = clearAuthPrincipal(ctx)
		ctx = WithIdentityExpiry(ctx, time.Time{})

		clean := req.Clone(ctx)
		for name := range clean.Header {
			if _, ok := untrusted[http.CanonicalHeaderKey(name)]; ok {
				delete(clean.Header, name)
			}
		}
		next.ServeHTTP(w, clean)
	})
}
