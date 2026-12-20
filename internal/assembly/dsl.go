package assembly

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// Read exactly the declarations that generation would consume, without
// importing, building or executing code from either checkout.
func readSources(dir string) (model, []workspace.File, error) {
	data, config, err := required(dir, declaration)
	if err != nil {
		return model{}, nil, err
	}
	p, err := manifest.ParseV2(data)
	if err != nil {
		return model{}, nil, err
	}
	api, state, err := applicationInput(dir, p)
	if err != nil {
		return model{}, nil, err
	}
	m, access, err := resolveWorkspace(dir, p, api)
	if err != nil {
		return model{}, nil, err
	}
	states := []workspace.File{config, state}
	if p.Kind == "domain" || state.Exists {
		states = append(states, workspace.File{Path: retiredAPIFile})
	}
	if access.Path != "" {
		states = append(states, access)
	}
	return m, append(states, m.packages.sources...), nil
}

func FormatSources(ctx context.Context, dir string, check bool) error {
	var plan workspace.Plan
	var changed []string
	err := workspace.WithReadLock(ctx, dir, func() error {
		m, states, err := readSources(dir)
		if err != nil {
			return err
		}
		before := map[string]workspace.File{}
		var changes []workspace.Change
		for _, f := range states {
			before[f.Path] = f
			c := workspace.Change{Path: f.Path, Operation: workspace.OperationAssert}
			if strings.HasSuffix(f.Path, ".appkit") {
				data, state, err := required(dir, f.Path)
				if err != nil {
					return err
				}
				if state != f {
					return fmt.Errorf("%s changed while formatting", f.Path)
				}
				out, err := gen.FormatDSL(f.Path, data)
				if err != nil {
					return err
				}
				if !bytes.Equal(data, out) {
					changed = append(changed, f.Path)
					c.Operation, c.Mode, c.Content = workspace.OperationUpdate, f.Mode, out
				}
			}
			changes = append(changes, c)
		}
		if len(changed) == 0 {
			return nil
		}
		if check {
			return fmt.Errorf("run appkit gen app -fmt for %s", strings.Join(changed, ", "))
		}
		plan, err = workspace.BuildPlanWithGuards(dir, changes, []workspace.DirectorySnapshot{m.packages.tree})
		if err != nil {
			return err
		}
		for _, f := range plan.Preconditions() {
			if before[f.Path] != f {
				return fmt.Errorf("%s changed while formatting", f.Path)
			}
		}
		return nil
	})
	if err != nil || len(changed) == 0 {
		return err
	}
	_, err = workspace.Apply(ctx, dir, plan)
	return err
}

type TargetExplanation struct {
	Target                                             string
	Mounted                                            bool
	Method, Path, Audience, Policy, Provider, Location string
	Bind                                               map[string]string
}
type Explanation struct {
	Operation, Action, Declaration, Permission, PermissionLocation string
	Input, Output                                                  string
	Inputs, Outputs                                                []string
	Confirmation, Inbox, AwaitJob, Idempotency                     string
	CommandTransaction, ReplayWrite                                bool
	Entry, Implementation, Test                                    string
	Runtime                                                        []string
	Targets                                                        []TargetExplanation
}

func resolveTarget(ctx context.Context, host, domain string) (model, model, map[string]operation, error) {
	load := func(dir string) (m model, err error) {
		err = workspace.WithReadLock(ctx, dir, func() error { var readErr error; m, _, readErr = readSources(dir); return readErr })
		return
	}
	d, err := load(domain)
	if err != nil {
		return model{}, model{}, nil, err
	}
	if d.Kind != "domain" || len(d.packages.domain) == 0 {
		return model{}, model{}, nil, fmt.Errorf("expected a domain with contract/*.appkit")
	}
	h, err := load(host)
	if err != nil {
		return model{}, model{}, nil, err
	}
	if h.Kind != "system" || !slices.ContainsFunc(h.Project.Modules, func(m manifest.Module) bool { return m.Path == d.Module }) {
		return model{}, model{}, nil, fmt.Errorf("%s: declare module %s in the system", declaration, d.Module)
	}
	ops := map[string]operation{}
	for _, op := range d.Operations {
		ops[d.Domain+"."+op.Name] = op
	}
	return d, h, ops, nil
}

func ExportTarget(ctx context.Context, host, domain, target, kind string) ([]byte, error) {
	_, h, ops, err := resolveTarget(ctx, host, domain)
	if err != nil {
		return nil, err
	}
	t, ok := h.TargetIn("cmd/" + target)
	if !ok || t.Session == nil {
		return nil, fmt.Errorf("target %s requires explicit HTTP bindings and session", target)
	}
	return gen.RenderTarget(target, h.packages.httpSets[t.Name], t.Session.Permissions, ops, kind)
}

// Explain joins an explicit checkout of one dependency with the system.
// Mounted is a static property. No session or object decision is evaluated.
func Explain(ctx context.Context, host, domain, name string) (Explanation, error) {
	var e Explanation
	d, h, ops, err := resolveTarget(ctx, host, domain)
	if err != nil {
		return e, err
	}
	op, ok := ops[name]
	if !ok || op.Declaration == nil {
		return e, fmt.Errorf("contract/*.appkit: unknown operation %s", name)
	}
	def := op.Declaration
	base := UseCase{Name: op.Name}.Base(d.Domain)
	e = Explanation{
		Idempotency: op.Idempotency(),
		Operation:   name, Action: op.Action, Declaration: def.Location,
		Permission: op.Permission, PermissionLocation: def.PermissionLocation,
		Input: def.Input, Output: def.Output, Inputs: slices.Sorted(maps.Keys(op.Input)), Outputs: op.Output,
		Confirmation: op.Confirmation, Inbox: op.Inbox, AwaitJob: op.AwaitJob,
		CommandTransaction: op.Write(), ReplayWrite: op.ReplayWrite(),
		Entry: "internal/" + d.Domain + "/op_" + strings.ToLower(op.Name) + ".gen.go", Implementation: base + ".go", Test: base + "_test.go",
		Runtime: []string{"static bindings only, verify live session and exact permission", "Authorize" + op.Name + " must check object ownership and data scope"},
	}
	if op.ReplayWrite() {
		e.Runtime = append(e.Runtime, "recheck before replay and in the write transaction")
	}
	if op.Confirmation != "" {
		e.Runtime = append(e.Runtime, "verify confirmation for this action and payload")
	}
	for _, t := range h.Targets {
		x := TargetExplanation{Target: t.Name}
		set := h.packages.httpSets[t.Name]
		for _, r := range set.Routes {
			if !strings.HasPrefix(r.Operation, d.Domain+".") {
				continue
			}
			if err := r.Check(ops, t.Session.Permissions); err != nil {
				return Explanation{}, fmt.Errorf("target %s: %w", t.Name, err)
			}
			if r.Operation == name {
				x = TargetExplanation{Target: t.Name, Mounted: true, Method: r.Method, Path: r.Path, Location: r.Location, Bind: r.Bind, Audience: set.Audience, Policy: set.Auth, Provider: t.Session.Provider}
			}
		}
		e.Targets = append(e.Targets, x)
	}
	return e, nil
}
