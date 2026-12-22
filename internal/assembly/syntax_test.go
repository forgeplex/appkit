package assembly

import (
	"bytes"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/workspace"
)

func TestSyntaxMigration(t *testing.T) {
	dir := t.TempDir()
	const config = `version: 2
kind: system
system: shop
module: example.test/shop
modules: [{path: example.test/merchant, postgres: true}]
targets:
  - name: shop
    mode: postgres
    http: self
    session: {provider: sessions, policy: selfSession, permissions: ["merchant:profile_read"]}
`
	const old = `version: 1
audience: user
auth: selfSession
routes:
  - operation: merchant.GetMerchantProfile
    method: GET
    path: /v1/me
    bind: {id: principal.tenant_id}
`
	const path = "http/self.appkit"
	write(t, dir, declaration, []byte(config))
	write(t, dir, path, []byte(old))
	if _, err := Plan(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "migrate-syntax") {
		t.Fatal(err)
	}
	preview := func() Migration {
		m, err := PlanSyntaxMigration(t.Context(), dir)
		if err != nil || len(m.Changes) != 1 || m.Digest == "" {
			t.Fatal(m, err)
		}
		return m
	}
	m := preview()
	if data, _, err := required(dir, path); err != nil || string(data) != old {
		t.Fatal("preview wrote files", err)
	}
	write(t, dir, declaration, []byte(config+"# changed\n"))
	if _, err := workspace.Apply(t.Context(), dir, m.Plan); err == nil {
		t.Fatal("applied stale plan")
	}
	next := preview()
	if next.Digest == m.Digest {
		t.Fatal("digest unchanged")
	}
	if _, err := workspace.Apply(t.Context(), dir, next.Plan); err != nil {
		t.Fatal(err)
	}
	if m, err := PlanSyntaxMigration(t.Context(), dir); err != nil || !m.AlreadyApplied {
		t.Fatal(m, err)
	}
	data, _, err := required(dir, path)
	if err != nil || !bytes.Contains(data, []byte("id = principal.tenant_id")) {
		t.Fatal(string(data), err)
	}
	write(t, dir, path, bytes.Replace(data, []byte("@handler"), []byte("@middleware(Quota) @handler"), 1))
	write(t, dir, declaration, []byte(strings.Replace(config, "http: self", "http: self\n    middleware: [Quota]", 1)))
	if _, err := Plan(t.Context(), dir); err == nil || !strings.Contains(err.Error(), "already runs") {
		t.Fatal(err)
	}
}
