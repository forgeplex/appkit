// Package upgradeplan describes the declared dependency order of an explicit
// set of checkouts. It never runs Go, executes checkout code or fetches modules.
package upgradeplan

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/contractpin"
	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
)

type Inputs struct {
	Roots, Contracts []string
	Target           string
}

type Report struct {
	Target       string     `json:"target,omitempty"`
	Delta        *Delta     `json:"delta,omitempty"`
	Scope        string     `json:"scope"`
	Resolution   string     `json:"mvs"`
	Wire         string     `json:"wire"`
	Modules      []Module   `json:"modules"`
	Dependencies []Edge     `json:"dependencies"`
	Waves        [][]string `json:"waves"`
	Blocked      []string   `json:"blocked,omitempty"`
	NeedsReview  bool       `json:"needs_review"`
}
type Module struct {
	Source string            `json:"go_sha256,omitempty"`
	Pins   map[string]string `json:"pins,omitempty"`
	Path   string            `json:"path"`
	Kind   string            `json:"kind"`
	AppKit string            `json:"appkit_require,omitempty"`
	Issues []string          `json:"issues,omitempty"`
}
type Edge struct {
	Consumer   string        `json:"consumer"`
	Dependency string        `json:"dependency"`
	Require    string        `json:"require,omitempty"`
	Indirect   bool          `json:"indirect,omitempty"`
	Sum        string        `json:"sum,omitempty"`
	Baseline   string        `json:"baseline,omitempty"`
	Packages   []PackageDiff `json:"packages,omitempty"`
	Missing    []string      `json:"missing_in_candidate,omitempty"`
	Issues     []string      `json:"issues,omitempty"`
}

// Inspect locks each input only while reading it. Supply immutable checkouts
// for a reproducible comparison across repositories.
func Inspect(ctx context.Context, in Inputs) (Report, error) {
	r := Report{Target: in.Target, Scope: "explicit_roots_only", Resolution: "not_verified", Wire: "not_verified", Dependencies: []Edge{}, Waves: [][]string{}}
	if in.Target != "" && !frameworkpin.Release(in.Target) {
		return Report{}, fmt.Errorf("-target 需要正式版 vX.Y.Z")
	}
	if len(in.Roots)+len(in.Contracts) == 0 {
		return Report{}, fmt.Errorf("至少需要一个模块根目录")
	}
	all := map[string]*source{}
	for i, root := range slices.Concat(in.Roots, in.Contracts) {
		err := workspace.WithReadLock(ctx, root, func() error {
			sources, err := readRoot(root, i >= len(in.Roots))
			if err != nil {
				return err
			}
			for _, s := range sources {
				if in.Target != "" {
					for _, dep := range frameworkpin.Paths(frameworkpin.Root) {
						if version, ok := s.Pins[dep]; ok && version != in.Target {
							s.Issues = append(s.Issues, "target_mismatch "+dep)
						}
					}
					if len(s.Pins) == 0 {
						s.Issues = append(s.Issues, "target_missing")
					}
				}
				if all[s.Path] != nil {
					return fmt.Errorf("重复模块 %s", s.Path)
				}
				all[s.Path] = s
			}
			return nil
		})
		if err != nil {
			return Report{}, err
		}
	}
	names := slices.Sorted(maps.Keys(all))
	compared := map[string]bool{}
	waits := map[string]map[string]bool{}
	for _, name := range names {
		s := all[name]
		waits[name] = map[string]bool{}
		deps := s.dependencies(all)
		for _, dep := range slices.Sorted(maps.Keys(deps)) {
			if err := ctx.Err(); err != nil {
				return Report{}, err
			}
			target := all[dep]
			e := Edge{Consumer: name, Dependency: dep}
			if pin := deps[dep]; pin != nil {
				e.Require = pin.Mod.Version
				e.Indirect = pin.Indirect
			} else {
				e.Issues = append(e.Issues, "missing_require")
			}
			if target == nil {
				e.Issues = append(e.Issues, "outside_inputs")
			} else {
				waits[name][dep] = true
				if target.Kind == "contract" {
					compared[dep] = true
					e.inspectContract(s, target)
				} else if s.project != nil && s.project.Contracts == dep {
					e.Baseline = "unverified"
					e.Issues = append(e.Issues, "shared_contract_unverified")
				}
			}
			r.Dependencies = append(r.Dependencies, e)
		}
	}
	for _, name := range names {
		s := all[name]
		if s.Kind == "contract" && !compared[name] {
			s.Issues = append(s.Issues, "no_consumer_pin")
		}
		r.Modules = append(r.Modules, s.Module)
	}
	for len(waits) > 0 {
		var ready []string
		for _, name := range slices.Sorted(maps.Keys(waits)) {
			if len(waits[name]) == 0 {
				ready = append(ready, name)
			}
		}
		if len(ready) == 0 {
			r.Blocked = slices.Sorted(maps.Keys(waits))
			break
		}
		r.Waves = append(r.Waves, ready)
		for _, done := range ready {
			delete(waits, done)
		}
		for _, pending := range waits {
			for _, done := range ready {
				delete(pending, done)
			}
		}
	}
	r.NeedsReview = len(r.observations().issues) > 0
	return r, nil
}

// Nil denotes a manifest reference for which go.mod supplies no pin.
func (s *source) dependencies(all map[string]*source) map[string]*modfile.Require {
	deps := map[string]*modfile.Require{}
	if p := s.project; p != nil {
		for _, m := range p.Modules {
			deps[m.Path] = nil
		}
		for _, pkg := range p.Packages {
			if m := p.ContractModule(pkg.Path); m != "" {
				deps[m] = nil
			}
		}
	}
	for _, r := range s.file.Require {
		path := r.Mod.Path
		if _, declared := deps[path]; declared || all[path] != nil || strings.HasSuffix(path, "/contract") || s.project != nil && s.project.Contracts == path {
			deps[path] = r
		}
	}
	return deps
}

func (e *Edge) inspectContract(consumer, target *source) {
	if p := consumer.project; p != nil {
		for _, pkg := range p.Packages {
			if p.ContractModule(pkg.Path) != target.Path {
				continue
			}
			src := target.packages[pkg.Path]
			if src == nil {
				e.Missing = append(e.Missing, pkg.Path)
				continue
			}
			if src.unknown {
				continue
			}
			checkType := func(name string) bool {
				if !src.services[name] {
					e.Missing = append(e.Missing, pkg.Path+"."+name)
					return false
				}
				return true
			}
			for _, instance := range pkg.Provides {
				checkType(instance.Type)
			}
			for _, remote := range pkg.Remotes {
				checkType(remote.Type)
			}
			for _, use := range pkg.Consumes {
				if !checkType(use.Type) {
					continue
				}
				for _, method := range use.Methods {
					key := use.Type + "." + method
					if src.methods[key] == "" {
						e.Missing = append(e.Missing, pkg.Path+"."+key)
					}
				}
			}
		}
		slices.Sort(e.Missing)
		e.Missing = slices.Compact(e.Missing)
	}
	a, err := contractpin.Load(consumer.mod, consumer.sums, target.Path)
	if err != nil {
		e.Baseline = "unverified"
		e.Issues = append(e.Issues, err.Error())
		return
	}
	e.Sum = a.Sum
	e.Baseline = "zip_matches_go_sum"
	old := inventory{}
	for name, data := range a.Files {
		old.add(target.Path, name, data)
	}
	if len(old) == 0 {
		e.Issues = append(e.Issues, "no_baseline_go_packages")
	}
	e.Packages = compare(old, target.packages)
}
