package localstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/forgeplex/appkit/internal/workspace"
)

// Files is a host-owned workspace, not an object store. Its root and
// ancestors must be under host control for the lifetime of the binding.
type Files struct {
	root     string
	identity fs.FileInfo
}

func OpenFiles(dir string) (*Files, error) {
	if dir == "" {
		return nil, errors.New("missing workspace root")
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("workspace root must be a directory")
	}
	return &Files{root, info}, nil
}
func (f *Files) check() error {
	info, err := os.Lstat(f.root)
	if err != nil {
		return err
	}
	if !os.SameFile(info, f.identity) {
		return errors.New("workspace root changed")
	}
	return nil
}
func (f *Files) Read(ctx context.Context, name string) ([]byte, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	var data []byte
	err := workspace.WithReadLock(ctx, f.root, func() error {
		b, state, err := workspace.ReadFile(f.root, name, workspace.MaxPlanContentBytes)
		if err != nil {
			return err
		}
		if !state.Exists {
			return fs.ErrNotExist
		}
		data = b
		return nil
	})
	return data, err
}

// FileIntent contains file bytes. Keep it in trusted primary storage.
// Never accept an intent directly from a client.
type FileIntent struct {
	plan workspace.Plan
	root [32]byte
}

func (i FileIntent) MarshalBinary() ([]byte, error) {
	data, err := workspace.MarshalPlan(i.plan)
	if err != nil {
		return nil, err
	}
	return append(i.root[:], data...), nil
}
func RestoreIntent(b []byte) (FileIntent, error) {
	if len(b) <= sha256.Size {
		return FileIntent{}, errors.New("invalid workspace intent")
	}
	p, err := workspace.ParsePlan(b[sha256.Size:])
	if err != nil {
		return FileIntent{}, err
	}
	return FileIntent{plan: p, root: [32]byte(b[:sha256.Size])}, nil
}

// Prepare stages replacement or creation without making a public change.
func (f *Files) Prepare(ctx context.Context, name string, data []byte) (FileIntent, error) {
	return f.stage(ctx, name, func(state workspace.File, _ []byte) ([]workspace.Change, error) {
		op := workspace.OperationCreate
		if state.Exists {
			op = workspace.OperationUpdate
		}
		return []workspace.Change{{Path: name, Operation: op, Mode: 0600, Content: data}}, nil
	})
}

// Rename rejects an occupied destination. Both paths participate in recovery.
func (f *Files) Rename(ctx context.Context, src, dst string) (FileIntent, error) {
	return f.stage(ctx, src, func(state workspace.File, b []byte) ([]workspace.Change, error) {
		if !state.Exists {
			return nil, fs.ErrNotExist
		}
		return []workspace.Change{{Path: src, Operation: workspace.OperationDelete}, {Path: dst, Operation: workspace.OperationCreate, Mode: state.Mode, Content: b}}, nil
	})
}
func (f *Files) stage(ctx context.Context, name string, build func(workspace.File, []byte) ([]workspace.Change, error)) (FileIntent, error) {
	if err := f.check(); err != nil {
		return FileIntent{}, err
	}
	var intent FileIntent
	err := workspace.WithReadLock(ctx, f.root, func() error {
		b, state, err := workspace.ReadFile(f.root, name, workspace.MaxPlanContentBytes)
		if err != nil {
			return err
		}
		changes, err := build(state, b)
		if err != nil {
			return err
		}
		p, err := workspace.BuildPlan(f.root, changes)
		if err != nil {
			return err
		}
		for _, pre := range p.Preconditions() {
			if pre.Path == name && pre != state {
				return workspace.ErrChanged
			}
		}
		intent.plan = p
		intent.root = sha256.Sum256([]byte(f.root))
		return nil
	})
	return intent, err
}

// Commit is called after the primary transaction commits. Replay the exact
// same saved intent if the process stopped before recording completion.
func (f *Files) Commit(ctx context.Context, i FileIntent) error {
	if err := f.check(); err != nil {
		return err
	}
	if i.root != sha256.Sum256([]byte(f.root)) {
		return errors.New("intent belongs to a different workspace")
	}
	_, err := workspace.Apply(ctx, f.root, i.plan)
	return err
}
