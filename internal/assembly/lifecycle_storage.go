package assembly

import (
	"fmt"
	"github.com/forgeplex/appkit/internal/workspace"
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

var lifecycleTable = regexp.MustCompile("^[a-z][a-z0-9_]{0,62}$")

func lifecycleAdapter(p *manifest.Project, name string) ([]byte, error) {
	if !lifecycleTable.MatchString(name) {
		return nil, fmt.Errorf("invalid lifecycle table %q", name)
	}
	code := fmt.Sprintf(`package postgres
 import(
 "context"
 "github.com/forgeplex/appkit/audit"
 aggregate %q
 )
 func(w *Writer)Advance%s(ctx context.Context,id string,version int64,t aggregate.Transition)error{
 action,before,after:=t.Values()
 return audit.Advance(ctx,w.db,%q,%q,audit.Transition{ID:id,Version:version,Action:action,Before:before,After:after})
 }`, p.Module+"/internal/"+p.Domain+"/aggregate/"+name, strings.ToUpper(name[:1])+name[1:], p.Domain, name)
	return format.Source([]byte(code))
}

func lifecycleFiles(dir string, m model, out map[string][]byte, before map[string]workspace.File, changes *[]workspace.Change, listRetired bool) error {
	if m.Kind != "domain" {
		return nil
	}
	if err := lifecycleSources(dir, m.Project, m.Postgres && (len(m.Protocols) == 0 || m.Writes), out, before, changes, listRetired); err != nil {
		return err
	}
	const prefix = "internal/postgres/"
	entries, err := os.ReadDir(filepath.Join(dir, prefix))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, "lifecycle_") || !strings.HasSuffix(name, ".gen.go") {
			continue
		}
		path := prefix + name
		if out[path] != nil {
			continue
		}
		data, _, err := workspace.ReadFile(dir, path, maxFile)
		if err != nil {
			return err
		}
		if changes == nil && !listRetired || changes != nil && !intact(path, data) {
			return fmt.Errorf("%s: unexpected lifecycle adapter", path)
		}
		out[path] = nil
	}
	return nil
}
