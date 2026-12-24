package assembly

import (
	"context"
	"fmt"
	"go/ast"
	"maps"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

type ExportOptions struct {
	Domain, Target, Surface, Role, Kind string
}

// ExportTarget emits one listener. Keep the read lock until all root
// module pins have been loaded from the same manifest and go.{mod,sum}.
func ExportTarget(ctx context.Context, host string, options ExportOptions) ([]byte, error) {
	if options.Domain != "" {
		return nil, fmt.Errorf("-domain export has been removed along with http.default.contract; export domains directly with gen app -dir DOMAIN -export openapi")
	}
	var output []byte
	err := workspace.WithReadLock(ctx, host, func() error {
		h, _, err := readSources(host)
		if err == nil {
			output, err = h.exportHTTP(host, options)
		}
		return err
	})
	return output, err
}

func (h model) exportHTTP(dir string, opt ExportOptions) ([]byte, error) {
	if opt.Kind != "openapi" {
		return nil, fmt.Errorf("expected -export openapi")
	}
	if h.Kind == "domain" {
		if opt.Target != "" || opt.Surface != "" || opt.Role != "" {
			return nil, fmt.Errorf("export a domain with gen app -dir DOMAIN -export openapi")
		}
		doc := gen.HTTPDocument{Name: h.Domain, Domain: true, Local: h.Operations, Protocols: h.Protocols, Invocations: h.packages.invocations}
		if h.DefaultProbe() {
			name := "Liveness"
			if h.Postgres {
				name = "Readiness"
			}
			doc.Protocols = []gen.Protocol{{Name: name, Routes: []gen.Binding{{Public: true, Pattern: "GET /" + h.Domain + "/ping"}}}}
		}
		return doc.Render()
	}
	t, ok := h.TargetIn("cmd/" + opt.Target)
	if !ok || t.Mode == "command" {
		return nil, fmt.Errorf("select an HTTP target with -target NAME")
	}
	if issues := h.handlerProblems(); len(issues) > 0 {
		return nil, fmt.Errorf("%s:%d: %s", issues[0].File, issues[0].Line, issues[0].Message)
	}
	doc := gen.HTTPDocument{Name: t.Name, Surface: opt.Surface, RequestGuard: t.RequestGuard}
	if opt.Role != "" && len(t.ExposurePresets) == 0 {
		return nil, fmt.Errorf("-role requires a target with exposurePresets")
	}
	if len(t.ExposurePresets) > 0 {
		doc.Role = "all"
		if opt.Role != "" && opt.Role != "all" {
			child, ok := t.ExposurePresets[opt.Role]
			if !ok {
				return nil, fmt.Errorf("%s: unknown role %q, cannot infer runtime module selection offline, use all or an explicit exposurePresets key", opt.Target, opt.Role)
			}
			doc.Role = opt.Role
			t, _ = h.TargetIn("cmd/" + child)
		}
	}
	doc.RuntimeSurfaces = len(t.Exposure)+len(h.Project.Exposure) > 0
	for _, handler := range t.Handlers {
		if handler.Surface == opt.Surface {
			doc.Adapters = append(doc.Adapters, h.packages.adapters[handler.Adapter])
		}
	}
	if opt.Surface == "" {
		selected := t.Exposure
		if selected == nil {
			selected = h.Project.Exposure
		}
		if len(selected) > 0 {
			var err error
			doc.Exposure, err = h.publishedOperations(dir, selected)
			if err != nil {
				return nil, err
			}
		}
	}
	return doc.Render()
}

// Older domain roots need not contain the DSL, which may be a separately
// released module. Export only the exact selected registrations and grants,
// without borrowing a schema from a different version or local checkout.
func (h model) publishedOperations(dir string, selected map[string]manifest.HTTPExposure) ([]gen.PublishedOperation, error) {
	pin := h.packages.moduleLoader(dir)
	routes := map[string]gen.PublishedOperation{}
	for _, m := range h.Modules {
		archive, err := pin(m.Path)
		if err != nil {
			return nil, err
		}
		domain, f, err := publishedRegistry(m.Path, "", archive)
		if err != nil {
			return nil, err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 4 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !isIdent(sel.X, "reg") {
				return true
			}
			kind := sel.Sel.Name
			if kind != "MountOperation" && kind != "MountHandshake" && kind != "MountUserProtocol" {
				return true
			}
			key := domain + "." + literalString(call.Args[0])
			policy, ok := selected[key]
			if !ok {
				return false
			}
			pattern, permission := literalString(call.Args[1]), literalString(call.Args[2])
			_, dup := routes[key]
			if kind == "MountHandshake" && (!liveSession(policy) || !strings.HasPrefix(pattern, "POST /") || !strings.HasSuffix(pattern, "/handshake")) {
				err = fmt.Errorf("%s: handshake requires POST .../handshake and a live user session with provider and policy", key)
				return false
			}
			if dup || !strings.Contains(pattern, " /") || (permission == "") != (policy.Audience == "public") || (kind != "MountOperation" && policy.Audience != "user") {
				err = fmt.Errorf("%s: repeated or incompatible published binding", key)
				return false
			}
			routes[key] = gen.PublishedOperation{Name: key, Version: archive.Version, Selection: policy, Native: kind == "MountUserProtocol", Binding: gen.Binding{Pattern: pattern, Permission: permission, Public: policy.Audience == "public", Scheme: policy.Scheme, Policy: policy.Policy}}
			return false
		})
		if err != nil {
			return nil, err
		}
	}
	var out []gen.PublishedOperation
	for _, key := range slices.Sorted(maps.Keys(selected)) {
		r, ok := routes[key]
		if !ok {
			return nil, fmt.Errorf("%s: no selected registration in the pinned domain roots", key)
		}
		out = append(out, r)
	}
	return out, nil
}
