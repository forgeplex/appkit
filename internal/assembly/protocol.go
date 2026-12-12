package assembly

import (
	"cmp"
	"fmt"
	"go/token"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// A protocol describes a typed wire adapter whose payload cannot be expressed
// as scalar fields. Adapters supply handlers only. Route selection, the access
// decision and all calls to Registry.Mount* stay in generated code.
type protocol struct {
	Unless string    `yaml:"unless"`
	Name   string    `yaml:"name"`
	Routes []binding `yaml:"routes"`
	When   string    `yaml:"when"`
}
type binding struct {
	Pattern    string `yaml:"pattern"`
	Public     bool   `yaml:"public"`
	Permission string `yaml:"permission"`
	Internal   bool   `yaml:"internal"`
	Scheme     string `yaml:"scheme"`
	Policy     string `yaml:"policy"`
}

func (b binding) Access() string {
	switch {
	case b.Public:
		return "public"
	case b.Internal:
		return "internal"
	case b.Scheme != "":
		return "scheme " + b.Scheme + " policy " + b.Policy
	default:
		return b.Permission
	}
}

var routeName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._:-]*$`)
var routePattern = regexp.MustCompile(`^((GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) )?/[a-zA-Z0-9_./{}:-]+$`)

func (b binding) validate() error {
	if !routePattern.MatchString(b.Pattern) || strings.Contains(b.Pattern, "//") || strings.Contains(b.Pattern, "..") || (!strings.Contains(b.Pattern, " ") && !b.Internal) {
		return fmt.Errorf("invalid protocol route %q", b.Pattern)
	}
	kinds := 0
	for _, present := range []bool{b.Public, b.Internal, b.Permission != "", b.Scheme != "" || b.Policy != ""} {
		if present {
			kinds++
		}
	}
	if kinds != 1 || (b.Permission != "" && !routeName.MatchString(b.Permission)) || ((b.Scheme != "" || b.Policy != "") && (!routeName.MatchString(b.Scheme) || !routeName.MatchString(b.Policy))) {
		return fmt.Errorf("%q needs one explicit access policy", b.Pattern)
	}
	return nil
}

func checkProtocols(p *manifest.Project, groups []protocol, ops []operation) (err error) {
	if len(groups) == 0 {
		return nil
	}
	if !p.Postgres {
		return fmt.Errorf("typed protocol adapters require a PostgreSQL domain")
	}
	// net/http itself defines conflict and wildcard semantics. Every pattern is
	// compiled before rendering, even when a deployment can disable a callback.
	mux := http.NewServeMux()
	defer func() {
		if problem := recover(); problem != nil {
			err = fmt.Errorf("conflicting or invalid HTTP pattern: %v", problem)
		}
	}()
	names := map[string]bool{}
	for _, o := range ops {
		names[strings.ToLower(o.Name)] = true
		mux.Handle(o.Pattern(), http.NotFoundHandler())
	}
	for _, group := range groups {
		name := strings.ToLower(group.Name)
		if !opName.MatchString(group.Name) || names[name] || len(group.Routes) == 0 || len(group.Name) > 96 {
			return fmt.Errorf("invalid or duplicate protocol %q", group.Name)
		}
		names[name] = true
		if group.Unless != "" && (group.When != "" || !token.IsExported(group.Unless) || !opName.MatchString(group.Unless)) {
			return fmt.Errorf("invalid exclusion option %q", group.Unless)
		}
		if group.When != "" && (!token.IsExported(group.When) || !opName.MatchString(group.When)) {
			return fmt.Errorf("invalid callback option %q", group.When)
		}
		for _, b := range group.Routes {
			if err := b.validate(); err != nil {
				return err
			}
			if group.When != "" && b.Scheme == "" {
				return fmt.Errorf("%s: only a signed callback can be conditional", b.Pattern)
			}
			mux.Handle(b.Pattern, http.NotFoundHandler())
		}
		slices.SortFunc(group.Routes, func(a, b binding) int { return cmp.Compare(a.Pattern, b.Pattern) })
	}
	slices.SortFunc(groups, func(a, b protocol) int { return cmp.Compare(a.Name, b.Name) })
	return nil
}
