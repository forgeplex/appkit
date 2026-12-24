// Package httpbinding checks HTTP bindings both at generation and registration.
// It has no dependency on a parser, domain, database or authentication provider.
package httpbinding

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

var (
	pathTemplate = regexp.MustCompile(`^/([a-z][a-z0-9_-]*|\{id\})(/([a-z][a-z0-9_-]*|\{id\}))*$`)
	field        = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z][a-z0-9]*)*$`)
)

// Validate checks the host side before the domain has registered its service.
func Validate(method, path string, bind map[string]string) error {
	if !slices.Contains([]string{"GET", "POST", "PUT", "PATCH", "DELETE"}, method) || !pathTemplate.MatchString(path) || strings.Count(path, "{id}") > 1 {
		return fmt.Errorf("unsupported HTTP template %q", method+" "+path)
	}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(bind)) {
		src := bind[name]
		loc, key, _ := strings.Cut(src, ".")
		if !field.MatchString(name) || !field.MatchString(key) || seen[src] {
			return fmt.Errorf("invalid or duplicate binding for %s", name)
		}
		seen[src] = true
		switch loc {
		case "principal":
			if key != "user_id" && key != "tenant_id" {
				return fmt.Errorf("unknown trusted source %s", src)
			}
		case "path":
			if src != "path.id" {
				return fmt.Errorf("only path.id is supported")
			}
		case "body":
			if method == "GET" || method == "DELETE" {
				return fmt.Errorf("%s does not accept a body", method)
			}
		case "query":
		default:
			return fmt.Errorf("invalid source for %s", name)
		}
	}
	if strings.Contains(path, "{id}") != seen["path.id"] {
		return fmt.Errorf("bind path.id exactly once for {id}")
	}
	return nil
}

// Check joins the binding to the domain's exact permission and input set.
// The ceiling is separately configured, never inferred from exposed routes.
func Check(method, path string, bind map[string]string, ceiling []string, canonical, permission string, inputs map[string]string) error {
	if err := Validate(method, path, bind); err != nil {
		return err
	}
	if permission == "" || !slices.Contains(ceiling, permission) {
		return fmt.Errorf("permission %q outside approved scope", permission)
	}
	if method != canonical && !(canonical == "GET" && method == "POST") {
		return fmt.Errorf("expected %s for this operation", canonical)
	}
	if len(inputs) != len(bind) {
		return fmt.Errorf("bind every declared input exactly once")
	}
	for _, name := range slices.Sorted(maps.Keys(inputs)) {
		src := bind[name]
		if src == "" {
			return fmt.Errorf("missing binding for %s", name)
		}
		if strings.HasPrefix(inputs[name], "body.") && !strings.HasPrefix(src, "body.") {
			return fmt.Errorf("%s must stay in body", name)
		}
		if inputs[name] == "path.id" && src != "path.id" && !strings.HasPrefix(src, "principal.") && !(canonical == "GET" && method == "POST" && src == "body.id") {
			return fmt.Errorf("invalid object identifier source for %s", name)
		}
	}
	return nil
}

// Resolve runs both when a host is compared with a domain and when independently
// built modules meet at registration. Never infer an identity from client input.
func Resolve(method, pattern string, bind map[string]string, infer bool, ceiling []string, canonical, permission string, inputs map[string]string) (map[string]string, error) {
	out, err := BindInputs(method, pattern, bind, infer, inputs)
	if err != nil {
		return nil, err
	}
	if err := Check(method, pattern, out, ceiling, canonical, permission, inputs); err != nil {
		return nil, err
	}
	return out, nil
}

// BindInputs expands the common DSL field syntax before checking the
// selected transport. Trusted identity fields always need explicit bindings.
func BindInputs(method, pattern string, bind map[string]string, infer bool, inputs map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(inputs))
	maps.Copy(out, bind)
	if infer {
		for _, field := range slices.Sorted(maps.Keys(inputs)) {
			if _, explicit := out[field]; explicit {
				continue
			}
			switch field {
			case "tenant", "tenant_id", "user_id", "actor_id", "principal_id":
				return nil, fmt.Errorf("bind trusted field %s explicitly", field)
			}
			switch {
			case field == "id" && strings.Contains(pattern, "{id}"):
				out[field] = "path.id"
			case method == "GET" || method == "DELETE" || inputs[field] == "query."+field && (field == "cursor" || field == "limit" || field == "page"):
				out[field] = "query." + field
			default:
				out[field] = "body." + field
			}
		}
	}
	return out, nil
}
