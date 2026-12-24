package agentplan

import (
	"bytes"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/workspace"
)

// Only report literal pins. Never rewrite a test's expected values or a
// handwritten runner selection policy. No source text goes to diagnostics.
var literalPin = regexp.MustCompile(regexp.QuoteMeta(frameworkpin.Root) + `(?:/(?:lint|cache/redis|cmd/appkit|lint/cmd/appkit-lint))?[@ \t]+(v[0-9]+\.[0-9]+\.[0-9]+[-+.a-zA-Z0-9]*)`)
var pullNumber = regexp.MustCompile(`github\.event\.pull_request\.number\s*==\s*[0-9]+`)

func (u *upgradeFiles) review(ctx context.Context) ([]string, error) {
	root, err := os.OpenRoot(u.root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var notes []string
	scan := func(name string, workflow bool) error {
		if _, managed := u.outputs[name]; managed {
			return nil
		}
		b, state, err := workspace.ReadFile(u.root, name, workspace.MaxPlanContentBytes)
		if err != nil {
			return err
		}
		if !state.Exists {
			return workspace.ErrChanged
		}
		if !workflow && !bytes.Contains(b, []byte(frameworkpin.Root)) {
			return nil
		}
		start := len(notes)
		for i, line := range bytes.Split(b, []byte("\n")) {
			for _, match := range literalPin.FindAllSubmatch(line, -1) {
				if string(match[1]) != u.target.Version {
					notes = append(notes, fmt.Sprintf("%q:%d 固定 AppKit 版本 %s", name, i+1, match[1]))
				}
			}
			if workflow && pullNumber.Match(line) {
				notes = append(notes, fmt.Sprintf("%q:%d 工作流限定了 PR 编号", name, i+1))
			}
		}
		if len(notes) > start {
			u.inputs[name] = state
		}
		return nil
	}
	for file := range u.outputs {
		if path.Base(file) != "go.mod" {
			continue
		}
		dir := path.Dir(file)
		err = fs.WalkDir(root.FS(), dir, func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if d.IsDir() {
				if name == dir {
					return nil
				}
				if strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata" || d.Name() == "vendor" || d.Name() == "node_modules" {
					return fs.SkipDir
				}
				if _, err := root.Lstat(path.Join(name, "go.mod")); err == nil {
					return fs.SkipDir
				} else if !os.IsNotExist(err) {
					return err
				}
			} else if strings.HasSuffix(name, ".go") {
				return scan(name, false)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, ext := range []string{"yaml", "yml"} {
		files, err := fs.Glob(root.FS(), ".github/workflows/*."+ext)
		if err != nil {
			return nil, err
		}
		for _, name := range files {
			if err := scan(name, true); err != nil {
				return nil, err
			}
		}
	}
	slices.Sort(notes)
	return notes, nil
}
