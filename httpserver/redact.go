package httpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"
)

var defaultSensitiveQueryKeysList = []string{
	"access_token",
	"api_key",
	"assertion",
	"client_secret",
	"code",
	"code_verifier",
	"id_token",
	"id_token_hint",
	"nonce",
	"password",
	"refresh_token",
	"secret",
	"state",
	"token",
}

var defaultSensitiveQueryKeySet = func() map[string]struct{} {
	m := make(map[string]struct{}, len(defaultSensitiveQueryKeysList))
	for _, k := range defaultSensitiveQueryKeysList {
		m[k] = struct{}{}
	}
	return m
}()

// DefaultSensitiveQueryKeys 返回 RedactQuery 默认脱敏的查询参数名列表副本。
func DefaultSensitiveQueryKeys() []string {
	return slices.Clone(defaultSensitiveQueryKeysList)
}

// RedactQuery 对原始 URL 查询串（r.URL.RawQuery）中的敏感参数值做不可逆短指纹脱敏，
// 输出形如 "fp:<8位十六进制>"，既避免凭据明文落盘，又保留跨日志行关联同一凭据的能力。
//
// 内置敏感参数覆盖常见 OAuth/OIDC 与 API 凭据（code、code_verifier、token、
// access_token、refresh_token、id_token、id_token_hint、client_secret、password、
// secret、api_key、state、nonce、assertion）。额外传入的 sensitiveKeys 会以大小写
// 不敏感的方式叠加到默认集合上，不会削弱内置保护。
//
// 按原始查询串分段解析而非直接依赖 url.ParseQuery 的整体成功，保证即使查询串里
// 混入非法百分号转义也不会退回原串导致敏感值泄漏。
func RedactQuery(rawQuery string, sensitiveKeys ...string) string {
	if rawQuery == "" {
		return ""
	}
	extra := buildSensitiveKeySet(sensitiveKeys)
	return redactRawQuery(rawQuery, extra)
}

func buildSensitiveKeySet(extra []string) map[string]struct{} {
	if len(extra) == 0 {
		return nil
	}
	m := make(map[string]struct{}, len(extra))
	for _, k := range extra {
		if norm := strings.ToLower(strings.TrimSpace(k)); norm != "" {
			m[norm] = struct{}{}
		}
	}
	return m
}

func isSensitiveQueryKey(key string, extra map[string]struct{}) bool {
	low := strings.ToLower(key)
	if _, ok := defaultSensitiveQueryKeySet[low]; ok {
		return true
	}
	if len(extra) > 0 {
		if _, ok := extra[low]; ok {
			return true
		}
	}
	return false
}

func redactRawQuery(rawQuery string, extra map[string]struct{}) string {
	segments := strings.Split(rawQuery, "&")
	parts := make([]string, 0, len(segments))
	for _, seg := range segments {
		if seg == "" {
			continue
		}
		rawKey, rawVal, hasEq := strings.Cut(seg, "=")
		key, err := url.QueryUnescape(rawKey)
		if err != nil {
			key = rawKey
		}

		if isSensitiveQueryKey(key, extra) || isSensitiveQueryKey(rawKey, extra) {
			if !hasEq {
				parts = append(parts, key)
				continue
			}
			val, err := url.QueryUnescape(rawVal)
			if err != nil {
				val = rawVal
			}
			parts = append(parts, key+"="+queryFingerprint(val))
			continue
		}

		if !hasEq {
			parts = append(parts, key)
			continue
		}
		val, err := url.QueryUnescape(rawVal)
		if err != nil {
			val = rawVal
		}
		parts = append(parts, key+"="+val)
	}
	return strings.Join(parts, "&")
}

// queryFingerprint 返回值的 SHA-256 前 8 位十六进制（带 fp: 前缀），空值保持空串。
func queryFingerprint(v string) string {
	if v == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(v))
	return "fp:" + hex.EncodeToString(sum[:4])
}
