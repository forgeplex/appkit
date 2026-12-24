package gen

import (
	"fmt"
	"net/http"

	"github.com/forgeplex/appkit/contract/wire"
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
	Routes       []HTTPRoute
}

// MCPRoutes returns MCP declarations in source order, including domain exposures.
func (s HTTPSet) MCPRoutes() []HTTPRoute {
	var routes []HTTPRoute
	for _, r := range s.Routes {
		if r.Protocol == "mcp" {
			routes = append(routes, r)
		}
	}
	return routes
}

type HTTPRoute struct {
	Protocol, MCPTool, MCPResource string   `yaml:"-"`
	MCPDesc, MCPMime               string   `yaml:"-"`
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

// ParseHTTP validates one transport adapter HTTP declaration.
func ParseHTTP(path string, data []byte) (HTTPSet, error) {
	return CurrentDSL.ParseHTTP(path, data)
}

func (syntax DSLInput) ParseHTTP(path string, data []byte) (HTTPSet, error) {
	src, err := syntax.read(path, data)
	if err != nil {
		return HTTPSet{}, err
	}
	if src.http.Version == 0 {
		return HTTPSet{}, fmt.Errorf("%s: expected @server(adapter: ...)", path)
	}
	return src.adapterSet(path)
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
