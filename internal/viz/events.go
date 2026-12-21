package viz

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// EventInventory describes only the supplied checkouts and host targets.
// Missing source or dynamic wiring must stay visible as a coverage gap.
type EventInventory struct {
	Host    string       `json:"host"`
	Targets []string     `json:"targets"`
	Domains []string     `json:"domains"`
	Entries []EventEntry `json:"entries"`
	Unknown []string     `json:"unknown"`
}

// EventEntry separates declarations, call sites, Inbox bindings and
// unverified registrations. A known empty schema is [], an unknown one null.
// Version identifies this row's owner, not the other end of the delivery.
type EventEntry struct {
	WorkerSource  string           `json:"workerSource,omitempty"`
	Published     string           `json:"published"`
	Target        string           `json:"target"`
	Domain        string           `json:"domain"`
	Topic         string           `json:"topic"`
	Kind          string           `json:"kind"` // schema, publish, inbox, dynamic
	Operation     string           `json:"operation,omitempty"`
	Source        string           `json:"source"`
	Contract      string           `json:"contract,omitempty"`
	Declaration   string           `json:"declaration,omitempty"`
	Format        int              `json:"format,omitempty"`
	Version       string           `json:"version"`
	VersionSource string           `json:"versionSource"`
	Subscriber    string           `json:"subscriber,omitempty"`
	InboxID       string           `json:"inboxId,omitempty"`
	Workers       string           `json:"workers"` // enabled, disabled, unmounted, unknown
	Registration  string           `json:"registration"`
	Consumed      string           `json:"consumed"`
	Group         string           `json:"group"`
	Fields        []gen.EventField `json:"fields"`
}

const maxEventInput = 4 << 20

type eventProject struct {
	*manifest.Project
	mod     *modfile.File
	ops     []gen.Operation
	schemas []gen.EventDeclaration
	sites   []EventEntry
	mounts  map[string]map[string]string // command -> imported module -> worker state
}

// ScanEvents only reads the named source directories. It never executes
// project code, loads a Go workspace or queries a module proxy.
func ScanEvents(ctx context.Context, host string, domains []string) (EventInventory, error) {
	inv := EventInventory{Entries: []EventEntry{}, Unknown: []string{}}
	h, err := readEventProject(ctx, host)
	if err != nil || h.Kind != "system" {
		return inv, fmt.Errorf("events: check the system declaration and source files")
	}
	inv.Host = h.System
	for _, target := range h.Targets {
		inv.Targets = append(inv.Targets, target.Name)
	}
	if len(inv.Targets) == 0 {
		inv.Targets = []string{h.System}
	}
	slices.Sort(inv.Targets)
	for _, target := range inv.Targets {
		for _, site := range h.sites {
			if site.Target == "" || site.Target == target {
				site.Target, site.Domain, site.Workers = target, h.System, "unknown"
				inv.add(site)
			}
		}
	}
	seen := map[string]bool{}
	for i, dir := range domains {
		d, err := readEventProject(ctx, dir)
		if err != nil || d.Kind != "domain" || seen[d.Module] || slices.Contains(inv.Domains, d.Domain) {
			return inv, fmt.Errorf("events: check domain %d declaration, source files and unique ownership", i+1)
		}
		seen[d.Module] = true
		inv.Domains = append(inv.Domains, d.Domain)
		for _, target := range inv.Targets {
			workers, source := h.workers(target, d)
			version, origin := eventVersion(h.mod, d.Module+"/contract")
			for _, row := range d.sites {
				row.Target, row.Domain = target, d.Domain
				row.Workers, row.WorkerSource = workers, source
				row.Version, row.VersionSource = version, origin
				inv.add(row)
			}
		}
	}
	for i, m := range h.Modules {
		if !seen[m.Path] {
			inv.Unknown = append(inv.Unknown, fmt.Sprintf(".appkit.yml modules[%d]: domain checkout not supplied", i))
		}
	}
	slices.Sort(inv.Domains)
	slices.Sort(inv.Unknown)
	inv.Unknown = slices.Compact(inv.Unknown)
	slices.SortStableFunc(inv.Entries, func(a, b EventEntry) int {
		return cmp.Or(cmp.Compare(a.Target, b.Target), cmp.Compare(a.Topic, b.Topic), cmp.Compare(a.Domain, b.Domain),
			cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Source, b.Source), cmp.Compare(a.Operation, b.Operation))
	})
	return inv, nil
}

func (inv *EventInventory) add(row EventEntry) {
	row.Published, row.Registration, row.Consumed, row.Group = "unknown", "unknown", "unknown", "unknown"
	inv.Entries = append(inv.Entries, row)
	prefix := row.Target + "/" + row.Domain + " "
	if row.Kind == "dynamic" {
		inv.Unknown = append(inv.Unknown, prefix+row.Source+": dynamic call or registration")
	} else {
		if row.Workers == "unknown" {
			inv.Unknown = append(inv.Unknown, prefix+"worker selection unknown")
		}
		if row.Version == "" {
			inv.Unknown = append(inv.Unknown, prefix+row.VersionSource)
		}
		if row.Fields == nil {
			inv.Unknown = append(inv.Unknown, prefix+row.Source+": no unique event schema")
		}
	}
}

func readEventProject(ctx context.Context, dir string) (p eventProject, err error) {
	p.mounts = map[string]map[string]string{}
	err = workspace.WithReadLock(ctx, dir, func() error {
		var e error
		p.Project, p.schemas, p.ops, e = assembly.EventInputs(dir)
		if e != nil {
			return e
		}
		if p.Kind == "system" {
			data, f, e := workspace.ReadFile(dir, "go.mod", maxEventInput)
			if e != nil {
				return e
			}
			if f.Exists {
				p.mod, e = modfile.Parse("go.mod", data, nil)
				if e != nil || p.mod.Module == nil || p.mod.Module.Mod.Path != p.Module {
					return fmt.Errorf("invalid system go.mod")
				}
			}
		}
		for _, d := range p.schemas {
			row := EventEntry{Kind: "schema", Topic: d.Topic, Source: d.Source}
			row.bind(d)
			p.sites = append(p.sites, row)
		}
		for _, o := range p.ops {
			if o.Inbox == "" {
				continue
			}
			source := assembly.APIFile + "#operations." + o.Name
			if o.Declaration != nil {
				source = o.Declaration.Location
			}
			p.sites = append(p.sites, EventEntry{Kind: "inbox", Topic: o.Inbox, Operation: o.Name, Source: source, Declaration: source,
				Contract: "api", Format: 1, Subscriber: p.Domain + "." + o.Name, InboxID: p.Domain + "." + o.Inbox, Fields: o.InboxFields()})
		}
		return p.calls(ctx, dir)
	})
	return p, err
}

func (e *EventEntry) bind(d gen.EventDeclaration) {
	e.Contract, e.Declaration, e.Format, e.Fields = d.Package, d.Source, d.Format, d.Fields
}

// The exact host require is declaration evidence, not a claim that MVS
// selected it or that an arbitrary checkout equals a released artifact.
func eventVersion(m *modfile.File, module string) (string, string) {
	if m == nil {
		return "", "host go.mod missing"
	}
	var found *modfile.Require
	for _, r := range m.Require {
		if r.Mod.Path == module {
			if found != nil {
				return "", "host go.mod: ambiguous contract requirements"
			}
			found = r
		}
	}
	if found == nil {
		return "", "host go.mod: contract requirement missing"
	}
	for _, r := range m.Replace {
		if r.Old.Path == module && (r.Old.Version == "" || r.Old.Version == found.Mod.Version) {
			return "", fmt.Sprintf("host go.mod:%d replace", r.Syntax.Start.Line)
		}
	}
	for _, r := range m.Exclude {
		if r.Mod == found.Mod {
			return "", fmt.Sprintf("host go.mod:%d exclude", r.Syntax.Start.Line)
		}
	}
	return found.Mod.Version, fmt.Sprintf("host go.mod:%d require", found.Syntax.Start.Line)
}

func (h eventProject) workers(target string, d eventProject) (string, string) {
	idx := slices.IndexFunc(h.Modules, func(m manifest.Module) bool { return m.Path == d.Module })
	if idx < 0 {
		return "unmounted", ".appkit.yml modules"
	}
	if len(h.Targets) == 0 {
		if h.Modules[idx].Postgres != d.Postgres {
			return "unknown", ".appkit.yml modules: incompatible storage"
		}
		return "enabled", fmt.Sprintf(".appkit.yml modules[%d]", idx)
	}
	source := "cmd/" + target
	state := h.mounts[target][d.Module]
	if state == "" {
		return "unknown", source
	}
	return state, source
}

func (inv EventInventory) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "host=%s targets=%s domains=%s\n", inv.Host, strings.Join(inv.Targets, ","), strings.Join(inv.Domains, ","))
	for _, e := range inv.Entries {
		fmt.Fprintf(&b, "%s/%s %s %s operation=%s source=%s contract=%s format=%d version=%s (%s) declaration=%s workers=%s (%s) subscriber=%s inbox=%s group=%s published=%s registered=%s consumed=%s\n",
			e.Target, e.Domain, e.Kind, e.Topic, e.Operation, e.Source, e.Contract, e.Format, e.Version, e.VersionSource, e.Declaration, e.Workers, e.WorkerSource, e.Subscriber, e.InboxID, e.Group, e.Published, e.Registration, e.Consumed)
	}
	for _, gap := range inv.Unknown {
		fmt.Fprintf(&b, "unknown: %s\n", gap)
	}
	return b.String()
}
