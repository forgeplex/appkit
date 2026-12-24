package assembly

import (
	"bytes"
	"fmt"
	"path"
	"strings"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// ConsumerContract records exactly the authority used for one restricted
// dependency. The approval snapshot binds these same signatures and pin.
type ConsumerContract struct {
	Version, Sum string
	Methods      []gen.ConsumerMethod
}

func (in *packageInputs) moduleLoader(dir string) func(string) (*contractpin.Archive, error) {
	var mod, sums []byte
	archives := map[string]*contractpin.Archive{}
	return func(module string) (*contractpin.Archive, error) {
		if mod == nil {
			for _, lock := range []struct {
				name string
				data *[]byte
			}{{"go.mod", &mod}, {"go.sum", &sums}} {
				raw, f, err := workspace.ReadFile(dir, lock.name, maxFile)
				if err != nil || !f.Exists {
					return nil, fmt.Errorf("%s 未核验：缺少可读的 %s", module, lock.name)
				}
				*lock.data = raw
				in.sources = append(in.sources, f)
			}
		}
		a := archives[module]
		if a == nil {
			var err error
			a, err = contractpin.Load(mod, sums, module)
			if err != nil {
				return nil, err
			}
			archives[module] = a
		}
		return a, nil
	}
}
func (in *packageInputs) loadConsumerContracts(dir string, p *manifest.Project) error {
	pinned := in.moduleLoader(dir)
	if err := in.resolveProtocols(p, pinned); err != nil {
		return err
	}
	load := func(pkgPath string) (map[string][]byte, error) {
		module := p.ContractModule(pkgPath)
		if module == "" || module == p.Module+"/contract" || !p.AllowsImport(pkgPath) {
			return nil, fmt.Errorf("unapproved external contract %s", pkgPath)
		}
		a, err := pinned(module)
		if err != nil {
			return nil, err
		}
		folder := strings.TrimPrefix(pkgPath, module+"/")
		sources := map[string][]byte{}
		for name, b := range a.Files {
			if path.Dir(name) == folder {
				sources[path.Base(name)] = b
			}
		}
		return sources, nil
	}
	if len(in.domain) > 0 {
		in.typeImports = map[string]bool{}
		in.loadTypes = func(pkg string) (map[string][]byte, error) {
			files, err := load(pkg)
			if err != nil {
				return nil, err
			}
			// A real Go package lets tidy retain the exact module and its sums.
			// Consumers never compile the marker into the application binary.
			marker := "contract/" + path.Base(pkg) + "/" + typeMarker
			if !bytes.Equal(files[typeMarker], mark(marker, []byte("package "+path.Base(pkg)+"\n"))) {
				return nil, fmt.Errorf("%s: regenerate and publish shared types with appkit gen app", pkg)
			}
			in.typeImports[pkg] = true
			out := map[string][]byte{}
			for name, b := range files {
				if strings.HasSuffix(name, ".appkit") {
					out[pkg+"/"+name] = b
				}
			}
			return out, nil
		}
	}
	for _, pkg := range p.Packages {
		for _, use := range pkg.Consumes {
			if use.Methods == nil {
				continue
			}
			at := fmt.Sprintf(".appkit.yml:%d: %s %s.%s methods", use.MethodsLine, pkg.Path, use.Field, use.Type)
			if in.consumers == nil {
				in.consumers = map[string]ConsumerContract{}
			}
			sources, err := load(pkg.Path)
			if err != nil {
				return fmt.Errorf("%s 未核验：%w", at, err)
			}
			a, err := pinned(p.ContractModule(pkg.Path))
			if err != nil {
				return fmt.Errorf("%s 未核验：%w", at, err)
			}
			methods, err := gen.SelectConsumerMethods(sources, use.Type, use.Methods)
			if err != nil {
				return fmt.Errorf("%s (%s): %w", at, a.Version, err)
			}
			in.consumers[use.Field] = ConsumerContract{Version: a.Version, Sum: a.Sum, Methods: methods}
		}
	}
	return nil
}
