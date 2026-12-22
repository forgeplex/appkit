package assembly

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

type MigrationRoute struct {
	Target, Operation, Pattern, Audience, Provider, Policy, Permission string
	Bind                                                               map[string]string
}

// PlanHostMigration scopes one conversion to a pinned legacy domain checkout
// and a reviewed candidate bundle. Consumers must upgrade the domain dependency
// separately. No identity source or permission is inferred from the URL.
func PlanHostMigration(ctx context.Context, dir, legacy, bundle string) (Migration, error) {
	var result Migration
	candidate, _, err := required(bundle, "domain.appkit")
	if err != nil {
		return result, err
	}
	domain, err := PlanDomainMigration(ctx, legacy, candidate)
	if err != nil {
		return result, err
	}
	if domain.AlreadyApplied {
		return result, fmt.Errorf("use the legacy domain revision to verify the original routes")
	}
	result.Domain, result.Module = domain.Domain, domain.Module
	result.Operations = domain.Operations
	var next model
	content := map[string][]byte{}
	err = workspace.WithReadLock(ctx, bundle, func() error {
		m, files, err := readSources(bundle)
		if err != nil {
			return err
		}
		if m.Kind != "system" || m.Composition || m.Exposure != nil || len(m.Targets) == 0 {
			return fmt.Errorf("expected a system with explicit targets and no composition")
		}
		next = m
		for _, f := range files {
			if !f.Exists {
				continue
			}
			data, state, err := required(bundle, f.Path)
			if err != nil {
				return err
			}
			if state != f {
				return fmt.Errorf("%s changed while preparing the candidate", f.Path)
			}
			content[f.Path] = data
		}
		return nil
	})
	if err != nil {
		return Migration{}, err
	}
	err = workspace.WithReadLock(ctx, dir, func() error {
		tree, err := workspace.CaptureDirectory(dir, "http")
		if err != nil {
			return err
		}
		old, files, err := readSources(dir)
		if err != nil {
			return err
		}
		if old.Kind != "system" || old.Composition || old.Exposure != nil || len(old.Targets) != len(next.Targets) {
			return fmt.Errorf("%s: incompatible system targets", declaration)
		}
		if !slices.ContainsFunc(old.Project.Modules, func(m manifest.Module) bool { return m.Path == domain.Module }) {
			return fmt.Errorf("%s: dependency %s not declared", declaration, domain.Module)
		}
		result.AlreadyApplied = reflect.DeepEqual(old.Project, next.Project)
		if !result.AlreadyApplied {
			if err := result.compareTargets(old.Project, next, domain.Domain); err != nil {
				return err
			}
		}
		plan, err := hostPlan(dir, old, next, files, tree, content, result.AlreadyApplied)
		if err != nil {
			return err
		}
		result.Plan = plan
		// The workspace transaction updates only the host. Include the validated
		// legacy source, reviewed DSL, use cases and SDK in the approval digest.
		result.Digest = fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("host-migration-v1\x00"+domain.Digest+"\x00"+plan.Digest())))
		for _, c := range plan.Changes() {
			if c.Operation != workspace.OperationAssert {
				result.Changes = append(result.Changes, c)
			}
		}
		return nil
	})
	if err != nil {
		return Migration{}, err
	}
	return result, nil
}

func (r *Migration) compareTargets(old *manifest.Project, next model, domain string) error {
	ops := map[string]MigrationOperation{}
	for _, o := range r.Operations {
		ops[domain+"."+o.Name] = o
	}
	expected := *old
	expected.Targets = slices.Clone(old.Targets)
	for i, t := range old.Targets {
		n := next.Targets[i]
		if t.HTTP != "" || t.Session != nil || t.ExposurePresets != nil {
			return fmt.Errorf("target %s: review presets or existing HTTP sources separately", t.Name)
		}
		if len(t.Exposure) == 0 {
			continue
		}
		set := next.packages.httpSets[t.Name]
		if n.Name != t.Name || n.Session == nil || len(set.Routes) != len(t.Exposure) {
			return fmt.Errorf("target %s: effective operation set changed", t.Name)
		}
		ceiling := map[string]bool{}
		for _, route := range set.Routes {
			if route.Infer {
				return fmt.Errorf("%s: preserve explicit bindings during migration", route.Location)
			}
			if len(route.Middleware) > 0 {
				return fmt.Errorf("%s: add middleware after migration", route.Location)
			}
			prior, ok := t.Exposure[route.Operation]
			op, exists := ops[route.Operation]
			if !ok || !exists || prior.Audience != "user" || prior.Policy == "" || prior.Audience != set.Audience || prior.Provider != n.Session.Provider || prior.Policy != set.Auth {
				return fmt.Errorf("%s: verify target %s operation %s, audience, provider and session policy against existing exposure", route.Location, t.Name, route.Operation)
			}
			if route.Method+" "+route.Path != op.PreviousPattern || !maps.Equal(route.Bind, op.Bind) {
				return fmt.Errorf("%s: %s must preserve %s and original field sources %v", route.Location, route.Operation, op.PreviousPattern, op.Bind)
			}
			ceiling[op.Permission] = true
			r.Routes = append(r.Routes, MigrationRoute{Target: t.Name, Operation: route.Operation, Pattern: op.PreviousPattern, Audience: prior.Audience, Provider: prior.Provider, Policy: prior.Policy, Permission: op.Permission, Bind: route.Bind})
		}
		if len(ceiling) != len(n.Session.Permissions) || slices.ContainsFunc(n.Session.Permissions, func(code string) bool { return !ceiling[code] }) {
			return fmt.Errorf("target %s: expected exact permission ceiling %v", t.Name, slices.Sorted(maps.Keys(ceiling)))
		}
		expected.Targets[i].Exposure = nil
		expected.Targets[i].HTTP = n.HTTP
		expected.Targets[i].Session = n.Session
	}
	if !reflect.DeepEqual(&expected, next.Project) {
		return fmt.Errorf("%s: unrelated changes or new targets", declaration)
	}
	return nil
}

func hostPlan(dir string, old, next model, files []workspace.File, tree workspace.DirectorySnapshot, content map[string][]byte, done bool) (workspace.Plan, error) {
	var empty workspace.Plan
	prev, err := old.renderFiles()
	if err != nil {
		return empty, err
	}
	out, err := next.renderFiles()
	if err != nil {
		return empty, err
	}
	if len(prev) != len(out) {
		return empty, fmt.Errorf("generated file set changed")
	}
	before := map[string]workspace.File{}
	for _, f := range files {
		before[f.Path] = f
	}
	for path, data := range out {
		prior, ok := prev[path]
		if !ok || !bytes.Equal(prior, data) && !strings.HasPrefix(path, "cmd/") {
			return empty, fmt.Errorf("%s: unrelated output change", path)
		}
		content[path] = data
	}
	var changes []workspace.Change
	for _, name := range []string{APIFile, "go.mod", "go.sum"} {
		_, f, err := workspace.ReadFile(dir, name, maxFile)
		if err != nil {
			return empty, err
		}
		if name == APIFile && f.Exists {
			return empty, fmt.Errorf("%s: unexpected composition", name)
		}
		before[name] = f
		changes = append(changes, workspace.Change{Path: name, Operation: workspace.OperationAssert})
	}
	for _, path := range slices.Sorted(maps.Keys(content)) {
		b, f, err := workspace.ReadFile(dir, path, maxFile)
		if err != nil {
			return empty, err
		}
		if prior, ok := before[path]; ok && prior != f {
			return empty, fmt.Errorf("%s: changed during preview", path)
		}
		before[path] = f
		if data, generated := prev[path]; generated && (!f.Exists || !bytes.Equal(data, b)) {
			return empty, fmt.Errorf("%s: restore generated baseline", path)
		}
		c := workspace.Change{Path: path, Operation: workspace.OperationAssert}
		if !f.Exists || !bytes.Equal(b, content[path]) {
			if done || f.Exists && strings.HasPrefix(path, "http/") {
				return empty, fmt.Errorf("%s: conflicting declaration", path)
			}
			c.Operation, c.Content, c.Mode = workspace.OperationCreate, content[path], 0644
			if f.Exists {
				c.Operation, c.Mode = workspace.OperationUpdate, f.Mode
			}
		}
		changes = append(changes, c)
	}
	plan, err := workspace.BuildPlanWithGuards(dir, changes, []workspace.DirectorySnapshot{tree})
	if err != nil {
		return empty, err
	}
	for _, f := range plan.Preconditions() {
		if before[f.Path] != f {
			return empty, fmt.Errorf("%s: changed while preparing migration", f.Path)
		}
	}
	return plan, nil
}
