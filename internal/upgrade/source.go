package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
)

const appkit = frameworkpin.Root

var revision = regexp.MustCompile("^[0-9a-f]{40}$")

// Only reviewed code and build inputs belong in the disposable copy.
// In particular, never copy a working tree, .git, deploy/ or environment files.
func source(name string) bool {
	for component := range strings.SplitSeq(name, "/") {
		switch component {
		case "vendor", "node_modules", ".git", "deploy":
			return false
		}
	}
	switch name {
	case ".appkit.yml", "contract/contract.yaml", "api/http.gen.md", "db/access.yaml", ".github/workflows/ci.yml",
		".go-arch-lint.yml", ".golangci.yml", "Makefile", "AGENTS.md", "internal/postgres/sqlc.gen.sha256":
		return true
	}
	switch path.Base(name) {
	case "go.mod", "go.sum", "sqlc.yaml", "contract.yaml", "events.yaml", "errors.yaml":
		return true
	}
	switch path.Ext(name) {
	case ".appkit":
		return path.Dir(name) == "contract" || strings.HasPrefix(name, "http/")
	case ".go", ".sql", ".tmpl", ".golden":
		return true
	}
	return false
}

func unpack(in io.Reader, dest string) error {
	tr := tar.NewReader(in)
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir || !source(h.Name) {
			continue
		}
		if !fs.ValidPath(h.Name) || h.Typeflag != tar.TypeReg || strings.ContainsAny(h.Name, "\\:") {
			return fmt.Errorf("unsupported source %q", h.Name)
		}
		if err := root.MkdirAll(path.Dir(h.Name), 0700); err != nil {
			return err
		}
		f, err := root.OpenFile(h.Name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644|fs.FileMode(h.Mode&0111))
		if err != nil {
			return err
		}
		_, err = io.Copy(f, tr)
		if err = errors.Join(err, f.Close()); err != nil {
			return err
		}
	}
}

func checkout(ctx context.Context, repo, commit, dest string) error {
	if !revision.MatchString(commit) {
		return errors.New("full commit SHA required")
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "GIT_OPTIONAL_LOCKS=0", "GIT_NO_REPLACE_OBJECTS=1"}
	kind := exec.CommandContext(ctx, "git", "-C", repo, "cat-file", "-t", commit)
	kind.Env = env
	typ, err := kind.Output()
	if err != nil || string(bytes.TrimSpace(typ)) != "commit" {
		return errors.New("expected a local Git commit")
	}
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "archive", "--format=tar", commit)
	cmd.Env = env
	stream, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	err = unpack(stream, dest)
	if err == nil {
		_, err = io.Copy(io.Discard, stream)
	}
	stream.Close()
	return errors.Join(err, cmd.Wait())
}

// Capture the filtered tree, including names. Creating, renaming or removing
// managed files must invalidate the receipt even when go.mod is unchanged.
func snapshot(root string) (workspace.Snapshot, error) {
	var names []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "vendor", "node_modules", "deploy":
				return fs.SkipDir
			}
			return nil
		}
		name, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if source(filepath.ToSlash(name)) {
			names = append(names, filepath.ToSlash(name))
		}
		return nil
	})
	if err != nil {
		return workspace.Snapshot{}, err
	}
	return workspace.Capture(root, names)
}

func changes(before, after workspace.Snapshot) []string {
	files := map[string]workspace.File{}
	for _, f := range before.Files() {
		files[f.Path] = f
	}
	for _, f := range after.Files() {
		if files[f.Path] == f {
			delete(files, f.Path)
		} else {
			files[f.Path] = f
		}
	}
	var names []string
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

type moduleInfo struct {
	Name         string
	AppKit       string
	Dependencies map[string]string
	Replacements []string
}

func readModule(dir string) (moduleInfo, error) {
	data, err := os.ReadFile(filepath.Join(dir, "go.mod"))
	if err != nil {
		return moduleInfo{}, err
	}
	mod, err := modfile.Parse("go.mod", data, nil)
	if err != nil || mod.Module == nil {
		return moduleInfo{}, errors.New("invalid go.mod")
	}
	m := moduleInfo{Name: mod.Module.Mod.Path, Dependencies: map[string]string{}}
	for _, r := range mod.Require {
		name := r.Mod.Path
		if name == appkit {
			m.AppKit = r.Mod.Version
		}
		if name == appkit || strings.HasPrefix(name, appkit+"/") || slices.Contains(strings.Split(name, "/"), "contract") || slices.Contains(strings.Split(name, "/"), "contracts") {
			m.Dependencies[name] = r.Mod.Version
		}
	}
	for _, r := range mod.Replace {
		target := r.New.String()
		if r.New.Version == "" {
			target = "<local>"
		}
		m.Replacements = append(m.Replacements, r.Old.String()+" => "+target)
	}
	slices.Sort(m.Replacements)
	return m, nil
}

func verify(ctx context.Context, repo, commit, target string, p report) error {
	cmd := exec.CommandContext(ctx, "git", "-C", repo, "rev-parse", "HEAD")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_OPTIONAL_LOCKS=0"}
	head, err := cmd.Output()
	if err != nil || !revision.MatchString(commit) || string(bytes.TrimSpace(head)) != commit || p.Commit != commit || target != p.Target {
		return fmt.Errorf("%w: revision or release", workspace.ErrChanged)
	}
	s, err := snapshot(repo)
	if err != nil {
		return err
	}
	if p.Input != s.Digest() {
		return fmt.Errorf("%w: consumer inputs", workspace.ErrChanged)
	}
	return nil
}
