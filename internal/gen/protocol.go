package gen

import (
	"cmp"
	"fmt"
	"go/token"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// A Protocol describes a typed wire adapter whose payload cannot be expressed
// as scalar fields. Adapters supply handlers only. Route selection, the access
// decision and all calls to Registry.Mount* stay in generated code.
type Protocol struct {
	// RPC is a generated import alias, never user-supplied binding metadata.
	RPCSuffix string    `yaml:"-"`
	RPC       string    `yaml:"-"`
	Unless    string    `yaml:"unless"`
	Name      string    `yaml:"name"`
	Routes    []Binding `yaml:"routes"`
	When      string    `yaml:"when"`
}

// Liveness is reserved for the framework-owned, dependency-free 204 probe.
func (p Protocol) Liveness() bool { return p.Name == "Liveness" }

// Readiness checks the domain service before reporting a healthy probe.
func (p Protocol) Readiness() bool { return p.Name == "Readiness" }
func (p Protocol) httpRoute(b Binding) HTTPRoute {
	method, path, _ := strings.Cut(b.Pattern, " ")
	return HTTPRoute{Service: p.Name, Method: method, Path: path, Doc: b.Doc, Access: b, When: p.When}
}

func (p Protocol) Probe() bool { return p.Liveness() || p.Readiness() }

// UserBound protocols have exactly one route and one target selection.
func (p Protocol) UserBound() bool {
	return p.RPC == "" && len(p.Routes) == 1 && p.Routes[0].Permission != ""
}

type Binding struct {
	Responses     []HTTPResponse `yaml:"-"`
	Doc           string         `yaml:"-"`
	Authenticated bool           `yaml:"-"`
	RPCPermission string         `yaml:"-"`
	TenantRPC     bool           `yaml:"-"`
	Pattern       string         `yaml:"pattern"`
	Public        bool           `yaml:"public"`
	Permission    string         `yaml:"permission"`
	Internal      bool           `yaml:"internal"`
	Scheme        string         `yaml:"scheme"`
	Policy        string         `yaml:"policy"`
}

func (b Binding) Access() string {
	switch {
	case b.Authenticated:
		return "authenticated"
	case b.Public:
		return "public"
	case b.TenantRPC && b.RPCPermission != "":
		return "internal tenant permission=" + b.RPCPermission
	case b.TenantRPC:
		return "internal tenant"
	case b.Internal:
		return "internal"
	case b.Scheme != "":
		return "scheme " + b.Scheme + " policy " + b.Policy
	default:
		return b.Permission
	}
}

var routeName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._:-]*$`)
var routePattern = regexp.MustCompile(`^(GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) /[a-zA-Z0-9_./{}:-]+$`)

func (b Binding) validate() error {
	if !routePattern.MatchString(b.Pattern) || strings.Contains(b.Pattern, "//") || strings.Contains(b.Pattern, "..") || strings.HasSuffix(b.Pattern, "/") {
		return fmt.Errorf("invalid protocol route %q: declare an HTTP method and a single path without a trailing slash", b.Pattern)
	}
	return b.validateAccess(false)
}

func (b Binding) validateAccess(local bool) error {
	if b.Internal && local || b.Authenticated && !local {
		return fmt.Errorf("invalid access for %q", b.Pattern)
	}
	kinds := 0
	for _, present := range []bool{b.Authenticated, b.Public, b.Internal, b.Permission != "", b.Scheme != "" || b.Policy != ""} {
		if present {
			kinds++
		}
	}
	if kinds != 1 || (b.Permission != "" && !routeName.MatchString(b.Permission)) || ((b.Scheme != "" || b.Policy != "") && (!routeName.MatchString(b.Scheme) || !routeName.MatchString(b.Policy))) {
		return fmt.Errorf("%q needs one explicit access policy", b.Pattern)
	}
	return nil
}

var probePattern = regexp.MustCompile(`^GET /[a-z][a-z0-9]*/ping$`)

// Keep the generated resource namespace reserved even after an operation
// is removed. Match method and path shape, independent of the adapter name,
// policy and placeholder spelling. RPCs are generated from a separate contract.
func resourcePattern(pattern string) bool {
	_, path, ok := strings.Cut(pattern, " /")
	if !ok {
		return false
	}
	parts := strings.Split(path, "/")
	if len(parts) < 3 {
		return false
	}
	version, collection := parts[1], parts[2]
	// Three-part protocol routes such as /stream/{id}/close have no
	// explicit API version. A leading wildcard alone cannot establish one.
	if len(parts) > 3 && strings.HasPrefix(version, "{") {
		version = "v1"
	}
	if strings.HasPrefix(collection, "{") {
		collection = "items"
	}
	// Reserve the entire collection, including all descendants. Do not
	// duplicate the generated action vocabulary in the protocol validator.
	return resource.MatchString(version + "/" + collection)
}

// CheckProtocols checks the entire route set, including generated internal RPCs.
func CheckProtocols(groups []Protocol, ops []Operation, owner string) (err error) {
	if len(groups) == 0 {
		return nil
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
		if o.Declaration == nil {
			mux.Handle(o.Pattern(), http.NotFoundHandler())
		}
	}
	for _, group := range groups {
		name := strings.ToLower(group.Name)
		if !opName.MatchString(group.Name) || names[name] || len(group.Routes) == 0 || len(group.Name) > 96 {
			return fmt.Errorf("invalid or duplicate protocol %q", group.Name)
		}
		names[name] = true
		if group.Name == "Ping" {
			return fmt.Errorf("Ping 不能绑定手写处理器，请按实际依赖声明 Liveness 或 Readiness")
		}
		if group.Probe() {
			b := group.Routes[0]
			if len(group.Routes) != 1 || !probePattern.MatchString(b.Pattern) || !b.Public ||
				(owner != "" && b.Pattern != "GET /"+owner+"/ping") || group.When != "" ||
				(group.Unless != "" && group.Unless != "Headless") {
				return fmt.Errorf("%s 只允许公开的 GET /<domain>/ping，可由 Headless 关闭", group.Name)
			}
		}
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
			if group.RPC == "" && resourcePattern(b.Pattern) {
				return fmt.Errorf("%s: 受管资源路径不能声明为协议适配器，请使用 operations", b.Pattern)
			}
			if b.Permission != "" && (len(group.Routes) != 1 || group.Unless != "") {
				return fmt.Errorf("%s: permission 协议只允许一条路由，由目标 exposure 控制开放", group.Name)
			}
			if group.When != "" && b.Scheme == "" {
				return fmt.Errorf("%s: only a signed callback can be conditional", b.Pattern)
			}
			mux.Handle(b.Pattern, http.NotFoundHandler())
		}
		slices.SortFunc(group.Routes, func(a, b Binding) int { return cmp.Compare(a.Pattern, b.Pattern) })
	}
	slices.SortFunc(groups, func(a, b Protocol) int { return cmp.Compare(a.Name, b.Name) })
	return nil
}
