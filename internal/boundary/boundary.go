// Package boundary compares two checkouts as data. Never run the candidate's Go,
// Git hooks, generator, workflow or Makefile when computing an approval.
package boundary

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/archcheck"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"
)

// Context must come from the protected job. No field is read from the PR.
type Context struct {
	Repository, BaseCommit, ToolCommit string
}

type Report struct {
	Changes   []string
	Inventory []string
	Digest    string
}

var sha = regexp.MustCompile(`^[0-9a-f]{40}$`)

func Compare(ctx Context, base, candidate string) (Report, error) {
	if ctx.Repository == "" || !sha.MatchString(ctx.BaseCommit) || !sha.MatchString(ctx.ToolCommit) {
		return Report{}, errors.New("boundary: 需要受保护的仓库标识、基线与工具的完整 commit")
	}
	for _, dir := range []string{base, candidate} {
		fi, err := os.Lstat(dir)
		if err != nil || !fi.IsDir() {
			return Report{}, fmt.Errorf("boundary: 缺少独立检出目录 %q", dir)
		}
	}
	a, err := os.Stat(base)
	if err != nil {
		return Report{}, err
	}
	b, err := os.Stat(candidate)
	if err != nil {
		return Report{}, err
	}
	if os.SameFile(a, b) {
		return Report{}, errors.New("boundary: 基线与候选必须分别检出")
	}
	before, err := snapshot(base)
	if err != nil {
		return Report{}, fmt.Errorf("基线: %w", err)
	}
	after, err := snapshot(candidate)
	if err != nil {
		return Report{}, fmt.Errorf("候选: %w", err)
	}
	if before.project != after.project {
		return Report{}, fmt.Errorf("应用目录发生变化 %q → %q，需要重新建立受保护基线", before.project, after.project)
	}
	var r Report
	for k, v := range before.values {
		if frozen(k) {
			r.Inventory = append(r.Inventory, k+" "+v)
		}
		if w, ok := after.values[k]; !ok || w != v {
			if ok || !frozen(k) && !strings.HasPrefix(k, "访问 ") {
				r.Changes = append(r.Changes, "- "+k+" "+v)
			}
		}
	}
	for k, v := range after.values {
		if old, ok := before.values[k]; !ok || old != v {
			// Only authenticated operations get the ordinary path on first addition.
			// Adapter routes and policy changes always need independent approval.
			if !ok && after.authenticatedOperations[k] {
				continue
			}
			r.Changes = append(r.Changes, "+ "+k+" "+v)
		}
	}
	slices.Sort(r.Changes)
	slices.Sort(r.Inventory)
	if len(r.Changes) > 0 {
		// Include the complete normalized state, not just the added entry. An
		// approval cannot move between repos, tools, bases or subsequent expansions.
		data, err := json.Marshal([]any{"appkit-boundary-v1", ctx, before.values, after.values})
		if err != nil {
			return Report{}, err
		}
		r.Digest = hash(data)
	}
	return r, nil
}

// Require verifies only the binding. The caller must source the approved
// digest from an independent, protected authority.
func (r Report) Require(approved string) error {
	if len(r.Changes) == 0 {
		return nil
	}
	if r.Digest == "" || approved != r.Digest {
		return errors.New("边界发生变化，需要受保护来源对当前摘要的独立批准")
	}
	return nil
}

func frozen(k string) bool {
	return strings.HasPrefix(k, "例外 ") || strings.HasPrefix(k, "存量违规 ")
}
func hash(data []byte) string { d := sha256.Sum256(data); return hex.EncodeToString(d[:]) }

type state struct {
	project                 string
	values                  map[string]string
	authenticatedOperations map[string]bool
}

// The protected workflow always supplies entire checkouts. A candidate cannot
// choose a different module to be reviewed or hide the repository workflow.
func projectDir(root string) (string, error) {
	var project string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != root && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if d.Name() != ".appkit.yml" {
			return nil
		}
		if project != "" || !d.Type().IsRegular() {
			return errors.New("仓库必须只有一份普通文件 .appkit.yml")
		}
		project, err = filepath.Rel(root, filepath.Dir(path))
		return err
	})
	if err != nil {
		return "", err
	}
	if project == "" {
		return "", errors.New("仓库缺少 .appkit.yml")
	}
	return filepath.ToSlash(project), nil
}

func repositoryInput(rel string) bool {
	switch filepath.Base(rel) {
	case "go.work", "go.work.sum", "go.mod", "go.sum", "Makefile", ".golangci.yml", ".go-arch-lint.yml", "sqlc.yaml":
		return true
	}
	return strings.HasPrefix(rel, ".github/") || strings.HasPrefix(rel, ".appkit/") ||
		strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, ".sql")
}

func exposurePolicy(e manifest.HTTPExposure) string {
	return fmt.Sprintf("audience=%q provider=%q scheme=%q policy=%q", e.Audience, e.Provider, e.Scheme, e.Policy)
}

func snapshot(root string) (*state, error) {
	project, err := projectDir(root)
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(root, project)
	s := map[string]string{"应用目录": project}
	ordinary := make(map[string]bool)
	data, _, err := workspace.ReadFile(dir, ".appkit.yml", 8<<20)
	if err != nil {
		return nil, err
	}
	p, err := manifest.ParseV2(data)
	if err != nil {
		return nil, err
	}
	managedApp, err := assembly.Inspect(dir, p)
	if err != nil {
		return nil, err
	}
	if len(managedApp.Problems) > 0 {
		v := managedApp.Problems[0]
		return nil, fmt.Errorf("%s:%d: %s", v.File, v.Line, v.Message)
	}
	for _, target := range p.Targets {
		for role, name := range target.ExposurePresets {
			s["访问 HTTP "+target.Name+"/预设 "+role] = name
		}
		for key, exposure := range target.Exposure {
			s["访问 HTTP "+target.Name+"/"+key] = exposurePolicy(exposure)
		}
	}
	for key, exposure := range p.Exposure {
		s["访问 HTTP "+key] = exposurePolicy(exposure)
	}
	for pattern, access := range managedApp.Access {
		key := "访问 " + pattern
		s[key] = access.Policy
		if access.AuthenticatedOperation {
			ordinary[key] = true
		}
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		if rel == ".git" {
			return nil
		}
		if !d.Type().IsRegular() || strings.ContainsAny(rel, "\x00\r\n") {
			return fmt.Errorf("不支持链接或特殊文件 %q", rel)
		}
		if project != "." {
			if local, ok := strings.CutPrefix(rel, project+"/"); ok {
				rel = local
			} else {
				if repositoryInput(rel) {
					data, err := os.ReadFile(path)
					if err != nil {
						return err
					}
					s["仓库 "+rel] = hash(data)
				}
				return nil
			}
		}
		mod := d.Name() == "go.mod"
		source := strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, ".sql")
		managed := p.BuiltinPackages && strings.HasPrefix(rel, "builtin/") && source || p.ProtectAdapter(rel) || rel == "Makefile" || rel == "sqlc.yaml" || rel == "db/access.yaml" || rel == ".golangci.yml" || rel == ".go-arch-lint.yml" ||
			strings.HasPrefix(rel, ".github/") || strings.HasPrefix(rel, ".appkit/") || rel == "go.work" ||
			strings.HasPrefix(rel, "internal/remote/") || strings.HasPrefix(rel, "cmd/") || strings.HasPrefix(rel, "internal/module/") ||
			strings.HasPrefix(rel, "internal/http/") || strings.HasPrefix(rel, "internal/inbox/")
		if !mod && !source && !managed && rel != ".appkit.yml" {
			return nil
		}
		data, e := os.ReadFile(path)
		if e != nil {
			return e
		}
		if want, owned := managedApp.Files[rel]; owned {
			if !bytes.Equal(data, want) {
				return fmt.Errorf("%s: 检查期间文件已变化", rel)
			}
			return nil
		}
		if strings.HasSuffix(rel, "_test.go") {
			managed = false
		}
		if managed {
			s["受管 "+rel] = hash(data)
		}
		if mod {
			f, e := modfile.Parse(rel, data, nil)
			if e != nil {
				return e
			}
			if f.Module == nil {
				return fmt.Errorf("%s 缺少 module", rel)
			}
			s[rel+" module"] = f.Module.Mod.Path
			for _, req := range f.Require {
				// A change to the module supplying a declared library also
				// changes the reviewed SDK, even if its import path is stable.
				if manifest.Under(req.Mod.Path, manifest.Framework) || slices.ContainsFunc(p.Libraries, func(pkg string) bool { return manifest.Under(pkg, req.Mod.Path) }) {
					s[rel+" "+req.Mod.Path] = req.Mod.Version
				}
			}
			for _, rep := range f.Replace {
				s[rel+" replace "+rep.Old.String()] = rep.New.String()
			}
			for _, x := range f.Exclude {
				s[rel+" exclude "+x.Mod.String()] = "true"
			}
		}
		if rel == ".appkit.yml" {
			var decl map[string]any
			if err := yaml.Unmarshal(data, &decl); err != nil {
				return err
			}
			for k, v := range decl {
				enc, err := json.Marshal(v)
				if err != nil {
					return err
				}
				s[rel+" "+k] = string(enc)
			}
		}
		if source {
			lines := bytes.Split(data, []byte{'\n'})
			for i, line := range lines {
				t := strings.TrimSpace(string(line))
				if strings.HasPrefix(t, "// Code generated ") && strings.HasSuffix(t, " DO NOT EDIT.") {
					// A new query adds a new file. The regular, required check rebuilds
					// the entire sqlc package from trusted config and compares all bytes.
					if !p.Postgres || i != 0 || t != "// Code generated by sqlc. DO NOT EDIT." || filepath.Dir(rel) != "internal/postgres/sqlc" {
						s[fmt.Sprintf("生成标记 %s:%d", rel, i+1)] = t
					}
				}
				if exemption.MatchString(t) {
					// Bind a waiver to its actual file, position and affected code.
					s[fmt.Sprintf("例外 %s:%d", rel, i+1)] = fmt.Sprintf("%q %s", t, hash(data))
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if _, ok := s["go.mod module"]; !ok {
		return nil, errors.New("缺少根 go.mod")
	}
	cfg, err := archcheck.LoadConfig(dir)
	if err != nil {
		return nil, err
	}
	vs, err := archcheck.CheckImports(dir, cfg)
	if err != nil {
		return nil, err
	}
	if cfg.Kind == archcheck.KindDomain || cfg.Project != nil {
		mods, err := archcheck.CheckRequires(dir, cfg)
		if err != nil {
			return nil, err
		}
		vs = append(vs, mods...)
	}
	for _, v := range vs {
		s[fmt.Sprintf("存量违规 %s:%d %s", v.File, v.Line, v.Msg)] = "仅此位置"
	}
	return &state{project: project, values: s, authenticatedOperations: ordinary}, nil
}

var exemption = regexp.MustCompile(`(?i)(//\s*(nolint\b|lint:ignore|lint:file-ignore|#nosec)|appkit:\s*(ignore|allow-|exempt)|--\s*nolint)`)
