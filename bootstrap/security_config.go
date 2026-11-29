package bootstrap

import (
	"context"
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
// the receiving service's verifier configuration.
type serviceVerifierConfig struct {
	Audience             string                           `koanf:"audience"`
	MaxTTL               time.Duration                    `koanf:"max_ttl"`
	ClockSkew            time.Duration                    `koanf:"clock_skew"`
	Issuers              []serviceIssuerConfig            `koanf:"issuers"`
	Delegations          []serviceDelegationRule          `koanf:"delegations"`
	PartitionDelegations []servicePartitionDelegationRule `koanf:"partition_delegations"`
}

type serviceIssuerConfig struct {
	Issuer   string             `koanf:"issuer"`
	Subjects []string           `koanf:"subjects"`
	Keys     []serviceKeyConfig `koanf:"keys"`
}

type serviceKeyConfig struct {
	ID        string `koanf:"id"`
	PublicKey string `koanf:"public_key"`
}

type serviceDelegationRule struct {
	Issuer     string `koanf:"issuer"`
	Subject    string `koanf:"subject"`
	TenantID   string `koanf:"tenant_id"`
	MerchantID string `koanf:"merchant_id"`
	Partition  string `koanf:"partition"`
}

type servicePartitionDelegationRule struct {
	Issuer     string   `koanf:"issuer"`
	Subject    string   `koanf:"subject"`
	Partitions []string `koanf:"partitions"`
}

type partitionDelegationKey struct {
	Issuer    string
	Subject   string
	Partition string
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

func (c serviceVerifierConfig) verifier() (*authn.ServiceVerifier, error) {
	return c.verifierWithPolicy(nil)
}

func (c serviceVerifierConfig) verifierWithPolicy(overridePolicy authn.ServiceDelegationPolicy) (*authn.ServiceVerifier, error) {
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
			pub, err := servicePublicKey(key.PublicKey)
			if err != nil {
				return nil, err
			}
			keys[key.ID] = pub
		}
		issuers[issuer.Issuer] = authn.ServiceIssuer{Keys: keys, Subjects: issuer.Subjects}
	}
	if overridePolicy != nil {
		if len(c.Delegations) > 0 || len(c.PartitionDelegations) > 0 {
			return nil, errors.New("declarative delegations cannot be combined with SecurityOptions.ServiceDelegationAuthorizer")
		}
		return authn.NewServiceVerifier(authn.ServiceVerifierOptions{
			Audience: c.Audience, Issuers: issuers, MaxTTL: c.MaxTTL, ClockSkew: c.ClockSkew, AuthorizeDelegation: overridePolicy,
		})
	}
	allowed := make(map[serviceDelegationRule]struct{}, len(c.Delegations))
	for _, rule := range c.Delegations {
		issuer, ok := issuers[rule.Issuer]
		if !ok || !slices.Contains(issuer.Subjects, rule.Subject) {
			return nil, errors.New("delegation rule must name a configured issuer and subject")
		}
		for _, id := range []string{rule.TenantID, rule.MerchantID, rule.Partition} {
			if err := validDelegationScopeIdent(id); err != nil {
				return nil, err
			}
		}
		if rule.TenantID == "" && rule.MerchantID == "" && rule.Partition == "" {
			return nil, errors.New("empty delegation rule is unnecessary; subjects already allow unscoped identity")
		}
		if _, exists := allowed[rule]; exists {
			return nil, errors.New("duplicate delegation rule")
		}
		allowed[rule] = struct{}{}
	}
	allowedPartitions := make(map[partitionDelegationKey]struct{})
	for _, rule := range c.PartitionDelegations {
		issuer, ok := issuers[rule.Issuer]
		if !ok || !slices.Contains(issuer.Subjects, rule.Subject) {
			return nil, errors.New("partition delegation rule must name a configured issuer and subject")
		}
		if len(rule.Partitions) == 0 {
			return nil, errors.New("partition delegation rule requires at least one partition")
		}
		for _, part := range rule.Partitions {
			if part == "" {
				return nil, errors.New("partition delegation rule partition must not be empty")
			}
			if err := validDelegationScopeIdent(part); err != nil {
				return nil, err
			}
			k := partitionDelegationKey{Issuer: rule.Issuer, Subject: rule.Subject, Partition: part}
			if _, exists := allowedPartitions[k]; exists {
				return nil, errors.New("duplicate partition delegation rule")
			}
			allowedPartitions[k] = struct{}{}
		}
	}
	policy := func(ctx context.Context, p appkit.ServicePrincipal, scope authn.ServiceDelegation) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if scope == (authn.ServiceDelegation{}) {
			return nil
		}
		if _, ok := allowed[serviceDelegationRule{Issuer: p.Issuer, Subject: p.Subject, TenantID: scope.TenantID, MerchantID: scope.MerchantID, Partition: scope.Partition}]; ok {
			return nil
		}
		if scope.MerchantID == "" && scope.Partition != "" {
			if _, ok := allowedPartitions[partitionDelegationKey{Issuer: p.Issuer, Subject: p.Subject, Partition: scope.Partition}]; ok {
				return nil
			}
		}
		return errors.New("service delegation is not in the recipient allowlist")
	}
	return authn.NewServiceVerifier(authn.ServiceVerifierOptions{
		Audience: c.Audience, Issuers: issuers, MaxTTL: c.MaxTTL, ClockSkew: c.ClockSkew, AuthorizeDelegation: policy,
	})
}

func servicePublicKey(raw string) (ed25519.PublicKey, error) {
	return authn.ParseServicePublicKey(raw)
}

// oidcVerifierConfig 描述声明式的安全用户身份配置（security.oidc），
// 面向 forgeplex/sso 多 Realm JWKS 验签。列表结构避免 koanf 把 issuer URL
// 里的点号拆成嵌套路径。
type oidcVerifierConfig struct {
	CacheTTL          time.Duration     `koanf:"cache_ttl"`
	MinRefresh        time.Duration     `koanf:"min_refresh"`
	ClockSkew         time.Duration     `koanf:"clock_skew"`
	StepUpACRs        []string          `koanf:"step_up_acrs"`
	AllowInsecureHTTP bool              `koanf:"allow_insecure_http"`
	Realms            []oidcRealmConfig `koanf:"realms"`
}

type oidcRealmConfig struct {
	Issuer     string `koanf:"issuer"`
	Audience   string `koanf:"audience"`
	Partition  string `koanf:"partition"`
	JWKSURL    string `koanf:"jwks_url"`
	RequireOrg bool   `koanf:"require_org"`
}

func (c oidcVerifierConfig) verifier(env string) (*authn.OIDCVerifier, error) {
	if env != "dev" && c.AllowInsecureHTTP {
		return nil, fmt.Errorf("非 dev 环境（env=%s）下禁止开启 security.oidc.allow_insecure_http", env)
	}
	realms := make([]authn.OIDCRealm, 0, len(c.Realms))
	for _, r := range c.Realms {
		if env != "dev" {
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
			Issuer:     r.Issuer,
			Audience:   r.Audience,
			Partition:  r.Partition,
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
