package gen

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/forgeplex/appkit/internal/httpbinding"
)

type HTTPSet struct {
	Version  int
	Audience string
	Auth     string
	Routes   []HTTPRoute
}
type HTTPRoute struct {
	Operation string
	Method    string
	Path      string
	Bind      map[string]string
	Location  string `yaml:"-"`
}

// ParseHTTP validates one independently deployed target. The same pattern
// in another target is unrelated, even when both use the same domain.
func ParseHTTP(path string, data []byte) (set HTTPSet, err error) {
	tree, err := decodeDSL(path, data, &set)
	if err != nil {
		return HTTPSet{}, err
	}
	if set.Version != 1 || set.Audience != "user" || set.Auth == "" || len(set.Routes) == 0 {
		return HTTPSet{}, fmt.Errorf("%s: expected version 1, user audience, session policy and routes", path)
	}
	nodes := child(tree, "routes")
	seen := map[string]string{}
	mux := http.NewServeMux()
	for i := range set.Routes {
		r := &set.Routes[i]
		n := nodes.Content[i]
		r.Location = fmt.Sprintf("%s:%d:%d", path, n.Line, n.Column)
		domain, op, _ := strings.Cut(r.Operation, ".")
		if !rePackage.MatchString(domain) || !ValidOperationName(op) {
			return HTTPSet{}, fmt.Errorf("%s: expected domain.Operation", r.Location)
		}
		if prev := seen[r.Operation]; prev != "" {
			return HTTPSet{}, fmt.Errorf("%s: repeated operation %s at %s", r.Location, r.Operation, prev)
		}
		seen[r.Operation] = r.Location
		if err := httpbinding.Validate(r.Method, r.Path, r.Bind); err != nil {
			return HTTPSet{}, fmt.Errorf("%s: %s: %w", r.Location, r.Operation, err)
		}
		if err := checkPattern(mux, r.Method+" "+r.Path); err != nil {
			return HTTPSet{}, fmt.Errorf("%s: %w", r.Location, err)
		}
	}
	return set, nil
}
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
	o, ok := domains[r.Operation]
	if !ok || o.Declaration == nil {
		return fmt.Errorf("%s: unknown operation %s", r.Location, r.Operation)
	}
	if err := httpbinding.Check(r.Method, r.Path, r.Bind, ceiling, o.Method, o.Permission, o.Input); err != nil {
		return fmt.Errorf("%s: %s declared at %s: %w", r.Location, r.Operation, o.Declaration.Location, err)
	}
	return nil
}
