package upgradeplan

import (
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/frameworkpin"
	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/module"
)

// Delta compares findings, not raw version strings. Losing the ability to
// check a previously reviewed item must never be reported as resolving it.
type Delta struct {
	Added    []string `json:"added"`
	Existing []string `json:"existing"`
	Resolved []string `json:"resolved"`
	Lost     []string `json:"lost"`
}

type observations struct {
	scope   map[string]bool   // false means the item is present, but unverified
	issues  map[string]string // finding -> scope
	digests map[string]string // source-sensitive finding -> Go body digest
}

// Both absolute and incremental checks use the same set of findings.
func (r Report) observations() observations {
	o := observations{map[string]bool{}, map[string]string{}, map[string]string{}}
	add := func(key, issue string) { o.issues[key+" "+issue] = key }
	if r.Target != "" {
		o.scope["target"] = true
	}
	contracts := map[string]string{}
	for _, m := range r.Modules {
		contracts[m.Path] = m.Source
		key := "module " + m.Path
		o.scope[key] = true
		if m.Kind != "module" {
			o.scope[key+" "+m.Kind] = true
		}
		for name := range m.Pins {
			o.scope[key+" pin "+name] = true
		}
		for _, msg := range m.Issues {
			scope := key
			if pin, ok := strings.CutPrefix(msg, "target_mismatch "); ok {
				scope += " pin " + pin
			}
			o.issues[key+" "+msg] = scope
			if msg == "no_consumer_pin" {
				o.digests[key+" "+msg] = m.Source
			}
		}
	}
	for _, name := range r.Blocked {
		add("module "+name, "blocked")
	}
	for _, e := range r.Dependencies {
		key := "edge " + e.Consumer + " " + e.Dependency
		o.scope[key] = e.Baseline != "unverified" && !slices.Contains(e.Issues, "outside_inputs")
		for _, msg := range e.Issues {
			add(key, msg)
			if e.Baseline == "unverified" {
				o.digests[key+" "+msg] = contracts[e.Dependency]
			}
		}
		for _, symbol := range e.Missing {
			add(key, "missing "+symbol)
		}
		for _, p := range e.Packages {
			pkg := key + " package " + p.Path
			o.scope[pkg] = p.Status != "unverified"
			if p.Status == "unverified" {
				// Missing symbols aren't checked on unknown source.
				o.scope[key] = false
			}
			if p.Status == "same" || p.Status == "ownership_only" {
				continue
			}
			add(pkg, p.Status)
			o.digests[pkg+" "+p.Status] = p.Change
			for _, m := range p.Added {
				add(pkg, "method_added "+m)
			}
			for _, m := range p.Removed {
				add(pkg, "method_removed "+m)
			}
			for _, m := range p.Changed {
				add(pkg, "signature_changed "+m)
			}
		}
	}
	return o
}

// Compare reads only a caller-provided, trusted report, never one discovered
// in the candidate checkout. Prior decisions in its delta are not inherited.
func (r *Report) Compare(file string) error {
	data, state, err := workspace.ReadFile(filepath.Dir(file), filepath.Base(file), 16<<20)
	if err != nil || !state.Exists {
		return fmt.Errorf("升级基线不可读，请检查路径、大小及文件类型")
	}
	var base struct {
		Report
		Review *bool `json:"needs_review"`
	}
	if json.Unmarshal(data, &base, json.RejectUnknownMembers(true)) != nil || base.Review == nil || !base.valid(*base.Review) {
		return fmt.Errorf("升级基线不完整、重复或格式不受支持")
	}
	old, now := base.observations(), r.observations()
	diff := &Delta{[]string{}, []string{}, []string{}, []string{}}
	for key := range now.issues {
		_, existed := old.issues[key]
		switch {
		case !existed:
			diff.Added = append(diff.Added, key)
		case old.digests[key] == "" && now.digests[key] != "":
			diff.Lost = append(diff.Lost, "missing_baseline_digest "+key)
		case old.digests[key] != now.digests[key]:
			diff.Added = append(diff.Added, key)
		default:
			diff.Existing = append(diff.Existing, key)
		}
	}
	for key, known := range old.scope {
		if current, ok := now.scope[key]; !ok || known && !current {
			diff.Lost = append(diff.Lost, key)
		}
	}
	for key, scope := range old.issues {
		if _, ok := now.issues[key]; !ok && now.scope[scope] && (r.Target != "" || !strings.Contains(key, " target_")) {
			diff.Resolved = append(diff.Resolved, key)
		}
	}
	slices.Sort(diff.Added)
	slices.Sort(diff.Existing)
	slices.Sort(diff.Resolved)
	slices.Sort(diff.Lost)
	r.Delta = diff
	r.NeedsReview = len(now.issues) > 0 || len(diff.Lost) > 0
	return nil
}

// A target is an explicit requirement of the current invocation. Neither a
// pre-existing mismatch nor an override is a waiver.
func (r Report) NeedsNewReview() bool {
	if r.Delta == nil || len(r.Delta.Added)+len(r.Delta.Lost) > 0 {
		return true
	}
	if r.Target != "" {
		for _, m := range r.Modules {
			for _, issue := range m.Issues {
				if strings.HasPrefix(issue, "target_") || issue == "resolution_overrides" {
					return true
				}
			}
		}
	}
	return false
}

func (r *Report) valid(needsReview bool) bool {
	if r.Scope != "explicit_roots_only" || r.Resolution != "not_verified" || r.Wire != "not_verified" || len(r.Modules) == 0 || r.Dependencies == nil || r.Waves == nil || r.Target != "" && !frameworkpin.Release(r.Target) {
		return false
	}
	seen := map[string]bool{}
	for i, m := range r.Modules {
		if module.CheckImportPath(m.Path) != nil || seen[m.Path] || !slices.Contains([]string{"module", "contract", "domain", "system"}, m.Kind) {
			return false
		}
		seen[m.Path] = true
		if !distinct(m.Issues) || m.Source != "" && (m.Kind != "contract" || !validDigest(m.Source)) {
			return false
		}
		// v0.25.6 reports include only the main requirement.
		if m.Pins == nil && m.AppKit != "" {
			m.Pins = map[string]string{frameworkpin.Root: m.AppKit}
			r.Modules[i].Pins = m.Pins
		}
		if m.Pins[frameworkpin.Root] != m.AppKit {
			return false
		}
		for name, v := range m.Pins {
			if !frameworkpin.Is(name) || module.Check(name, v) != nil {
				return false
			}
		}
	}
	deps := map[[2]string]bool{}
	for _, e := range r.Dependencies {
		key := [2]string{e.Consumer, e.Dependency}
		if !seen[e.Consumer] || module.CheckImportPath(e.Dependency) != nil || deps[key] {
			return false
		}
		deps[key] = true
		if !distinct(e.Missing) || !distinct(e.Issues) || seen[e.Dependency] == slices.Contains(e.Issues, "outside_inputs") {
			return false
		}
		switch e.Baseline {
		case "zip_matches_go_sum":
			if !strings.HasPrefix(e.Sum, "h1:") || module.Check(e.Dependency, e.Require) != nil || len(e.Packages) == 0 && len(e.Issues) == 0 {
				return false
			}
		case "", "unverified":
			if e.Sum != "" || len(e.Packages) != 0 || e.Baseline == "unverified" && len(e.Issues) == 0 {
				return false
			}
		default:
			return false
		}
		packages := map[string]bool{}
		for _, p := range e.Packages {
			if (p.Path != e.Dependency && !strings.HasPrefix(p.Path, e.Dependency+"/")) || module.CheckImportPath(p.Path) != nil || packages[p.Path] || !slices.Contains([]string{"same", "ownership_only", "added", "removed", "go_changed", "unverified"}, p.Status) {
				return false
			}
			packages[p.Path] = true
			if p.Change != "" && !validDigest(p.Change) {
				return false
			}
			methods := slices.Concat(p.Added, p.Removed, p.Changed)
			if !distinct(methods) || len(methods) != 0 && (p.Status == "same" || p.Status == "ownership_only" || p.Status == "unverified") {
				return false
			}
		}
	}
	for _, group := range append(r.Waves, r.Blocked) {
		for _, name := range group {
			if !seen[name] {
				return false
			}
			delete(seen, name)
		}
	}
	return len(seen) == 0 && needsReview == (len(r.observations().issues) > 0 || r.Delta != nil && len(r.Delta.Lost) > 0)
}

func validDigest(d string) bool {
	_, err := hex.DecodeString(d)
	return len(d) == 64 && err == nil
}

func distinct(items []string) bool {
	seen := map[string]bool{}
	for _, item := range items {
		if item == "" || seen[item] {
			return false
		}
		seen[item] = true
	}
	return true
}
