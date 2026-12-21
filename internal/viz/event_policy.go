package viz

import (
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"golang.org/x/mod/module"
)

// The policy selects rows in the inventory. It deliberately has no schema,
// subscription implementation, broker settings or message samples.
type eventPolicy struct {
	Version      int                `yaml:"version"`
	Host         string             `yaml:"host"`
	Requirements []eventRequirement `yaml:"requirements"`
}
type eventRequirement struct {
	Target      string `yaml:"target"`
	Producer    string `yaml:"producer"`
	Topic       string `yaml:"topic"`
	Version     string `yaml:"version"`
	Subscribers []struct {
		Name    string `yaml:"name"`
		Version string `yaml:"version"`
	} `yaml:"subscribers"`
	External []struct {
		Name    string `yaml:"name"`
		Proof   string `yaml:"proof"`
		Until   string `yaml:"until"`
		Revoked bool   `yaml:"revoked"`
	} `yaml:"external"`
	NoConsumerReason string `yaml:"noConsumerReason"`
}

// EventFinding identifies both sides without copying values, proof text,
// addresses or message contents from the policy or source files.
type EventFinding struct {
	Requirement int    `json:"requirement"`
	Target      string `json:"target"`
	Topic       string `json:"topic"`
	Producer    string `json:"producer"`
	Subscriber  string `json:"subscriber,omitempty"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	Kind        string `json:"kind"`
	Field       string `json:"field,omitempty"`
}

var policyIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._-]{0,199}$`)

func policyVersion(v string) bool { return v != "" && module.CanonicalVersion(v) == v }

// CheckEventPolicy validates only explicit requirements against the same
// immutable snapshot used for display. A nil error with findings is a failed
// gate. Unknown evidence never counts as proof of a required subscription.
func CheckEventPolicy(inv EventInventory, data []byte, now time.Time) ([]EventFinding, error) {
	var p eventPolicy
	if manifest.Strict(data, &p) != nil || p.Version != 1 || p.Host == "" || p.Host != inv.Host || len(p.Requirements) == 0 || now.IsZero() {
		return nil, fmt.Errorf("事件策略需要 version 1、匹配的 host 和非空 requirements，请检查字段与格式")
	}
	out := []EventFinding{}
	seen := map[[3]string]bool{}
	for i, r := range p.Requirements {
		id := [3]string{r.Target, r.Producer, r.Topic}
		invalid := fmt.Errorf("事件策略 requirements 第 %d 项无效或重复，核对目标、生产方、版本和订阅要求", i+1)
		exempt := strings.TrimSpace(r.NoConsumerReason) != ""
		if seen[id] || !policyIdentifier.MatchString(r.Target) || !policyIdentifier.MatchString(r.Producer) || !policyIdentifier.MatchString(r.Topic) || !policyVersion(r.Version) || exempt != (len(r.Subscribers)+len(r.External) == 0) {
			return nil, invalid
		}
		seen[id] = true
		names := map[string]bool{}
		for _, s := range r.Subscribers {
			if !policyIdentifier.MatchString(s.Name) || !policyVersion(s.Version) || names[s.Name] {
				return nil, invalid
			}
			names[s.Name] = true
		}
		for _, s := range r.External {
			if !policyIdentifier.MatchString(s.Name) || names[s.Name] {
				return nil, invalid
			}
			names[s.Name] = true
			if strings.TrimSpace(s.Proof) == "" {
				return nil, invalid
			}
			if _, err := time.Parse(time.RFC3339, s.Until); err != nil {
				return nil, invalid
			}
		}
		base := EventFinding{Requirement: i + 1, Target: r.Target, Topic: r.Topic, Producer: r.Producer}
		out = append(out, r.check(inv, base, now)...)
	}
	return out, nil
}

func (r eventRequirement) check(inv EventInventory, base EventFinding, now time.Time) []EventFinding {
	var out []EventFinding
	// Locate both sides even when one is absent or the producer itself
	// failed verification. Fall back to the requirement, never to an
	// inferred location in a different domain or target.
	policy := fmt.Sprintf("requirements[%d]", base.Requirement)
	base.From = policy + ".producer"
	sources := map[string]string{}
	for _, e := range inv.Entries {
		if e.Target == r.Target && e.Topic == r.Topic && e.Kind == "inbox" && e.Source != "" {
			sources[e.Subscriber] = e.Source
		}
	}
	add := func(item EventFinding, kind, field string) {
		item.Kind, item.Field = kind, field
		if item.Subscriber == "" {
			for _, want := range r.Subscribers {
				item.Subscriber, item.To = want.Name, sources[want.Name]
				if item.To == "" {
					item.To = policy + ".subscribers"
				}
				out = append(out, item)
			}
			for _, ext := range r.External {
				item.Subscriber, item.To = ext.Name, policy+".external"
				out = append(out, item)
			}
			if item.Subscriber != "" {
				return
			}
			item.To = policy + ".noConsumerReason"
		}
		if item.To == "" {
			item.To = policy + ".subscribers"
		}
		out = append(out, item)
	}
	if !slices.Contains(inv.Targets, r.Target) {
		add(base, "target_missing", "")
		return out
	}
	var pub *EventEntry
	var inbox []EventEntry
	dynamic := map[string]bool{}
	for i := range inv.Entries {
		e := &inv.Entries[i]
		if e.Target == r.Target && e.Kind == "dynamic" && (e.Topic == "" || e.Topic == r.Topic) {
			dynamic[e.Domain] = true
		}
		if e.Target != r.Target || e.Topic != r.Topic {
			continue
		}
		switch e.Kind {
		case "publish":
			if e.Domain != r.Producer {
				continue
			}
			if pub != nil && (pub.Version != e.Version || pub.Declaration != e.Declaration || !reflect.DeepEqual(pub.Fields, e.Fields)) {
				add(base, "producer_conflict", "")
				return out
			}
			pub = e
			if e.Source != "" {
				base.From = e.Source
			}
		case "inbox":
			inbox = append(inbox, *e)
		}
	}
	if pub == nil {
		if slices.Contains(inv.Domains, r.Producer) && !dynamic[r.Producer] && !dynamic[inv.Host] {
			add(base, "producer_missing", "")
		} else {
			add(base, "producer_unknown", "")
		}
		return out
	}
	if pub.Version == "" || pub.Fields == nil || pub.Declaration == "" || pub.Source == "" {
		add(base, "producer_unknown", "")
	} else if pub.Version != r.Version {
		add(base, "producer_version", "")
	} else if pub.ContractEvidence == "mismatch" {
		add(base, "producer_snapshot_mismatch", "")
	} else if pub.ContractEvidence != "verified" {
		add(base, "producer_unknown", "")
	}
	// DisableWorkers disables Inbox registration. A mounted domain can
	// still write to Outbox. Relay is wired independently via opts.Bus.
	if pub.Workers == "unmounted" {
		add(base, "producer_disabled", "")
	} else if pub.Workers != "enabled" && pub.Workers != "disabled" {
		add(base, "producer_unknown_workers", "")
	}
	for _, want := range r.Subscribers {
		item := base
		item.Subscriber = want.Name
		var sub *EventEntry
		conflict := false
		for i := range inbox {
			e := &inbox[i]
			if e.Subscriber != want.Name {
				continue
			}
			// Identical evidence from replicas is one logical subscription.
			if sub != nil && !reflect.DeepEqual(*sub, *e) {
				conflict = true
			}
			sub = e
			item.To = e.Source
		}
		if sub == nil {
			domain, _, _ := strings.Cut(want.Name, ".")
			if !slices.Contains(inv.Domains, domain) || dynamic[domain] || dynamic[inv.Host] {
				add(item, "subscriber_unknown", "")
			} else {
				add(item, "subscriber_missing", "")
			}
			continue
		}
		for _, other := range inbox {
			if other.Subscriber != want.Name && other.InboxID == sub.InboxID && sub.InboxID != "" && other.Workers == "enabled" {
				conflict = true
			}
		}
		if conflict {
			add(item, "subscriber_conflict", "")
			continue
		}
		switch sub.Workers {
		case "enabled":
		case "unmounted", "disabled":
			add(item, "subscriber_disabled", "")
		default:
			add(item, "subscriber_unknown_workers", "")
		}
		if sub.Version == "" || sub.Fields == nil || sub.Source == "" || sub.InboxID == "" {
			add(item, "subscriber_unknown", "")
			continue
		}
		if sub.Version != want.Version {
			add(item, "subscriber_version", "")
		} else if sub.ContractEvidence == "mismatch" {
			add(item, "subscriber_snapshot_mismatch", "")
		} else if sub.ContractEvidence != "verified" {
			add(item, "subscriber_unknown", "")
		}
		if pub.Fields != nil {
			compareEventFields(pub.Fields, sub.Fields, func(kind, field string) { add(item, kind, field) })
		}
	}
	for _, ext := range r.External {
		item := base
		item.Subscriber = ext.Name
		item.To = "external"
		until, _ := time.Parse(time.RFC3339, ext.Until)
		if ext.Revoked {
			add(item, "external_revoked", "")
		} else if !now.Before(until) {
			add(item, "external_expired", "")
		}
		for _, e := range inbox {
			if e.Subscriber == ext.Name && e.Workers == "enabled" {
				add(item, "subscriber_conflict", "")
				break
			}
		}
	}
	return out
}

// Inbox uses wire.DecodeFields: an unknown key is rejected even if optional
// in the producer. Conversely a new optional consumer field may be absent.
func compareEventFields(sent, received []gen.EventField, add func(string, string)) {
	byName := map[string]gen.EventField{}
	for _, f := range sent {
		byName[f.Name] = f
	}
	for _, want := range received {
		f, ok := byName[want.Name]
		if !ok {
			if want.Required {
				add("field_missing", want.Name)
			}
			continue
		}
		delete(byName, want.Name)
		compareEventValue(f, want, want.Name, add)
	}
	for _, f := range sent {
		if _, ok := byName[f.Name]; ok {
			add("field_extra", f.Name)
		}
	}
}

// Compare JSON shapes, not the names of schema types. DecodeFields only
// accepts JSON strings for scalar inputs. Every array item and object field
// is decoded recursively. Value limits still need actual payloads.
func compareEventValue(f, want gen.EventField, path string, add func(string, string)) {
	if f.WireType == "" || want.WireType == "" || f.WireType == "unknown" || want.WireType == "unknown" {
		add("field_unknown", path)
		return
	}
	if f.WireType != want.WireType {
		add("field_type", path)
		return
	}
	// The top-level required flag is meaningful only on a string event
	// field. Other types are always emitted unless tagged omitempty.
	if want.Required && !f.Required && (f.Omit != "" && f.Type != "timestamp" || f.Type == "string") {
		add("field_optional", path)
	}
	switch f.WireType {
	case "array":
		if f.Items == nil || want.Items == nil {
			add("field_unknown", path)
			return
		}
		compareEventValue(*f.Items, *want.Items, path+"[]", add)
	case "object":
		if f.Fields == nil || want.Fields == nil {
			add("field_unknown", path)
			return
		}
		compareEventFields(f.Fields, want.Fields, func(kind, field string) {
			add(kind, path+"."+field)
		})
	}
	if want.Constraints {
		add("field_unknown", path)
	}
	if len(want.Enum) > 0 {
		if len(f.Enum) == 0 {
			add("field_unknown", path)
		} else if slices.ContainsFunc(f.Enum, func(s string) bool { return !slices.Contains(want.Enum, s) }) {
			add("field_enum", path)
		}
	}
}
