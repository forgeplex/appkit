package viz

import (
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/assembly"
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
			declaredBinding: &b, declaredDoc: b.Doc, File: b.Source, Line: b.Line, Input: b.Input, Output: b.Output,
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

// Do not ask for req/res annotations to repeat the resolved wire schema.
func adapterSpec(b *assembly.AdapterBinding) *RouteSpec {
	s := &RouteSpec{RequestType: b.Input, ResponseType: b.Output}
	for _, key := range slices.Sorted(maps.Keys(b.InputFields)) {
		location, name, _ := strings.Cut(b.Bind[key], ".")
		field := adapterField(name, b.InputFields[key])
		switch location {
		case "path":
			s.PathParams = append(s.PathParams, field)
		case "body":
			s.RequestBody = append(s.RequestBody, field)
		case "query":
			s.QueryParams = append(s.QueryParams, field)
		}
	}
	for _, c := range b.Responses {
		item := RouteResponse{Status: c.Status, Kind: c.Kind, Type: c.Type, Open: c.Open, Headers: c.Headers}
		for _, name := range slices.Sorted(maps.Keys(c.Fields)) {
			item.Fields = append(item.Fields, adapterField(name, c.Fields[name]))
		}
		s.Responses = append(s.Responses, item)
	}
	if len(s.Responses) == 1 {
		s.ResponseStatus = s.Responses[0].Status
		s.ResponseBody = s.Responses[0].Fields
	}
	return s
}

func adapterField(name string, r wire.Rule) RouteField {
	f := RouteField{Name: name, Type: "string", Optional: r.Optional, Required: !r.Optional, EnumValues: slices.Clone(r.Enum)}
	switch {
	case r.StringMapBytes > 0:
		f.Type = "map[string]string"
	case r.Items != nil:
		elem := adapterField(name, *r.Items)
		f.Type, f.Children, f.EnumValues = "[]"+elem.Type, elem.Children, elem.EnumValues
	case r.Fields != nil:
		f.Type = "object"
		for _, k := range slices.Sorted(maps.Keys(r.Fields)) {
			f.Children = append(f.Children, adapterField(k, r.Fields[k]))
		}
	}
	return f
}
