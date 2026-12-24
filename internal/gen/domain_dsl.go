package gen

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/manifest"
)

// Definition preserves semantic names and diagnostics after lowering to Operation.
type Definition struct {
	policy             *methodPolicy
	Query              string
	Command            string
	Resource           string
	Input              string
	Output             string
	Permission         string
	Confirmation       string
	Inbox              string
	AwaitJob           string `yaml:"awaitJob"`
	Location           string `yaml:"-"`
	PermissionLocation string `yaml:"-"`
	Label              string `yaml:"-"`
}

type domainSource struct {
	Version     int
	Domain      string
	Permissions map[string]string
	Types       map[string]map[string]wire.Rule
	Operations  map[string]Definition
	Events      []eventDef
	Errors      []codeDef
}

// DomainContract is the normalized domain including definitions that no
// operation currently references. Catalog membership never implies a grant.
type DomainContract struct {
	LocalService bool
	Events       []EventDeclaration
	Errors       []ErrorDeclaration
	Operations   []Operation
	Protocols    []Protocol
	SDK          map[string][]byte
	Labels       map[string]string
}

// ParseDomain uses the same semantic checks, execution model and SDK renderer as
// operations in contract.yaml. No intermediate declaration is written to disk.
func ParseDomain(p *manifest.Project, files map[string][]byte) (DomainContract, error) {
	return CurrentDSL.ParseDomainImports(p, files, nil)
}
func (syntax DSLInput) ParseDomainImports(p *manifest.Project, files map[string][]byte, load PackageLoader) (DomainContract, error) {
	doc, err := syntax.domainDocumentWithImports(p, files, load)
	if err != nil {
		return DomainContract{}, err
	}
	return renderDomain(p, doc)
}

func renderDomain(p *manifest.Project, doc *contractDoc) (DomainContract, error) {
	ops, protocols, sdk, err := renderOperations(p, doc)
	if err != nil {
		return DomainContract{}, err
	}
	return DomainContract{LocalService: doc.localService, Operations: ops, Protocols: protocols, SDK: sdk, Labels: doc.labels, Errors: doc.errorDeclarations(), Events: eventDeclarations(doc.Package, "contract/contract.yaml", doc.Version, doc.Events, doc.Types)}, nil
}

func domainDocument(p *manifest.Project, files map[string][]byte) (*contractDoc, error) {
	return CurrentDSL.domainDocumentWithImports(p, files, nil)
}
func (syntax DSLInput) domainDocumentWithImports(p *manifest.Project, files map[string][]byte, load PackageLoader) (*contractDoc, error) {
	if p.Kind != "domain" || len(files) == 0 {
		return nil, fmt.Errorf("expected contract/*.appkit in a domain")
	}
	d := contractDoc{Version: 1, System: p.Domain}
	sources, types, err := syntax.linkSources(p, files, load)
	if err != nil {
		return nil, err
	}
	labels := map[string]string{}
	locations := map[string]string{}
	defs := map[string]Definition{}
	var docs map[string]fieldDocs
	for _, path := range slices.Sorted(maps.Keys(sources)) {
		src := sources[path]
		docs = src.docs
		if src.service != nil {
			if len(sources) != 1 || len(src.Permissions) > 0 {
				return nil, fmt.Errorf("%s: a domain service requires one root file and inline access policies", path)
			}
			return src.service.document(path, src, types)
		}
		for name, def := range src.Operations {
			if def.policy != nil {
				return nil, fmt.Errorf("%s: %s needs a domain service", path, name)
			}
		}
		for i := range src.Events {
			src.Events[i].file = path
		}
		d.Events = append(d.Events, src.Events...)
		for i := range src.Errors {
			src.Errors[i].file = path
		}
		d.Errors = append(d.Errors, src.Errors...)
		for _, key := range slices.Sorted(maps.Keys(src.locations)) {
			section, name, _ := strings.Cut(key, ".")
			loc := src.locations[key]
			if prev := locations[key]; prev != "" {
				return nil, fmt.Errorf("%s: duplicate %s (first at %s)", loc, key, prev)
			}
			locations[key] = loc
			switch section {
			case "permissions":
				if !fieldName.MatchString(name) || strings.TrimSpace(src.Permissions[name]) == "" {
					return nil, fmt.Errorf("%s: invalid permission %q", loc, name)
				}
				labels[name] = src.Permissions[name]
			case "operations":
				def := src.Operations[name]
				def.Location = loc
				defs[name] = def
			}
		}
	}
	if len(defs) == 0 && len(files) == 1 && len(types)+len(labels)+len(d.Events)+len(d.Errors) == 0 {
		// The empty domain created by new domain has no operations yet.
		d.Operations = []Operation{}
	} else if len(defs) == 0 {
		return nil, fmt.Errorf("contract/*.appkit: no operations")
	}
	d.labels = map[string]string{}
	symbols := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(labels)) {
		symbol := OperationField(name)
		if symbols[symbol] {
			return nil, fmt.Errorf("%s: duplicate permission constant Perm%s", locations["permissions."+name], symbol)
		}
		symbols[symbol] = true
		d.labels[p.Domain+":"+name] = labels[name]
	}
	for _, name := range slices.Sorted(maps.Keys(defs)) {
		def := defs[name]
		def.Label = labels[def.Permission]
		def.PermissionLocation = locations["permissions."+def.Permission]
		op, err := def.operation(p.Domain, name, types)
		op.inputDocs, op.outputDocs = docs[def.Input], docs[def.Output]
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", def.Location, name, err)
		}
		d.Operations = append(d.Operations, op)
	}
	return resolveDocument("contract/*.appkit", d)
}

func (def Definition) operation(domain, name string, types map[string]map[string]wire.Rule) (Operation, error) {
	if !opName.MatchString(name) {
		return Operation{}, fmt.Errorf("invalid operation name")
	}
	if def.Label == "" {
		return Operation{}, fmt.Errorf("declare permission %q in permissions", def.Permission)
	}
	if (def.Query == "") == (def.Command == "") {
		return Operation{}, fmt.Errorf("choose exactly one query or command")
	}
	o := Operation{Declaration: &def, Resource: domain + "/v1/" + def.Resource, Name: name, Permission: domain + ":" + def.Permission, Confirmation: def.Confirmation, Inbox: def.Inbox, AwaitJob: def.AwaitJob, Action: def.Query + def.Command, Input: map[string]string{}, Rules: map[string]wire.Rule{}}
	// A read by ID needs a trusted object binding. Other typed queries
	// can take arbitrary filters or no input at all.
	if _, byID := types[def.Input]["id"]; byID && o.Action == "read" {
		o.Input["id"] = "path.id"
	}
	if err := o.route(domain); err != nil {
		return Operation{}, err
	}
	if def.Query != "" && o.Kind != "query" || def.Command != "" && !o.Write() && !o.Dispatch() {
		return Operation{}, fmt.Errorf("action %s disagrees with query/command", o.Action)
	}
	in, ok := types[def.Input]
	if !ok {
		return Operation{}, fmt.Errorf("declare input type %q", def.Input)
	}
	out, ok := types[def.Output]
	if !ok || len(out) == 0 {
		return Operation{}, fmt.Errorf("declare a nonempty output type %q", def.Output)
	}
	// Internal validation still expects the canonical source for each action.
	// The host must supply an independent, complete binding before HTTP use.
	for f, r := range in {
		loc := "query"
		if f == "id" && strings.Contains(o.Path, "/{id}") {
			loc = "path"
		} else if o.acceptsBody() {
			loc = "body"
		}
		o.Input[f] = loc + "." + f
		if !reflect.DeepEqual(r, wire.Rule{}) {
			o.Rules[f] = r
		}
	}
	for _, f := range slices.Sorted(maps.Keys(out)) {
		r := out[f]
		if prev, exists := in[f]; exists && !reflect.DeepEqual(prev, r) {
			return Operation{}, fmt.Errorf("conflicting input/output rule for %s", f)
		}
		if !reflect.DeepEqual(r, wire.Rule{}) {
			o.Rules[f] = r
		}
		o.Output = append(o.Output, f)
	}
	return o, nil
}
