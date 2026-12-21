package assembly

import (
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

func (in *packageInputs) loadConsumerContracts(dir string, p *manifest.Project) error {
	var mod, sums []byte
	archives := map[string]*contractpin.Archive{}
	for _, pkg := range p.Packages {
		for _, use := range pkg.Consumes {
			if use.Methods == nil {
				continue
			}
			at := fmt.Sprintf(".appkit.yml:%d: %s %s.%s methods", use.MethodsLine, pkg.Path, use.Field, use.Type)
			if in.consumers == nil {
				in.consumers = map[string]ConsumerContract{}
				for _, lock := range []struct {
					name string
					data *[]byte
				}{{"go.mod", &mod}, {"go.sum", &sums}} {
					raw, f, err := workspace.ReadFile(dir, lock.name, maxFile)
					if err != nil || !f.Exists {
						return fmt.Errorf("%s 未核验：缺少可读的 %s", at, lock.name)
					}
					*lock.data = raw
					in.sources = append(in.sources, f)
				}
			}
			module := p.ContractModule(pkg.Path)
			a := archives[module]
			if a == nil {
				var err error
				a, err = contractpin.Load(mod, sums, module)
				if err != nil {
					return fmt.Errorf("%s 未核验：%w", at, err)
				}
				archives[module] = a
			}
			folder := strings.TrimPrefix(pkg.Path, module+"/")
			sources := map[string][]byte{}
			for name, b := range a.Files {
				if path.Dir(name) == folder {
					sources[path.Base(name)] = b
				}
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
