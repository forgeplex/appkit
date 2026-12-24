package viz

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScanAndLintNamedSurfaces(t *testing.T) {
	tmp := t.TempDir()
	sysDir := filepath.Join(tmp, "sso-demo")
	for _, rel := range []string{"cmd/sso", "internal/authd", "internal/mgmtd"} {
		if err := os.MkdirAll(filepath.Join(sysDir, rel), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(sysDir, "go.mod"), []byte("module github.com/forgeplex/sso-demo\n\ngo 1.25.0\n\nrequire github.com/forgeplex/appkit v0.18.1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysDir, ".appkit.yml"), []byte("version: 2\nkind: system\nsystem: demo\nmodule: github.com/forgeplex/sso-demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mainSrc := `package main

import "github.com/forgeplex/appkit"

func main() {
	_ = appkit.New(nil,
		appkit.Headless(),
		appkit.Surface("authd", ":8081"),
		appkit.Surface("mgmtd", ":8082"),
	)
}
`
	if err := os.WriteFile(filepath.Join(sysDir, "cmd", "sso", "main.go"), []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	authSrc := `package authd

import (
	"net/http"
	"github.com/forgeplex/appkit"
)

const (
	SurfaceName   = "authd"
	SchemeOIDC    = "oidc-client"
	PolicyToken   = "token_issue"
)

var OIDCScheme = appkit.AuthSchemeDecl{
	Name:        SchemeOIDC,
	DisplayName: "OIDC Client Auth",
	Mechanism:   "client_secret_basic",
}

func Policies() []appkit.AuthPolicyDecl {
	return []appkit.AuthPolicyDecl{
		{Scheme: SchemeOIDC, Code: PolicyToken, Name: "Issue Token", Category: "oidc"},
	}
}

func Register(reg *appkit.Registry) {
	// @route OIDC discovery document
	reg.Surface(SurfaceName).MountPublic("GET /.well-known/openid-configuration", http.HandlerFunc(handleDiscovery))
	// @route OAuth token endpoint
	reg.Surface("authd").MountAuthScheme("POST /oauth/token", SchemeOIDC, PolicyToken, http.HandlerFunc(handleToken))
	// @route Same path on authd surface
	reg.Surface("authd").MountPublic("GET /metrics", http.HandlerFunc(handleMetrics))
	// @route Legacy v1 public route on authd
	reg.Surface("authd").MountPublic("GET /v1/legacy", http.HandlerFunc(handleDiscovery))
	// @route Missing policy on authd
	reg.Surface("authd").MountAuthScheme("POST /oauth/revoke", SchemeOIDC, "missing_policy", http.HandlerFunc(handleToken))
}

func handleDiscovery(w http.ResponseWriter, r *http.Request) {}
func handleToken(w http.ResponseWriter, r *http.Request)     {}
func handleMetrics(w http.ResponseWriter, r *http.Request)   {}
`
	if err := os.WriteFile(filepath.Join(sysDir, "internal", "authd", "routes.go"), []byte(authSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	mgmtSrc := `package mgmtd

import (
	"net/http"
	"github.com/forgeplex/appkit"
)

const PermUsersRead = "users:read"

func PermissionCatalog() []appkit.PermissionDecl {
	return []appkit.PermissionDecl{
		{Code: PermUsersRead, Name: "Read Users", Category: "users"},
	}
}

func Register(reg *appkit.Registry) {
	mgmt := reg.Surface("mgmtd")
	mgmt.MountUserProtocol("Download","GET /api/v2/exports/{id}",PermUsersRead,http.HandlerFunc(handleUsers))
	// @route List users
	mgmt.MountPermission("GET /api/v2/users", PermUsersRead, http.HandlerFunc(handleUsers))
	// @route Current operator
	mgmt.MountAuthenticated("GET /api/v2/me", http.HandlerFunc(handleMe))
	// @route Same path on mgmtd surface
	mgmt.MountPublic("GET /metrics", http.HandlerFunc(handleMetrics))
	// @route Internal sync
	mgmt.MountInternalService("POST /internal/sync", http.HandlerFunc(handleSync))
	// @route Undeclared permission on mgmtd
	mgmt.MountPermission("DELETE /api/v2/users/{id}", "users:ghost", http.HandlerFunc(handleUsers))
}

func handleUsers(w http.ResponseWriter, r *http.Request)   {}
func handleMe(w http.ResponseWriter, r *http.Request)      {}
func handleMetrics(w http.ResponseWriter, r *http.Request) {}
func handleSync(w http.ResponseWriter, r *http.Request)    {}
`
	if err := os.WriteFile(filepath.Join(sysDir, "internal", "mgmtd", "routes.go"), []byte(mgmtSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	snap, err := ScanWorkspace(tmp)
	if err != nil {
		t.Fatalf("ScanWorkspace: %v", err)
	}
	if len(snap.Repos) != 1 {
		t.Fatalf("expected 1 repo, got %d", len(snap.Repos))
	}
	repo := snap.Repos[0]

	if snap.Summary.SurfaceCount != 2 {
		t.Fatalf("Summary.SurfaceCount = %d, want 2", snap.Summary.SurfaceCount)
	}
	if len(repo.Surfaces) != 2 {
		t.Fatalf("expected 2 surfaces, got %+v", repo.Surfaces)
	}
	if repo.Surfaces[0].Name != "authd" || repo.Surfaces[0].Addr != ":8081" || repo.Surfaces[0].RouteCount != 5 {
		t.Fatalf("unexpected authd surface info: %+v", repo.Surfaces[0])
	}
	if repo.Surfaces[1].Name != "mgmtd" || repo.Surfaces[1].Addr != ":8082" || repo.Surfaces[1].RouteCount != 6 {
		t.Fatalf("unexpected mgmtd surface info: %+v", repo.Surfaces[1])
	}

	// Both surfaces mounted GET /metrics — must NOT collide or deduplicate!
	var protocol bool
	var metricsSurfaces []string
	ids := map[string]bool{}
	for _, rt := range repo.Routes {
		if ids[rt.ID] {
			t.Fatalf("duplicate RouteInfo.ID %q", rt.ID)
		}
		ids[rt.ID] = true
		if rt.Pattern == "/api/v2/exports/{id}" {
			protocol = rt.Surface == "mgmtd" && rt.Method == "GET" && rt.Security == "permission" && rt.Permission == "users:read"
		}
		if rt.Pattern == "/metrics" {
			metricsSurfaces = append(metricsSurfaces, rt.Surface)
		}
	}
	if !protocol {
		t.Fatal("missing user protocol or permission")
	}
	if len(metricsSurfaces) != 2 {
		t.Fatalf("expected GET /metrics on both authd and mgmtd, got %v", metricsSurfaces)
	}

	rep := BuildUnifiedLintReport(snap, LintOptions{})
	var sawMissingPolicy, sawMissingPerm, sawPublicAPI bool
	for _, iss := range rep.Issues {
		if iss.Rule == "auth-undeclared-policy" && iss.Target == "[authd] POST /oauth/revoke" {
			sawMissingPolicy = true
		}
		if iss.Rule == "perm-undeclared-bound" && iss.Target == "[mgmtd] DELETE /api/v2/users/{id}" {
			sawMissingPerm = true
		}
		if iss.Rule == "route-public-api-path" && iss.Target == "[authd] GET /v1/legacy" {
			sawPublicAPI = true
			if !strings.Contains(iss.Fix, `surface "authd"`) || !strings.Contains(iss.Fix, "@scheme") || strings.Contains(iss.Fix, "MountAuthScheme") {
				t.Fatalf("expected surface-aware fix suggestion, got %q", iss.Fix)
			}
		}
	}
	if !sawMissingPolicy {
		t.Fatalf("expected auth-undeclared-policy on [authd] POST /oauth/revoke, issues=%+v", rep.Issues)
	}
	if !sawMissingPerm {
		t.Fatalf("expected perm-undeclared-bound on [mgmtd] DELETE /api/v2/users/{id}, issues=%+v", rep.Issues)
	}
	if !sawPublicAPI {
		t.Fatalf("expected route-public-api-path on [authd] GET /v1/legacy, issues=%+v", rep.Issues)
	}
}
