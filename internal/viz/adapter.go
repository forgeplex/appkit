package viz

import (
	"go/token"
	"path/filepath"
)

type sitePos struct{ line, column int }
type adapterSites map[sitePos]bool

func physicalSite(pos token.Position) sitePos {
	return sitePos{pos.Line, pos.Column}
}

// Read the same declarations as the generator. Generated code is not a
// second source of routes. A service is a binding group, not a listener:
// the actual listener is chosen at the point of dependency injection.
func adapterRoutes(repo *RepoInfo) (map[string]adapterSites, map[string]bool) {
	files := map[string]adapterSites{}
	generated := map[string]bool{}
	if repo.Declarations == nil {
		return files, generated
	}
	for _, site := range repo.Declarations.MountCandidates {
		if !site.AdapterMount() {
			continue
		}
		if files[site.File] == nil {
			files[site.File] = adapterSites{}
		}
		files[site.File][sitePos{site.Line, site.Column}] = true
	}
	for _, b := range repo.Declarations.Adapters {
		if b.Adapter == "" {
			continue
		}
		generated[b.GeneratedFile()] = true
		method, pattern := splitHTTPPattern(b.Pattern)
		security := "public"
		switch {
		case b.Scheme != "":
			security = "api-auth"
		case b.Permission != "":
			security = "permission"
		case b.Authenticated:
			security = "auth"
		}
		repo.Routes = append(repo.Routes, RouteInfo{
			Repo: repo.Name, Domain: inferRouteDomain(repo, b.Adapter+"/"), Category: repo.Category,
			Group: routePrefixGroup(pattern), Method: method, Pattern: pattern,
			Security: security, AuthScheme: b.Scheme, AuthPolicy: b.Policy, Permission: b.Permission,
			Adapter: b.Adapter, Service: b.Group, Handler: b.Handler, Expose: b.Expose,
			declaredDoc: b.Doc, File: b.Source, Line: b.Line, Input: b.Input, Output: b.Output,
		})
	}
	return files, generated
}

func (r *RouteInfo) handlerDir() string {
	if r.Adapter != "" {
		return r.Adapter
	}
	return filepath.ToSlash(filepath.Dir(r.File))
}
