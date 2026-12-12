package scaffold

import (
	"fmt"
	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/manifest"
	"maps"
	"path/filepath"
	"sort"
	"strings"

	"github.com/forgeplex/appkit/ruleset"
)

// RenderDomain renders the entire scaffold without touching o.Dir. Migration
// DDL still comes from the framework library functions, never duplicated SQL.
// WorkflowRef must already be an explicit commit SHA: resolving provenance is
// the caller's responsibility and must not turn this renderer into external I/O.
func RenderDomain(o Options) (map[string][]byte, error) {
	if err := o.normalize(); err != nil {
		return nil, fmt.Errorf("new domain: %w", err)
	}
	if o.WorkflowRef == "" {
		return nil, fmt.Errorf("new domain: pure rendering requires an explicit WorkflowRef commit SHA")
	}
	files, err := renderFiles("domain", domainSpecs(o), newData(o, strings.ToUpper(o.Name)+"D"))
	if err != nil {
		return nil, fmt.Errorf("new domain %s: %w", o.Name, err)
	}
	if !o.NoDatabase {
		files["db/migrations/0001_appkit_base.sql"] = []byte(baseMigrationSQL(o))
	}
	if o.Tenant {
		files["db/migrations/0002_demo_notes.sql"] = []byte(tenantDemoSQL(o))
	}
	files[assembly.APIFile] = []byte("version: 1\noperations: []\n")
	if err := addAssembly(files); err != nil {
		return nil, err
	}
	rules, err := ruleset.RenderApp(files[".appkit.yml"], o.AppkitVersion, o.WorkflowRef)
	if err != nil {
		return nil, fmt.Errorf("new domain %s: 物化规则集: %w", o.Name, err)
	}
	for name, content := range rules {
		files[name] = content
	}
	return files, nil
}

// RenderSystem renders the composition scaffold with no filesystem access.
func RenderSystem(o Options) (map[string][]byte, error) {
	if err := o.normalize(); err != nil {
		return nil, fmt.Errorf("new system: %w", err)
	}
	files, err := renderFiles("system", systemFiles, newData(o, strings.ToUpper(o.Name)))
	if err != nil {
		return nil, err
	}
	if err := addAssembly(files); err != nil {
		return nil, err
	}
	return files, nil
}

func addAssembly(files map[string][]byte) error {
	p, err := manifest.ParseV2(files[".appkit.yml"])
	if err != nil {
		return err
	}
	if p == nil {
		return fmt.Errorf("脚手架需要 version 2")
	}
	owned, err := assembly.Render(p, files[assembly.APIFile])
	if err != nil {
		return err
	}
	maps.Copy(files, owned)
	return nil
}

func domainSpecs(o Options) []fileSpec {
	var specs []fileSpec
	for _, f := range domainFiles {
		if o.NoDatabase && (f.tmpl == "store.go.tmpl" || f.tmpl == "sqlc.yaml.tmpl" || strings.HasPrefix(f.path, "db/")) {
			continue
		}
		specs = append(specs, f)
	}
	return specs
}

func writeRenderedFiles(dir string, files map[string][]byte) error {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeFile(filepath.Join(dir, filepath.FromSlash(name)), files[name]); err != nil {
			return err
		}
	}
	return nil
}
