package cli

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"go/format"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/forgeplex/appkit/internal/agentplan"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"github.com/forgeplex/appkit/ruleset"
)

func init() {
	register(Command{Name: "fix", Summary: "按受管声明修复生成物、规则与 Go 格式", Run: runFix})
}

func runFix(args []string) error {
	f := flag.NewFlagSet("fix", flag.ContinueOnError)
	dir := f.String("dir", ".", "应用仓库")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return fmt.Errorf("fix 不接受位置参数")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	plan, err := fixPlan(ctx, *dir, Version(), ruleset.ResolveWorkflowRefContext)
	if err != nil {
		return err
	}
	if plan.SnapshotDigest() == plan.FinalDigest() {
		return nil
	}
	_, err = workspace.Apply(ctx, *dir, plan)
	return err
}

func fixPlan(ctx context.Context, dir, version string, resolve func(context.Context, string) (string, error)) (workspace.Plan, error) {
	config, initial, err := workspace.ReadFile(dir, ".appkit.yml", workspace.MaxPlanContentBytes)
	if err != nil {
		return workspace.Plan{}, err
	}
	cfg, err := manifest.ParseV2(config)
	if err != nil {
		return workspace.Plan{}, err
	}
	app, err := assembly.Plan(ctx, dir)
	if err != nil {
		return workspace.Plan{}, err
	}
	plans := []workspace.Plan{app}
	for _, f := range app.Preconditions() {
		if f.Path == initial.Path && f != initial {
			return workspace.Plan{}, workspace.ErrChanged
		}
	}
	if cfg.Kind == "domain" {
		ref, err := resolve(ctx, version)
		if err != nil {
			return workspace.Plan{}, err
		}
		sync, err := agentplan.SyncPinned(ctx, dir, version, ref)
		if err != nil {
			return workspace.Plan{}, err
		}
		plans = append(plans, sync)
	}
	var result workspace.Plan
	err = workspace.WithReadLock(ctx, dir, func() error {
		owned := map[string]bool{}
		for _, change := range app.Changes() {
			owned[change.Path] = true
			if change.Operation != workspace.OperationAssert && strings.HasSuffix(change.Path, ".sql") {
				return fmt.Errorf("%s: fix 不创建迁移", change.Path)
			}
		}
		var changes []workspace.Change
		before := map[string]workspace.File{}
		err := filepath.WalkDir(filepath.Join(dir, "internal"), func(path string, d fs.DirEntry, e error) error {
			if e != nil && path == filepath.Join(dir, "internal") && os.IsNotExist(e) {
				return nil
			}
			if e != nil {
				return e
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || d.Name() == "vendor" || strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") {
				return nil
			}
			rel, e := filepath.Rel(dir, path)
			if e != nil {
				return e
			}
			name := filepath.ToSlash(rel)
			if owned[name] {
				return nil
			}
			data, state, e := workspace.ReadFile(dir, name, workspace.MaxPlanContentBytes)
			if e != nil {
				return e
			}
			if !state.Exists || bytes.Contains(data, []byte("Code generated")) {
				return nil
			}
			formatted, e := format.Source(data)
			if e != nil {
				return fmt.Errorf("%s: %w", name, e)
			}
			if !bytes.Equal(data, formatted) {
				changes = append(changes, workspace.Change{Path: name, Operation: workspace.OperationUpdate, Content: formatted, Mode: state.Mode})
				before[name] = state
			}
			return nil
		})
		if err != nil {
			return err
		}
		if len(changes) > 0 {
			formatting, e := workspace.BuildPlan(dir, changes)
			if e != nil {
				return e
			}
			for _, state := range formatting.Preconditions() {
				if before[state.Path] != state {
					return workspace.ErrChanged
				}
			}
			plans = append(plans, formatting)
		}
		var e error
		result, e = workspace.Combine(dir, plans...)
		return e
	})
	return result, err
}
