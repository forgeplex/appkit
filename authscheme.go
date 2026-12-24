package appkit

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"
)

// AuthSchemeDecl 声明一套非 SSO 的外部/API 认证方案（如商户网关 HMAC/Ed25519
// 签名鉴权 "merchant-api"、入站 Webhook 验签 "webhook-sig" 等）。
// 模块在 Register 阶段经 Registry.AuthScheme 注册方案及其实时拦截器，
// 路由经 Registry.MountAuthScheme 绑定到 (scheme, policy)。
type AuthSchemeDecl struct {
	// Name 是方案的全局唯一标识（如 "merchant-api"）。
	Name string
	// DisplayName 是可视化与审计展示名（如 "Merchant Open API"）。
	DisplayName string
	// Mechanism 描述鉴权机制（如 "HMAC-SHA256 / Ed25519 + Replay + IP Allowlist"）。
	Mechanism string
	// Description 补充说明，可空。
	Description string
}

// AuthPolicyDecl 声明某个 AuthScheme 下的具体访问策略（如 "payout_create"）。
// 路由经 MountAuthScheme(pattern, scheme, policy, h) 绑定的 policy 必须已声明，
// 启动期校验 ⊆ 关系（与 MountPermission / PermissionDecl 对称）。
type AuthPolicyDecl struct {
	// Scheme 必须对应某个已声明的 AuthSchemeDecl.Name。
	Scheme string
	// Code 在 Scheme 内唯一（如 "payout_create"）。
	Code string
	// Name 是展示名。
	Name string
	// Category 是策略分组（如 "payout"、"collection"、"issuing"）。
	Category string
	// Description 补充说明，可空。
	Description string
	// Scopes 声明允许的凭证 scope 列表，供审计与文档展示。
	Scopes []string
	// Flags 声明策略安全属性标签（如 "ip-allowlist"、"mtls-optional"、"rate-limit:write"）。
	Flags []string
}

// RouteAuthWrapper 为指定 policy 包裹业务路由 handler，执行验签、防重放、
// IP 白名单、策略校验与主体注入。由 AuthScheme 注册，框架在 buildMux 时
// 自动包裹每条 MountAuthScheme 路由，杜绝“声明了策略却忘了挂中间件”。
type RouteAuthWrapper func(policy string, next http.Handler) http.Handler

// AuthPrincipal 是外部/API 认证方案验签后注入 ctx 的已验证主体。
// 与 Actor / ServicePrincipal 相同：identityBoundary 在严格 HTTP 边界入口
// 强制清空已有主体，网络输入永远无法伪造。
type AuthPrincipal struct {
	Scheme       string
	Policy       string
	SubjectID    string
	TenantID     string
	CredentialID string
	Scopes       []string
}

type authPrincipalKey struct{}

// WithAuthPrincipal 把外部/API 认证验签后的主体放进 ctx。
func WithAuthPrincipal(ctx context.Context, p AuthPrincipal) context.Context {
	p.Scopes = slices.Clone(p.Scopes)
	return context.WithValue(ctx, authPrincipalKey{}, p)
}

// AuthPrincipalFrom 读取外部/API 认证主体；Scheme 或 SubjectID 为空视为未认证。
func AuthPrincipalFrom(ctx context.Context) (AuthPrincipal, bool) {
	p, ok := ctx.Value(authPrincipalKey{}).(AuthPrincipal)
	p.Scopes = slices.Clone(p.Scopes)
	return p, ok && p.Scheme != "" && (p.SubjectID != "" || p.CredentialID != "")
}

func clearAuthPrincipal(ctx context.Context) context.Context {
	return context.WithValue(ctx, authPrincipalKey{}, struct{}{})
}

type authSchemeReg struct {
	decl     AuthSchemeDecl
	module   string
	wrappers map[string]RouteAuthWrapper // keyed by declaring module name
}

type authPolicyKey struct {
	scheme string
	code   string
}

type authPolicyReg struct {
	owners map[string]bool
	decl   AuthPolicyDecl
	module string
}

func normalizeAuthSchemeDecl(d AuthSchemeDecl) AuthSchemeDecl {
	d.Name = strings.TrimSpace(d.Name)
	d.DisplayName = strings.TrimSpace(d.DisplayName)
	d.Mechanism = strings.TrimSpace(d.Mechanism)
	d.Description = strings.TrimSpace(d.Description)
	return d
}

func normalizeAuthPolicyDecl(d AuthPolicyDecl) AuthPolicyDecl {
	d.Scheme = strings.TrimSpace(d.Scheme)
	d.Code = strings.TrimSpace(d.Code)
	d.Name = strings.TrimSpace(d.Name)
	d.Category = strings.TrimSpace(d.Category)
	d.Description = strings.TrimSpace(d.Description)
	d.Scopes = slices.Clone(d.Scopes)
	d.Flags = slices.Clone(d.Flags)
	return d
}

func equalAuthPolicyDecl(a, b AuthPolicyDecl) bool {
	return a.Scheme == b.Scheme &&
		a.Code == b.Code &&
		a.Name == b.Name &&
		a.Category == b.Category &&
		a.Description == b.Description &&
		slices.Equal(a.Scopes, b.Scopes) &&
		slices.Equal(a.Flags, b.Flags)
}

// AuthScheme 在 Register 阶段声明外部/API 认证方案及其路由包装器。
// 同一进程内多个模块（如精简网关同进程装配 collectiongw 与 payoutgw）
// 允许以完全一致的 AuthSchemeDecl 声明同一方案，各自绑定本模块的 wrap；
// 元数据冲突或同模块重复绑定直接 panic。
func (r *Registry) AuthScheme(decl AuthSchemeDecl, wrap RouteAuthWrapper) {
	if r.registered {
		panic(fmt.Sprintf("appkit: 模块 %q 在 Register 阶段之后调用 AuthScheme——"+
			"认证方案声明必须在 Register 阶段完成", r.current))
	}
	if r.httpRestrictions[r.current] != "" {
		return
	}
	decl = normalizeAuthSchemeDecl(decl)
	if decl.Name == "" {
		panic(fmt.Sprintf("appkit: 模块 %q 声明了空 AuthScheme.Name", r.current))
	}
	if wrap == nil {
		panic(fmt.Sprintf("appkit: 模块 %q 为 AuthScheme %q 提供了 nil RouteAuthWrapper", r.current, decl.Name))
	}
	if prev, ok := r.authSchemes[decl.Name]; ok {
		if prev.decl != decl {
			panic(fmt.Sprintf("appkit: AuthScheme %q 元数据冲突（模块 %q 与 %q）——跨模块共享方案声明必须一致",
				decl.Name, prev.module, r.current))
		}
		if _, dup := prev.wrappers[r.current]; dup {
			panic(fmt.Sprintf("appkit: 模块 %q 重复注册 AuthScheme %q 的 RouteAuthWrapper", r.current, decl.Name))
		}
		prev.wrappers[r.current] = wrap
		return
	}
	r.authSchemes[decl.Name] = &authSchemeReg{
		decl:     decl,
		module:   r.current,
		wrappers: map[string]RouteAuthWrapper{r.current: wrap},
	}
}

// AuthPolicies 在 Register 阶段声明外部/API 认证方案下的策略目录。
// 跨模块重复声明完全一致的策略幂等跳过；元数据冲突直接 panic。
func (r *Registry) AuthPolicies(decls ...AuthPolicyDecl) {
	if r.registered {
		panic(fmt.Sprintf("appkit: 模块 %q 在 Register 阶段之后调用 AuthPolicies——"+
			"策略声明必须在 Register 阶段完成", r.current))
	}
	if r.httpRestrictions[r.current] != "" {
		return
	}
	for _, raw := range decls {
		d := normalizeAuthPolicyDecl(raw)
		if d.Scheme == "" {
			panic(fmt.Sprintf("appkit: 模块 %q 声明了空 Scheme 的 AuthPolicyDecl（code=%q）", r.current, d.Code))
		}
		if d.Code == "" {
			panic(fmt.Sprintf("appkit: 模块 %q 为 Scheme %q 声明了空 Code 的 AuthPolicyDecl", r.current, d.Scheme))
		}
		key := authPolicyKey{scheme: d.Scheme, code: d.Code}
		if prev, ok := r.authPolicies[key]; ok {
			if !equalAuthPolicyDecl(prev.decl, d) {
				panic(fmt.Sprintf("appkit: AuthPolicy (%q, %q) 重复声明且定义冲突（模块 %q 与 %q）",
					d.Scheme, d.Code, prev.module, r.current))
			}
			prev.owners[r.current] = true
			continue
		}
		r.authPolicies[key] = authPolicyReg{decl: d, module: r.current, owners: map[string]bool{r.current: true}}
	}
}

// AuthSchemeDecls 返回全部已声明的外部/API 认证方案（按 Name 排序）。
func (r *Registry) AuthSchemeDecls() []AuthSchemeDecl {
	out := make([]AuthSchemeDecl, 0, len(r.authSchemes))
	for _, s := range r.authSchemes {
		out = append(out, s.decl)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// AuthPolicyDecls 返回全部已声明的外部/API 认证策略（按 Scheme、Code 排序）。
func (r *Registry) AuthPolicyDecls() []AuthPolicyDecl {
	out := make([]AuthPolicyDecl, 0, len(r.authPolicies))
	for _, p := range r.authPolicies {
		out = append(out, normalizeAuthPolicyDecl(p.decl))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scheme != out[j].Scheme {
			return out[i].Scheme < out[j].Scheme
		}
		return out[i].Code < out[j].Code
	})
	return out
}

// MountAuthScheme 挂载由声明式外部/API 认证方案保护的路由（例如商户签名 API、
// 入站 Webhook 验签路由）。启动期强制校验 scheme 与 policy 均已声明，并在
// buildMux 阶段自动套用对应方案的 RouteAuthWrapper。
func (r *Registry) MountAuthScheme(pattern, scheme, policy string, h http.Handler) {
	r.mountAuthSchemeOn("", pattern, scheme, policy, h)
}

func (r *Registry) mountAuthSchemeOn(surface, pattern, scheme, policy string, h http.Handler) {
	r.guardWritable(fmt.Sprintf("挂载路由 %q", pattern))
	scheme = strings.TrimSpace(scheme)
	policy = strings.TrimSpace(policy)
	if scheme == "" {
		panic(fmt.Sprintf("appkit: 路由 %q 的 AuthScheme 不能为空", pattern))
	}
	if policy == "" {
		panic(fmt.Sprintf("appkit: 路由 %q 的 AuthPolicy 不能为空", pattern))
	}
	if IsNilHTTPHandler(h) {
		panic(fmt.Sprintf("路由 %q 的 handler 不能为 nil", pattern))
	}
	if r.httpRestrictions[r.current] != "" {
		return
	}
	r.mounts = append(r.mounts, mountReg{
		surface:    surface,
		pattern:    pattern,
		handler:    h,
		module:     r.current,
		security:   routeAuthScheme,
		authScheme: scheme,
		authPolicy: policy,
	})
}

func (r *Registry) resolveAuthWrapper(m mountReg) (RouteAuthWrapper, error) {
	module, scheme := m.module, m.authScheme
	s, ok := r.authSchemes[scheme]
	if !ok {
		return nil, fmt.Errorf("appkit: 模块 %q 绑定了未声明的 AuthScheme %q——请在 Register 阶段用 reg.AuthScheme 声明", module, scheme)
	}
	if m.authProvider != "" {
		w := s.wrappers[m.authProvider]
		if w == nil || !r.authPolicies[authPolicyKey{scheme: scheme, code: m.authPolicy}].owners[m.authProvider] {
			return nil, fmt.Errorf("appkit: API provider %q must declare scheme %q and policy %q", m.authProvider, scheme, m.authPolicy)
		}
		return w, nil
	}
	if w, ok := s.wrappers[module]; ok {
		return w, nil
	}
	if len(s.wrappers) == 1 {
		for _, w := range s.wrappers {
			return w, nil
		}
	}
	mods := make([]string, 0, len(s.wrappers))
	for m := range s.wrappers {
		mods = append(mods, m)
	}
	sort.Strings(mods)
	return nil, fmt.Errorf("appkit: 模块 %q 绑定了 AuthScheme %q，但存在多个不同模块的认证包装器 %v——请为本模块显式注册 AuthScheme 包装器",
		module, scheme, mods)
}

func (r *Registry) validateAuthSchemes() error {
	for key, p := range r.authPolicies {
		if _, ok := r.authSchemes[key.scheme]; !ok {
			return fmt.Errorf("appkit: 模块 %q 声明了策略 %q，但所属 AuthScheme %q 未声明",
				p.module, key.code, key.scheme)
		}
	}
	for _, m := range r.mounts {
		if m.security != routeAuthScheme {
			continue
		}
		routePrefix := fmt.Sprintf("路由 %q", m.pattern)
		if m.surface != "" {
			routePrefix = fmt.Sprintf("Surface %q 路由 %q", m.surface, m.pattern)
		}
		if _, err := r.resolveAuthWrapper(m); err != nil {
			return fmt.Errorf("%s: %w", routePrefix, err)
		}
		if _, ok := r.authPolicies[authPolicyKey{scheme: m.authScheme, code: m.authPolicy}]; !ok {
			return fmt.Errorf("appkit: 模块 %q 的%s绑定了未声明的认证策略 (%q, %q)——请在 Register 阶段用 reg.AuthPolicies 声明",
				m.module, routePrefix, m.authScheme, m.authPolicy)
		}
	}
	return nil
}
