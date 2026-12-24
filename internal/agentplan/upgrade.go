package agentplan

import (
	"bytes"
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"github.com/forgeplex/appkit/ruleset"
	"golang.org/x/mod/modfile"
)

// Upgrade plans a single repository. Explicit subdirectories can be used in
// repositories without a root go.mod. Only a directly owned contract module
// is implicitly included. No Go command runs against consumer source.
func Upgrade(ctx context.Context, root string, dirs []string, version string) (workspace.Plan, []string, error) {
	target, err := frameworkpin.Resolve(ctx, version)
	if err != nil {
		return workspace.Plan{}, nil, err
	}
	return upgrade(ctx, root, dirs, target)
}

func upgrade(ctx context.Context, root string, dirs []string, t frameworkpin.Target) (workspace.Plan, []string, error) {
	if len(dirs) == 0 {
		dirs = []string{"."}
	}
	var plan workspace.Plan
	var notes []string
	err := workspace.WithReadLock(ctx, root, func() error {
		u := upgradeFiles{root: root, inputs: map[string]workspace.File{}, outputs: map[string][]byte{}, target: t}
		for _, dir := range dirs {
			if dir != "." && !relative(dir) {
				return fmt.Errorf("%w: -module-dir %q", workspace.ErrInvalidPath, dir)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := u.module(dir, ""); err != nil {
				return err
			}
		}
		var err error
		notes, err = u.review(ctx)
		if err != nil {
			return err
		}
		plan, err = planFiles(ctx, root, u.inputs, u.outputs)
		return err
	})
	if err != nil {
		return workspace.Plan{}, nil, err
	}
	return plan, notes, nil
}

type upgradeFiles struct {
	root    string
	inputs  map[string]workspace.File
	outputs map[string][]byte
	target  frameworkpin.Target
}

func (u *upgradeFiles) read(name string) ([]byte, error) {
	if _, ok := u.inputs[name]; ok {
		return nil, fmt.Errorf("重复输入 %q", name)
	}
	b, s, err := workspace.ReadFile(u.root, name, workspace.MaxPlanContentBytes)
	if err == nil {
		u.inputs[name] = s
	}
	return b, err
}

func (u *upgradeFiles) module(dir, owner string) error {
	modPath, sumPath := path.Join(dir, "go.mod"), path.Join(dir, "go.sum")
	mod, err := u.read(modPath)
	if err != nil {
		return err
	}
	if owner != "" && !u.inputs[modPath].Exists {
		return nil
	}
	name := modfile.ModulePath(mod)
	if name == "" || owner != "" && name != owner+"/contract" {
		return fmt.Errorf("%s 缺失或与项目归属不一致", modPath)
	}
	next, prev, err := frameworkpin.Repin(mod, u.target.Version)
	if err != nil {
		return fmt.Errorf("%s: %w", modPath, err)
	}
	u.outputs[modPath] = next
	sums, err := u.read(sumPath)
	if err != nil {
		return err
	}
	u.outputs[sumPath], err = u.target.UpdateSums(sums, prev)
	if err != nil {
		return fmt.Errorf("%s: %w", sumPath, err)
	}
	if owner != "" {
		return nil
	}

	config := path.Join(dir, ".appkit.yml")
	data, err := u.read(config)
	if err != nil {
		return err
	}
	if u.inputs[config].Exists {
		project, err := manifest.ParseV2(data)
		if err != nil {
			return fmt.Errorf("%s: %w", config, err)
		}
		if project.Module != name {
			return fmt.Errorf("%s 与 %s 模块名不同", config, modPath)
		}
		if project.Kind == "domain" {
			if err := u.rules(dir, data, prev[frameworkpin.Root]); err != nil {
				return err
			}
		}
	}
	if strings.HasSuffix(name, "/contract") {
		return nil
	}
	return u.module(path.Join(dir, "contract"), name)
}

var workflowUse = regexp.MustCompile(`(?m)^\s*uses: forgeplex/appkit/\.github/workflows/domain-ci\.yml@([0-9a-f]{40})$`)

// A generated banner alone cannot establish ownership of a workflow. Require
// each existing file to match the previous or target render byte for byte.
func (u *upgradeFiles) rules(dir string, data []byte, previous string) error {
	next, err := ruleset.RenderApp(data, u.target.Version, u.target.Commit)
	if err != nil {
		return err
	}
	existing := map[string][]byte{}
	for file := range next {
		p := path.Join(dir, file)
		existing[file], err = u.read(p)
		if err != nil {
			return err
		}
	}
	oldRef := u.target.Commit
	if m := workflowUse.FindSubmatch(existing[".github/workflows/ci.yml"]); m != nil {
		oldRef = string(m[1])
	}
	old, err := ruleset.RenderApp(data, previous, oldRef)
	if err != nil {
		return err
	}
	for file, after := range next {
		p := path.Join(dir, file)
		if u.inputs[p].Exists && !bytes.Equal(existing[file], old[file]) && !bytes.Equal(existing[file], after) {
			return fmt.Errorf("%w: %s 含非预期内容，请用 plan sync 独立复核规则", workspace.ErrChanged, p)
		}
		u.outputs[p] = after
	}
	return nil
}
