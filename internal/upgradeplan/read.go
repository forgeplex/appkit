package upgradeplan

import (
	"fmt"
	"path"
	"strings"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

type source struct {
	Module
	mod, sums []byte
	file      *modfile.File
	project   *manifest.Project
	packages  inventory
}

const maxFile = 8 << 20

func readModule(root, prefix string) (*source, error) {
	data, _, err := workspace.ReadFile(root, prefix+"go.mod", maxFile)
	if err != nil {
		return nil, err
	}
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil || f.Module == nil || module.CheckImportPath(f.Module.Mod.Path) != nil {
		return nil, fmt.Errorf("%sgo.mod 缺失或不可解析", prefix)
	}
	sums, _, err := workspace.ReadFile(root, prefix+"go.sum", maxFile)
	if err != nil {
		return nil, err
	}
	s := &source{Module: Module{Path: f.Module.Mod.Path, Kind: "module"}, mod: data, sums: sums, file: f}
	s.Pins = make(map[string]string)
	seen := map[string]bool{}
	for _, r := range f.Require {
		if seen[r.Mod.Path] {
			return nil, fmt.Errorf("%sgo.mod 重复 require %s", prefix, r.Mod.Path)
		}
		seen[r.Mod.Path] = true
		if frameworkpin.Is(r.Mod.Path) {
			s.Pins[r.Mod.Path] = r.Mod.Version
		}
	}
	s.AppKit = s.Pins[manifest.Framework]
	if len(f.Replace) > 0 || len(f.Exclude) > 0 {
		s.Issues = append(s.Issues, "resolution_overrides")
	}
	return s, nil
}

func readRoot(root string, standalone bool) ([]*source, error) {
	owner, err := readModule(root, "")
	if err != nil {
		return nil, err
	}
	if !standalone && strings.HasSuffix(owner.Path, "/contract") {
		return nil, fmt.Errorf("%s 应提供契约所属项目的根目录", owner.Path)
	}
	data, st, err := workspace.ReadFile(root, ".appkit.yml", maxFile)
	if err != nil {
		return nil, err
	}
	if st.Exists {
		if standalone {
			return nil, fmt.Errorf("项目 %s 不能作为独立契约输入", owner.Path)
		}
		project, err := manifest.ParseV2(data)
		if err != nil || project.Module != owner.Path {
			owner.Issues = append(owner.Issues, "manifest_unverified")
		} else {
			owner.project = project
			owner.Kind = project.Kind
		}
	}
	if _, legacy, err := workspace.ReadFile(root, "api/http.yaml", maxFile); err != nil {
		return nil, err
	} else if legacy.Exists {
		owner.Issues = append(owner.Issues, "legacy_http_unverified")
	}
	if standalone {
		return []*source{owner}, owner.readContract(root, ".")
	}
	if _, st, err := workspace.ReadFile(root, "contract/go.mod", maxFile); err != nil {
		return nil, err
	} else if !st.Exists {
		return []*source{owner}, nil
	}
	child, err := readModule(root, "contract/")
	if err != nil {
		return nil, err
	}
	if child.Path != owner.Path+"/contract" {
		return nil, fmt.Errorf("contract/go.mod 应声明 %s/contract", owner.Path)
	}
	return []*source{owner, child}, child.readContract(root, "contract")
}

func (child *source) readContract(root, prefix string) error {
	child.Kind = "contract"
	child.packages = inventory{}
	dir, err := workspace.CaptureDirectory(root, prefix)
	if err != nil {
		return err
	}
	remaining := int64(64 << 20)
	for _, entry := range dir.Entries {
		name := entry.Path
		if entry.Kind != workspace.DirectoryFile {
			continue
		}
		if name != "go.mod" && path.Base(name) == "go.mod" {
			return fmt.Errorf("%s 包含额外嵌套模块", child.Path)
		}
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		data, state, err := workspace.ReadFile(root, path.Join(prefix, name), min(remaining, maxFile))
		if err != nil || !state.Exists {
			return fmt.Errorf("%s 源码超限或不可读", child.Path)
		}
		remaining -= int64(len(data))
		child.packages.add(child.Path, name, data)
	}
	child.Source = child.packages.digest()
	if len(child.packages) == 0 {
		child.Issues = append(child.Issues, "no_go_packages")
	}
	return nil
}
