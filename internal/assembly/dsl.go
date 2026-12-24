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
	return readDeclarations(dir, gen.CurrentDSL)
}

func readDeclarations(dir string, syntax gen.DSLInput) (model, []workspace.File, error) {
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
	m, access, err := resolveSources(dir, p, api, syntax)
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

// FormatSources validates all current declarations together. Only an explicit
// formatting request may update an existing .appkit file. Keep input snapshots
// and directory membership as guards, including files which need no changes.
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
				raw, state, err := required(dir, f.Path)
				if err != nil {
					return err
				}
				if f != state {
					return fmt.Errorf("%s: %w", f.Path, workspace.ErrChanged)
				}
				formatted, err := gen.FormatDSL(f.Path, raw)
				if err != nil {
					return err
				}
				if !bytes.Equal(raw, formatted) {
					changed = append(changed, f.Path)
					c.Operation, c.Mode, c.Content = workspace.OperationUpdate, f.Mode, formatted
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
				return fmt.Errorf("%s: %w", f.Path, workspace.ErrChanged)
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
	Middleware                                         []string `json:",omitempty"`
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

func readHTTPModel(ctx context.Context, dir string) (m model, err error) {
	err = workspace.WithReadLock(ctx, dir, func() error { var readErr error; m, _, readErr = readSources(dir); return readErr })
	return
}

func resolveTarget(ctx context.Context, host, domain string) (model, model, map[string]operation, error) {
	d, err := readHTTPModel(ctx, domain)
	if err != nil {
		return model{}, model{}, nil, err
	}
	if d.Kind != "domain" || len(d.packages.domain) == 0 || d.localService {
		return model{}, model{}, nil, fmt.Errorf("expected a domain with a host-bound contract/*.appkit interface")
	}
	h, err := readHTTPModel(ctx, host)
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
			r, err := r.Resolve(ops, t.Session.Permissions)
			if err != nil {
				return Explanation{}, fmt.Errorf("target %s: %w", t.Name, err)
			}
			if r.Operation == name {
				x = TargetExplanation{Target: t.Name, Mounted: true, Middleware: r.Middleware, Method: r.Method, Path: r.Path, Location: r.Location, Bind: r.Bind, Audience: set.Audience, Policy: set.Auth, Provider: t.Session.Provider}
			}
		}
		e.Targets = append(e.Targets, x)
	}
	return e, nil
}
