package launch

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/authn"
)

// Configuration uses lists instead of maps keyed by issuer URLs: koanf's dot
// path delimiter must not reinterpret dots inside issuer names or key IDs.
// Only public keys are accepted. Private credentials belong to the caller, not
// the receiving service's Verifier configuration.
type ServiceVerifierConfig struct {
	Audience    string                  `koanf:"audience"`
	MaxTTL      time.Duration           `koanf:"max_ttl"`
	ClockSkew   time.Duration           `koanf:"clock_skew"`
	Issuers     []ServiceIssuerConfig   `koanf:"issuers"`
	Delegations []ServiceDelegationRule `koanf:"delegations"`
}

type ServiceIssuerConfig struct {
	Issuer   string             `koanf:"issuer"`
	Subjects []string           `koanf:"subjects"`
	Keys     []ServiceKeyConfig `koanf:"keys"`
}

type ServiceKeyConfig struct {
	ID        string `koanf:"id"`
	PublicKey string `koanf:"public_key"`
}

type ServiceDelegationRule struct {
	Permissions []string `koanf:"permissions"`
	Issuer      string   `koanf:"issuer"`
	Subject     string   `koanf:"subject"`
	TenantID    string   `koanf:"tenant_id"`
	MerchantID  string   `koanf:"merchant_id"`
}

func validDelegationScopeIdent(id string) error {
	if len(id) > 256 || !utf8.ValidString(id) || strings.IndexFunc(id, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return errors.New("delegation rule contains an invalid scope identifier")
	}
	if strings.ContainsAny(id, "*?[]") {
		return errors.New("delegation rules are exact tuples, not wildcard patterns")
	}
	return nil
}

func (c ServiceVerifierConfig) Verifier() (*authn.ServiceVerifier, error) {
	return c.VerifierWithPolicy(nil)
}

func (c ServiceVerifierConfig) VerifierWithPolicy(overridePolicy authn.ServiceDelegationPolicy) (*authn.ServiceVerifier, error) {
	issuers := make(map[string]authn.ServiceIssuer, len(c.Issuers))
	for _, issuer := range c.Issuers {
		if _, exists := issuers[issuer.Issuer]; exists {
			return nil, errors.New("duplicate service issuer")
		}
		keys := make(map[string]ed25519.PublicKey, len(issuer.Keys))
		for _, key := range issuer.Keys {
			if _, exists := keys[key.ID]; exists {
				return nil, errors.New("duplicate service key ID")
			}
			pub, err := ServicePublicKey(key.PublicKey)
			if err != nil {
				return nil, err
			}
			keys[key.ID] = pub
		}
		issuers[issuer.Issuer] = authn.ServiceIssuer{Keys: keys, Subjects: issuer.Subjects}
	}
	if overridePolicy != nil {
		if len(c.Delegations) > 0 {
			return nil, errors.New("declarative delegations cannot be combined with SecurityOptions.ServiceDelegationAuthorizer")
		}
		return authn.NewServiceVerifier(authn.ServiceVerifierOptions{
			Audience: c.Audience, Issuers: issuers, MaxTTL: c.MaxTTL, ClockSkew: c.ClockSkew, AuthorizeDelegation: overridePolicy,
		})
	}
	type scopeKey struct{ issuer, subject, tenant, merchant string }
	allowed := make(map[scopeKey][]string, len(c.Delegations))
	for _, rule := range c.Delegations {
		issuer, ok := issuers[rule.Issuer]
		if !ok || !slices.Contains(issuer.Subjects, rule.Subject) {
			return nil, errors.New("delegation rule must name a configured issuer and subject")
		}
		for _, id := range []string{rule.TenantID, rule.MerchantID} {
			if err := validDelegationScopeIdent(id); err != nil {
				return nil, err
			}
		}
		if rule.TenantID == "" && rule.MerchantID == "" {
			return nil, errors.New("empty delegation rule is unnecessary; subjects already allow unscoped identity")
		}
		key := scopeKey{rule.Issuer, rule.Subject, rule.TenantID, rule.MerchantID}
		if _, exists := allowed[key]; exists {
			return nil, errors.New("duplicate delegation rule")
		}
		for i, code := range rule.Permissions {
			if code == "" || validDelegationScopeIdent(code) != nil || slices.Contains(rule.Permissions[:i], code) {
				return nil, errors.New("delegation permissions must be unique exact codes")
			}
		}
		allowed[key] = slices.Clone(rule.Permissions)
	}
	policy := func(ctx context.Context, p appkit.ServicePrincipal, scope authn.ServiceDelegation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if scope == (authn.ServiceDelegation{}) {
			return nil
		}
		if _, ok := allowed[scopeKey{p.Issuer, p.Subject, scope.TenantID, scope.MerchantID}]; ok {
			return nil
		}
		return errors.New("service delegation is not in the recipient allowlist")
	}
	return authn.NewServiceVerifier(authn.ServiceVerifierOptions{
		Audience: c.Audience, Issuers: issuers, MaxTTL: c.MaxTTL, ClockSkew: c.ClockSkew, AuthorizeDelegation: policy,
		OperationPermissions: func(p appkit.ServicePrincipal) []string {
			return allowed[scopeKey{p.Issuer, p.Subject, p.TenantID, p.MerchantID}]
		},
	})
}

func ServicePublicKey(raw string) (ed25519.PublicKey, error) {
	return authn.ParseServicePublicKey(raw)
}

// OIDCVerifierConfig 描述声明式的安全用户身份配置（security.oidc），
// 面向 forgeplex/sso 多 Realm JWKS 验签。列表结构避免 koanf 把 issuer URL
// 里的点号拆成嵌套路径。
type OIDCVerifierConfig struct {
	CacheTTL          time.Duration     `koanf:"cache_ttl"`
	MinRefresh        time.Duration     `koanf:"min_refresh"`
	ClockSkew         time.Duration     `koanf:"clock_skew"`
	StepUpACRs        []string          `koanf:"step_up_acrs"`
	AllowInsecureHTTP bool              `koanf:"allow_insecure_http"`
	Realms            []oidcRealmConfig `koanf:"realms"`
}

type oidcRealmConfig struct {
	PublicKeyFile *string `koanf:"public_key_file"`
	Issuer        string  `koanf:"issuer"`
	Audience      string  `koanf:"audience"`
	JWKSURL       string  `koanf:"jwks_url"`
	RequireOrg    bool    `koanf:"require_org"`
}

func (c OIDCVerifierConfig) Verifier(env string) (*authn.OIDCVerifier, error) {
	if env != "dev" && c.AllowInsecureHTTP {
		return nil, fmt.Errorf("非 dev 环境（env=%s）下禁止开启 security.oidc.allow_insecure_http", env)
	}
	realms := make([]authn.OIDCRealm, 0, len(c.Realms))
	for _, r := range c.Realms {
		var keys map[string]crypto.PublicKey
		if r.PublicKeyFile != nil {
			if r.JWKSURL != "" || !r.RequireOrg {
				return nil, errors.New("security.oidc.realms[].public_key_file 要求 require_org 为 true，不能同时指定 jwks_url")
			}
			pub, err := offlineKey(*r.PublicKeyFile)
			if err != nil {
				return nil, err
			}
			keys = map[string]crypto.PublicKey{"default": pub}
		} else if env != "dev" {
			rawURL := strings.TrimSpace(r.JWKSURL)
			if rawURL == "" {
				rawURL = strings.TrimRight(strings.TrimSpace(r.Issuer), "/") + "/.well-known/jwks.json"
			}
			parsed, err := url.Parse(rawURL)
			if err != nil || parsed.Host == "" || parsed.Scheme != "https" {
				return nil, fmt.Errorf("非 dev 环境（env=%s）下 security.oidc.realms[] 的 JWKS 地址 %q 必须使用 https", env, rawURL)
			}
		}
		realms = append(realms, authn.OIDCRealm{
			StaticKeys: keys,
			Issuer:     r.Issuer,
			Audience:   r.Audience,
			JWKSURL:    r.JWKSURL,
			RequireOrg: r.RequireOrg,
		})
	}
	return authn.NewOIDCVerifier(authn.OIDCVerifierOptions{
		Realms:            realms,
		CacheTTL:          c.CacheTTL,
		MinRefresh:        c.MinRefresh,
		ClockSkew:         c.ClockSkew,
		StepUpACRs:        c.StepUpACRs,
		AllowInsecureHTTP: c.AllowInsecureHTTP,
	})
}

// httpSecurityConfig 是 HTTP 身份边界配置。它故意不放进公开的 Base：给
// 已导出结构体增加字段会破坏使用无键字面量的调用方。mode 无默认值，同一
// 镜像以不同 target 部署时必须由运行环境显式选择。
type httpSecurityConfig struct {
	Mode    appkit.SecurityMode    `koanf:"mode"`
	OIDC    *OIDCVerifierConfig    `koanf:"oidc"`
	Service *ServiceVerifierConfig `koanf:"service"`
}

type RuntimeSecurityConfig struct {
	RemovedAuthn map[string]any     `koanf:"authn"`
	Security     httpSecurityConfig `koanf:"security"`
}

// SecurityOptions 是可选的服务身份与用户验签器装配。独立于既有 Options/Base，避免给
// 已导出的结构体增加字段而破坏无键字面量调用方。
type SecurityOptions struct {
	ServiceVerifier *authn.ServiceVerifier
	// ServiceDelegationAuthorizer 可选：为声明式 security.service 注入动态委托授权回调
	// （如按运行期租户目录授权），与静态 delegations 互斥。
	ServiceDelegationAuthorizer authn.ServiceDelegationAuthorizer
	// UserVerifier 用于校验来自 forgeplex/sso 等多 Realm OIDC 提供方的用户访问令牌，
	// 与声明式 security.oidc 互斥。
	UserVerifier *authn.OIDCVerifier
}

func ValidateSecurity(service string, env string, mode appkit.SecurityMode, envPrefix string, migrateOnly bool, security SecurityOptions) error {
	// 迁移专用进程不监听 HTTP，安全模式与凭证配置均不参与。
	if migrateOnly {
		return nil
	}
	switch mode {
	case appkit.SecurityUnspecified:
		if envPrefix == "" {
			return fmt.Errorf("%s: 未配置 security.mode（请在配置文件的 security.mode 配置）；"+
				"必须显式选择 user_facing/internal_service/mixed，只有 env=dev 可选 disabled", service)
		}
		return fmt.Errorf("%s: 未配置 security.mode（配置文件的 security.mode 或环境变量 %s_SECURITY__MODE）；"+
			"必须显式选择 user_facing/internal_service/mixed，只有 env=dev 可选 disabled", service, envPrefix)
	case appkit.SecurityDisabled:
		if env != "dev" {
			return fmt.Errorf("%s: security.mode=disabled 仅允许 env=dev，当前 env=%s", service, env)
		}
		if security.ServiceVerifier != nil || security.UserVerifier != nil {
			return fmt.Errorf("%s: security.mode=disabled 与 ServiceVerifier/UserVerifier 冲突", service)
		}
		return nil
	case appkit.SecurityUserFacing:
		if security.ServiceVerifier != nil {
			return fmt.Errorf("%s: security.mode=user_facing 与 ServiceVerifier 冲突；双身份入口须选择 mixed", service)
		}
		return validateUserSecurity(service, mode, security)
	case appkit.SecurityInternalService, appkit.SecurityMixed:
		if err := security.ServiceVerifier.Validate(); err != nil {
			return fmt.Errorf("%s: security.mode=%s 需要有效的服务身份配置（ServiceVerifier）: %w", service, mode, err)
		}
		if mode == appkit.SecurityMixed {
			return validateUserSecurity(service, mode, security)
		}
		if security.UserVerifier != nil {
			return fmt.Errorf("%s: security.mode=internal_service 与用户验签配置冲突；双身份入口须选择 mixed", service)
		}
		return nil
	default:
		return fmt.Errorf("%s: 未知 security.mode %q（允许 user_facing/internal_service/mixed/disabled）", service, mode)
	}
}

func validateUserSecurity(service string, mode appkit.SecurityMode, security SecurityOptions) error {
	if err := security.UserVerifier.Validate(); err != nil {
		return fmt.Errorf("%s: security.mode=%s 需要有效的 OIDC 用户验签配置（UserVerifier / security.oidc）: %w", service, mode, err)
	}
	return nil
}

func ApplyDeclarativeServiceSecurity(serviceName string, cfg *ServiceVerifierConfig, security *SecurityOptions) error {
	if security.ServiceDelegationAuthorizer != nil {
		if security.ServiceVerifier != nil {
			return fmt.Errorf("%s: SecurityOptions.ServiceDelegationAuthorizer 与 SecurityOptions.ServiceVerifier 不能同时配置", serviceName)
		}
		if cfg == nil {
			return fmt.Errorf("%s: SecurityOptions.ServiceDelegationAuthorizer 需要配合 security.service 配置使用", serviceName)
		}
		sv, err := cfg.VerifierWithPolicy(security.ServiceDelegationAuthorizer.AuthorizeDelegation)
		if err != nil {
			return fmt.Errorf("%s: security.service 配置无效: %w", serviceName, err)
		}
		security.ServiceVerifier = sv
		return nil
	}
	if cfg != nil {
		if security.ServiceVerifier != nil {
			return fmt.Errorf("%s: security.service 与 SecurityOptions.ServiceVerifier 不能同时配置", serviceName)
		}
		sv, err := cfg.Verifier()
		if err != nil {
			return fmt.Errorf("%s: security.service 配置无效: %w", serviceName, err)
		}
		security.ServiceVerifier = sv
	}
	return nil
}
