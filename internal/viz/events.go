package viz

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// EventInventory describes only the supplied checkouts and host targets.
// Missing source or dynamic wiring must stay visible as a coverage gap.
type EventInventory struct {
	Host     string          `json:"host"`
	Targets  []string        `json:"targets"`
	Domains  []string        `json:"domains"`
	Coverage []EventCoverage `json:"coverage"`
	Entries  []EventEntry    `json:"entries"`
	Unknown  []string        `json:"unknown"`
}

// EventCoverage counts logical subscriptions, never physical replicas.
// An empty slice is meaningful only for this target and supplied domains.
type EventCoverage struct {
	Target             string   `json:"target"`
	Topic              string   `json:"topic"`
	EnabledSubscribers []string `json:"enabledSubscribers"`
}

// EventEntry separates declarations, call sites, Inbox bindings and
// unverified registrations. A known empty schema is [], an unknown one null.
// Version identifies this row's owner, not the other end of the delivery.
type EventEntry struct {
	ContractEvidence string           `json:"contractEvidence"` // verified, unverified, mismatch
	WorkerSource     string           `json:"workerSource,omitempty"`
	Published        string           `json:"published"`
	Target           string           `json:"target"`
	Domain           string           `json:"domain"`
	Topic            string           `json:"topic"`
	Kind             string           `json:"kind"` // schema, publish, inbox, dynamic
	Operation        string           `json:"operation,omitempty"`
	Source           string           `json:"source"`
	Contract         string           `json:"contract,omitempty"`
	Declaration      string           `json:"declaration,omitempty"`
	Format           int              `json:"format,omitempty"`
	Version          string           `json:"version"`
	VersionSource    string           `json:"versionSource"`
	Subscriber       string           `json:"subscriber,omitempty"`
	InboxID          string           `json:"inboxId,omitempty"`
	Workers          string           `json:"workers"` // enabled, disabled, unmounted, unknown
	Registration     string           `json:"registration"`
	Consumed         string           `json:"consumed"`
	Group            string           `json:"group"`
	Fields           []gen.EventField `json:"fields"`
}

const maxEventInput = 4 << 20

type eventProject struct {
	*manifest.Project
	mod                      *modfile.File
	modData, sums            []byte
	snapshot                 []workspace.File
	modulePath, contractPath string
	ops                      []gen.Operation
	schemas                  []gen.EventDeclaration
	sites                    []EventEntry
	mounts                   map[string]targetMounts // command -> static module list
}

// ScanEvents only reads the named source directories. It never executes
// project code, loads a Go workspace or queries a module proxy.
func ScanEvents(ctx context.Context, host string, domains []string) (EventInventory, error) {
	inv := EventInventory{Coverage: []EventCoverage{}, Entries: []EventEntry{}, Unknown: []string{}}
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
				site.ContractEvidence = "unverified"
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
		version, origin := eventVersion(h.mod, d.Module+"/contract")
		evidence := h.checkContract(d, version)
		for _, target := range inv.Targets {
			workers, source := h.workers(target, d)
			app, _ := h.TargetIn("cmd/" + target)
			for _, row := range d.sites {
				row.Target, row.Domain = target, d.Domain
				row.Workers, row.WorkerSource = workers, source
				// Generated Inbox handlers use Consumer(topic), so their task
				// reference is exactly the module-qualified topic. Selection
				// cannot enable a worker that was never mounted.
				if row.Kind == "inbox" && workers == "enabled" && app.Tasks != nil && !slices.Contains(app.Tasks, row.InboxID) {
					row.Workers = "disabled"
					row.WorkerSource = ".appkit.yml applications." + target + ".tasks"
				}
				row.Version, row.VersionSource, row.ContractEvidence = version, origin, evidence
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
	for _, e := range inv.Entries {
		if e.Topic == "" {
			continue
		}
		last := len(inv.Coverage) - 1
		if last < 0 || inv.Coverage[last].Target != e.Target || inv.Coverage[last].Topic != e.Topic {
			inv.Coverage = append(inv.Coverage, EventCoverage{Target: e.Target, Topic: e.Topic, EnabledSubscribers: []string{}})
			last++
		}
		if e.Kind == "inbox" && e.Workers == "enabled" {
			c := &inv.Coverage[last]
			if !slices.Contains(c.EnabledSubscribers, e.Subscriber) {
				c.EnabledSubscribers = append(c.EnabledSubscribers, e.Subscriber)
			}
		}
	}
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
		} else if row.ContractEvidence != "verified" {
			inv.Unknown = append(inv.Unknown, prefix+"contract declarations "+row.ContractEvidence)
		}
		if row.Fields == nil {
			inv.Unknown = append(inv.Unknown, prefix+row.Source+": no unique event schema")
		}
	}
}

func readEventProject(ctx context.Context, dir string) (p eventProject, err error) {
	p.mounts = map[string]targetMounts{}
	err = workspace.WithReadLock(ctx, dir, func() error {
		var e error
		p.Project, p.schemas, p.ops, p.snapshot, e = assembly.EventInputs(dir)
		if e != nil {
			return e
		}
		if p.Kind == "system" {
			data, f, e := workspace.ReadFile(dir, "go.mod", maxEventInput)
			if e != nil {
				return e
			}
			if f.Exists {
				p.modData = data
				p.mod, e = modfile.Parse("go.mod", data, nil)
				if e != nil || p.mod.Module == nil || p.mod.Module.Mod.Path != p.Module {
					return fmt.Errorf("invalid system go.mod")
				}
			}
			p.sums, _, _ = workspace.ReadFile(dir, "go.sum", maxEventInput)
		} else {
			// Optional local evidence. A read failure must never upgrade the
			// declaration to a verified contract or hide other source sites.
			mod, _, _ := workspace.ReadFile(dir, "go.mod", maxEventInput)
			contract, _, _ := workspace.ReadFile(dir, "contract/go.mod", maxEventInput)
			p.modulePath, p.contractPath = modfile.ModulePath(mod), modfile.ModulePath(contract)
		}
		for _, d := range p.schemas {
			row := EventEntry{Kind: "schema", Topic: d.Topic, Source: d.Source}
			row.bind(d)
			p.sites = append(p.sites, row)
		}
		// Local services preserve route-bound operations without a separate
		// interface definition. Use the resolved root from this same snapshot.
		root := assembly.APIFile
		for _, f := range p.snapshot {
			if f.Exists && strings.HasPrefix(f.Path, "contract/") && strings.HasSuffix(f.Path, ".appkit") && strings.Count(f.Path, "/") == 1 {
				root = f.Path
				break
			}
		}
		for _, o := range p.ops {
			if o.Inbox == "" {
				continue
			}
			source := root + "#operations." + o.Name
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

// checkContract uses the exact inputs parsed by assembly, without reopening
// their files. A verified module hash alone says nothing about the checkout.
func (h eventProject) checkContract(d eventProject, version string) string {
	if version == "" || d.modulePath == "" || d.contractPath == "" {
		return "unverified"
	}
	if d.modulePath != d.Module || d.contractPath != d.Module+"/contract" {
		return "mismatch"
	}
	archive, err := contractpin.Load(h.modData, h.sums, d.contractPath)
	if err != nil || archive.Version != version {
		return "unverified"
	}
	pinned := map[string][]byte{}
	for name, body := range archive.Files {
		if eventDeclarationFile(name) {
			pinned[name] = body
		}
	}
	if len(pinned) == 0 {
		return "unverified"
	}
	missing := false
	for _, state := range d.snapshot {
		name, ok := strings.CutPrefix(state.Path, "contract/")
		if !ok || !state.Exists || !eventDeclarationFile(name) {
			continue
		}
		body, ok := pinned[name]
		if !ok {
			missing = true
			continue
		}
		if fmt.Sprintf("sha256:%x", sha256.Sum256(body)) != state.Digest {
			return "mismatch"
		}
		delete(pinned, name)
	}
	if len(pinned) != 0 {
		return "mismatch"
	}
	if missing {
		return "unverified"
	}
	return "verified"
}

func eventDeclarationFile(name string) bool {
	return name == "contract.yaml" || strings.HasSuffix(name, ".appkit") || strings.HasSuffix(name, "/contract.yaml")
}

type targetMounts struct {
	source  string
	modules map[string]string
}

func (h eventProject) workers(target string, d eventProject) (string, string) {
	idx := slices.IndexFunc(h.Modules, func(m manifest.Module) bool { return m.Path == d.Module })
	if idx >= 0 && h.Modules[idx].Postgres != d.Postgres {
		return "unknown", ".appkit.yml modules: incompatible storage"
	}
	if len(h.Targets) == 0 {
		if idx < 0 {
			return "unmounted", ".appkit.yml modules"
		}
		return "enabled", fmt.Sprintf(".appkit.yml modules[%d]", idx)
	}
	mount := h.mounts[target]
	if mount.source == "" {
		return "unknown", "cmd/" + target
	}
	if mount.modules == nil {
		return "unknown", mount.source
	}
	state := mount.modules[d.Module]
	if state == "" {
		return "unmounted", mount.source
	}
	if idx < 0 {
		return "unknown", mount.source
	}
	return state, mount.source
}

func (inv EventInventory) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "host=%s targets=%s domains=%s\n", inv.Host, strings.Join(inv.Targets, ","), strings.Join(inv.Domains, ","))
	for _, e := range inv.Entries {
		fmt.Fprintf(&b, "%s/%s %s %s operation=%s source=%s contract=%s format=%d version=%s (%s) contractEvidence=%s declaration=%s workers=%s (%s) subscriber=%s inbox=%s group=%s published=%s registered=%s consumed=%s\n",
			e.Target, e.Domain, e.Kind, e.Topic, e.Operation, e.Source, e.Contract, e.Format, e.Version, e.VersionSource, e.ContractEvidence, e.Declaration, e.Workers, e.WorkerSource, e.Subscriber, e.InboxID, e.Group, e.Published, e.Registration, e.Consumed)
	}
	for _, c := range inv.Coverage {
		fmt.Fprintf(&b, "%s %s enabledSubscribers=[%s]\n", c.Target, c.Topic, strings.Join(c.EnabledSubscribers, ","))
	}
	for _, gap := range inv.Unknown {
		fmt.Fprintf(&b, "unknown: %s\n", gap)
	}
	return b.String()
}
