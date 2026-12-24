package gen

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/httpbinding"
	"github.com/forgeplex/appkit/internal/manifest"
)

type HTTPSet struct {
	nativeFields map[string]string
	docs         map[string]fieldDocs
	Constructor  *HandlerConstructor             `yaml:"-"`
	Imports      map[string]string               `yaml:"-"`
	Package      string                          `yaml:"-"`
	Adapter      string                          `yaml:"-"`
	Types        map[string]map[string]wire.Rule `yaml:"-"`
	Version      int
	Audience     string
	Auth         string
	Routes       []HTTPRoute
}
type HTTPRoute struct {
	Service, Handler, Expose, When string   `yaml:"-"`
	Access                         Binding  `yaml:"-"`
	Input                          string   `yaml:"-"`
	Group                          string   `yaml:"-"`
	Doc                            string   `yaml:"-"`
	Infer                          bool     `yaml:"-"`
	Middleware                     []string `yaml:"-"`
	Operation                      string
	Method                         string
	Path                           string
	Bind                           map[string]string
	Location                       string `yaml:"-"`
	Source                         string `yaml:"-"`
	Line                           int    `yaml:"-"`
}

// ParseHTTP validates one independently deployed target. The same pattern
// in another target is unrelated, even when both use the same domain.
func ParseHTTP(path string, data []byte) (HTTPSet, error) {
	return CurrentDSL.ParseHTTP(path, data)
}
func (syntax DSLInput) ParseHTTP(path string, data []byte) (set HTTPSet, err error) {
	src, err := syntax.read(path, data)
	set = src.http
	if err != nil {
		return HTTPSet{}, err
	}
	if set.Adapter != "" {
		return src.adapterSet(path)
	}
	if set.Version != 1 || set.Audience != "user" || set.Auth == "" || len(set.Routes) == 0 {
		return HTTPSet{}, fmt.Errorf("%s: expected version 1, user audience, session policy and routes", path)
	}

	seen := map[string]string{}
	mux := http.NewServeMux()
	for i := range set.Routes {
		r := &set.Routes[i]

		if err := r.checkMiddleware(); err != nil {
			return HTTPSet{}, fmt.Errorf("%s: %w", r.Location, err)
		}
		domain, op, _ := strings.Cut(r.Operation, ".")
		if !rePackage.MatchString(domain) || !ValidOperationName(op) {
			return HTTPSet{}, fmt.Errorf("%s: expected domain.Operation", r.Location)
		}
		if prev := seen[r.Operation]; prev != "" {
			return HTTPSet{}, fmt.Errorf("%s: repeated operation %s at %s", r.Location, r.Operation, prev)
		}
		seen[r.Operation] = r.Location
		candidate := r.Bind
		if r.Infer && strings.Contains(r.Path, "{id}") && !slices.Contains(slices.Collect(maps.Values(candidate)), "path.id") {
			candidate = maps.Clone(r.Bind)
			if _, ok := candidate["id"]; ok {
				return HTTPSet{}, fmt.Errorf("%s: conflicting path.id", r.Location)
			}
			candidate["id"] = "path.id"
		}
		if err := httpbinding.Validate(r.Method, r.Path, candidate); err != nil {
			return HTTPSet{}, fmt.Errorf("%s: %s: %w", r.Location, r.Operation, err)
		}
		if err := checkPattern(mux, r.Method+" "+r.Path); err != nil {
			return HTTPSet{}, fmt.Errorf("%s: %w", r.Location, err)
		}
	}
	return set, nil
}

// CheckPattern validates all routes selected on one listener using the
// same ServeMux grammar as individual declarations.
func (r HTTPRoute) CheckPattern(mux *http.ServeMux) error { return checkPattern(mux, r.Pattern()) }
func checkPattern(mux *http.ServeMux, pattern string) (err error) {
	defer func() {
		if e := recover(); e != nil {
			err = fmt.Errorf("conflicting HTTP route: %v", e)
		}
	}()
	mux.Handle(pattern, http.NotFoundHandler())
	return nil
}

func (r HTTPRoute) Check(domains map[string]Operation, ceiling []string) error {
	_, err := r.Resolve(domains, ceiling)
	return err
}
func (r HTTPRoute) Resolve(domains map[string]Operation, ceiling []string) (HTTPRoute, error) {
	o, ok := domains[r.Operation]
	if !ok || o.Declaration == nil {
		return r, fmt.Errorf("%s: unknown operation %s", r.Location, r.Operation)
	}
	bind, err := httpbinding.Resolve(r.Method, r.Path, r.Bind, r.Infer, ceiling, o.Method, o.Permission, o.Input)
	if err != nil {
		return r, fmt.Errorf("%s: %s declared at %s: %w", r.Location, r.Operation, o.Declaration.Location, err)
	}
	r.Bind = bind
	return r, nil
}

func (r HTTPRoute) checkMiddleware() error {
	seen := map[string]bool{}
	for _, name := range r.Middleware {
		if !manifest.ValidMiddlewareName(name) || seen[name] {
			return fmt.Errorf("invalid or repeated middleware %q", name)
		}
		seen[name] = true
	}
	return nil
}
