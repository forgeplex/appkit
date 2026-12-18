package manifest

import (
	"fmt"
	"go/token"
	"slices"
)

// Deployment partitions an embedded system into two mutually connected roles.
// The implicit all role uses every declared module, in declaration order.
type Deployment struct {
	Target  string       `yaml:"target"`
	Modules []RoleModule `yaml:"modules"`
	Clients []RoleClient `yaml:"clients"`
}

type RoleModule struct {
	Path  string `yaml:"path"`
	Field string `yaml:"field"`
	Role  string `yaml:"role"`
}

type RoleClient struct {
	Package string `yaml:"package"`
	Field   string `yaml:"field"`
	Type    string `yaml:"type"`
	Custom  bool   `yaml:"custom"`
}

func (d Deployment) Owner(pkg string) string {
	for _, m := range d.Modules {
		if Under(pkg, m.Path+"/contract") {
			return m.Role
		}
	}
	return ""
}

func (p Project) validateDeployment() error {
	d := p.Deployment
	if d == nil {
		return nil
	}
	t, ok := p.TargetIn("cmd/" + d.Target)
	if !ok || p.Kind != "system" || t.Mode != "embedded" || !slices.Contains(p.Adapters.Composition, "internal/assembly") {
		return fmt.Errorf("deployment requires an embedded target and internal/assembly composition adapter")
	}
	roles := map[string]bool{}
	modules := map[string]bool{}
	fields := map[string]bool{}
	for _, m := range d.Modules {
		declared := slices.ContainsFunc(p.Modules, func(v Module) bool { return v.Path == m.Path })
		if !declared || modules[m.Path] || !commandName.MatchString(m.Role) || m.Role == "all" ||
			!token.IsIdentifier(m.Field) || m.Field == "_" || fields[m.Field] {
			return fmt.Errorf("deployment: invalid or duplicate module %q or field %q", m.Path, m.Field)
		}
		roles[m.Role] = true
		modules[m.Path] = true
		fields[m.Field] = true
	}
	if len(roles) != 2 {
		return fmt.Errorf("deployment requires exactly two peer roles")
	}
	fields = map[string]bool{"options": true}
	bindings := map[string]bool{}
	for _, c := range d.Clients {
		owner := d.Owner(c.Package)
		key := c.Package + "." + c.Type
		declared := slices.ContainsFunc(p.Packages, func(v Package) bool { return v.Path == c.Package })
		if owner == "" || !declared || bindings[key] ||
			!token.IsIdentifier(c.Field) || c.Field == "_" || fields[c.Field] ||
			!token.IsIdentifier(c.Type) || !token.IsExported(c.Type) ||
			(!c.Custom && c.Type != "ServiceV2" && c.Type != "Service") {
			return fmt.Errorf("deployment: invalid or duplicate remote binding %q (%s)", c.Field, key)
		}
		fields[c.Field] = true
		bindings[key] = true
		roles[owner] = false
	}
	for role, missing := range roles {
		if missing {
			return fmt.Errorf("deployment role %q has no peer contract", role)
		}
	}
	return nil
}

func (d Deployment) Roles() map[string]bool {
	roles := map[string]bool{}
	for _, m := range d.Modules {
		roles[m.Role] = true
	}
	return roles
}
