package gen

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/httpbinding"
	"github.com/forgeplex/appkit/internal/manifest"
	yaml "go.yaml.in/yaml/v3"
)

func (s domainService) document(path string, f sourceFile, types map[string]map[string]wire.Rule) (*contractDoc, error) {
	if len(f.Operations) != len(s.Handlers) {
		return nil, fmt.Errorf("%s: bind each Service method exactly once", path)
	}
	d := contractDoc{Version: 1, localService: true, Operations: []Operation{}, Protocols: s.Protocols, Events: f.Events, Errors: f.Errors}
	for i := range d.Events {
		d.Events[i].file = path
	}
	for i := range d.Errors {
		d.Errors[i].file = path
	}
	for _, h := range s.Handlers {
		def, ok := f.Operations[h.Operation]
		if !ok {
			return nil, fmt.Errorf("%s: unknown handler %s", path, h.Operation)
		}
		o, err := h.localOperation(f.Domain, def, types)
		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", f.locations["handlers."+h.Operation], h.Operation, err)
		}
		d.Operations = append(d.Operations, o)
	}
	return resolveDocument(path, d)
}

func (h HTTPRoute) localOperation(domain string, def Definition, types map[string]map[string]wire.Rule) (Operation, error) {
	var m methodPolicy
	if def.policy != nil {
		m = *def.policy
	}
	o := Operation{Name: h.Operation, Action: def.Query + def.Command, Public: m.Public, Challenge: m.Challenge, Guarded: m.Guarded, Confirmation: def.Confirmation, AwaitJob: def.AwaitJob, Inbox: def.Inbox, TenantFrom: m.TenantFrom, TenantBatch: m.TenantBatch, SharedWhen: m.SharedWhen, Snapshot: m.Snapshot, Validate: m.Validate, InvalidateLocal: m.InvalidateLocal}
	if m.Platform {
		o.Scope = "platform"
	}
	if def.Permission != "" {
		o.Permission = domain + ":" + def.Permission
	}
	if o.Public == (o.Permission != "") {
		return o, fmt.Errorf("choose exactly one of @public or @permission")
	}
	if m.Summary != "" {
		if len(types[m.Summary]) == 0 {
			return o, fmt.Errorf("missing or empty summary type %s", m.Summary)
		}
		o.Summary = types[m.Summary]
	}
	in, out := types[def.Input], types[def.Output]
	if in == nil || out == nil {
		return o, fmt.Errorf("unknown request or response type")
	}
	if o.Invocation() {
		if len(in)+len(out)+len(h.Bind) != 0 {
			return o, fmt.Errorf("invoke uses existing typed payloads")
		}
	} else {
		o.Input = map[string]string{}
		for key := range in {
			o.Input[key] = ""
		}
		o.Output = slices.Sorted(maps.Keys(out))
		// The original handshake validator expects the challenge ID first.
		// prepareOperations sorts the validated projection for generation.
		if o.Handshake() && slices.Equal(o.Output, []string{"challenge", "challenge_id"}) {
			slices.Reverse(o.Output)
		}
		o.Rules = maps.Clone(in)
		for key, r := range out {
			if v, ok := in[key]; ok && !reflect.DeepEqual(v, r) {
				return o, fmt.Errorf("inconsistent rule for %s", key)
			}
			o.Rules[key] = r
		}
		o.Rules = nonzeroRules(o.Rules)
	}
	path := strings.TrimPrefix(h.Path, "/")
	parts := strings.Split(path, "/")
	if len(parts) < 3 {
		return o, fmt.Errorf("expected /%s/vN/resource", domain)
	}
	o.Resource = strings.Join(parts[:3], "/")
	if err := o.route(domain); err != nil {
		return o, err
	}
	if o.Method != h.Method || o.Path != h.Path || (o.Kind == "query") != (def.Query != "") {
		return o, fmt.Errorf("method kind or route does not match %s %s", o.Kind, o.Pattern())
	}
	for key := range h.Bind {
		if _, ok := in[key]; !ok {
			return o, fmt.Errorf("binding for unknown input %s", key)
		}
	}
	if !o.Invocation() {
		if !h.Infer && len(h.Bind) != len(in) {
			return o, fmt.Errorf("bind every input or use ...")
		}
		var err error
		o.Input, err = httpbinding.BindInputs(h.Method, h.Path, h.Bind, h.Infer, o.Input)
		if err != nil {
			return o, err
		}
	}
	return o, nil
}

// Plain strings have the zero wire rule, whether omitted or explicitly
// declared as {}. Keep every non-zero constraint, including presence.
func nonzeroRules(r map[string]wire.Rule) map[string]wire.Rule {
	maps.DeleteFunc(r, func(_ string, v wire.Rule) bool { return reflect.DeepEqual(v, wire.Rule{}) })
	if len(r) == 0 {
		return nil
	}
	return r
}

// EquivalentProtocols treats an omitted optional protocol list as an empty
// list. Every declared protocol including route order must still match.
func EquivalentProtocols(a, b []Protocol) bool {
	return slices.EqualFunc(a, b, func(x, y Protocol) bool { return reflect.DeepEqual(x, y) })
}

func EquivalentOperations(a, b []Operation) bool {
	canonical := func(ops []Operation) []Operation {
		out := slices.Clone(ops)
		for i := range out {
			out[i].Rules = nonzeroRules(maps.Clone(out[i].Rules))
		}
		return out
	}
	return reflect.DeepEqual(canonical(a), canonical(b))
}

// MigrateDomainSource reads the unexpanded field sets (before pagination)
// and checks the printed source against the existing operation renderer.
func MigrateDomainSource(p *manifest.Project, data []byte) ([]byte, error) {
	old, err := ParseOperationContract(p, data)
	if err != nil {
		return nil, err
	}
	var raw contractDoc
	if err := manifest.Strict(data, &raw); err != nil {
		return nil, err
	}
	if len(raw.Types) > 0 || raw.Package != "" && raw.Package != "api" {
		return nil, fmt.Errorf("cannot migrate custom contract package or named YAML types")
	}
	f := sourceFile{domainSource: domainSource{Domain: p.Domain, Types: map[string]map[string]wire.Rule{}, Operations: map[string]Definition{}, Events: raw.Events, Errors: raw.Errors}, service: &domainService{Protocols: raw.Protocols}}
	var tree yaml.Node
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil, err
	}
	f.collectComments(&tree)
	for _, o := range raw.Operations {
		if err := o.route(p.Domain); err != nil {
			return nil, err
		}
		h := HTTPRoute{Operation: o.Name, Method: o.Method, Path: o.Path, Bind: o.Input, Infer: len(o.Input) == 0}
		in, out := map[string]wire.Rule{}, map[string]wire.Rule{}
		for key := range o.Input {
			in[key] = o.Rules[key]
		}
		for _, key := range o.Output {
			out[key] = o.Rules[key]
		}
		m := &methodPolicy{Public: o.Public, Platform: o.Platform(), Guarded: o.Guarded, Challenge: o.Challenge, InvalidateLocal: o.InvalidateLocal, TenantFrom: o.TenantFrom, TenantBatch: o.TenantBatch, SharedWhen: o.SharedWhen, Snapshot: o.Snapshot, Validate: o.Validate}
		def := Definition{policy: m, Permission: strings.TrimPrefix(o.Permission, p.Domain+":"), Confirmation: o.Confirmation, Inbox: o.Inbox, AwaitJob: o.AwaitJob, Input: f.intern(o.Name+"Request", in), Output: f.intern(o.Name+"Response", out)}
		if o.Summary != nil {
			m.Summary = f.intern(o.Name+"Summary", o.Summary)
		}
		if o.Kind == "query" {
			def.Query = o.Action
		} else {
			def.Command = o.Action
		}
		f.Operations[o.Name] = def
		f.service.Handlers = append(f.service.Handlers, h)
	}
	path := "contract/" + p.Domain + ".appkit"
	b, err := FormatDSL(path, f.render())
	if err != nil {
		return nil, err
	}
	next, err := ParseDomain(p, map[string][]byte{path: b})
	if err != nil {
		return nil, err
	}
	if !EquivalentOperations(old.Operations, next.Operations) || !EquivalentProtocols(old.Protocols, next.Protocols) || !reflect.DeepEqual(old.SDK, next.SDK) {
		return nil, fmt.Errorf("%s: operations, protocols or SDK changed", path)
	}
	return b, nil
}

func (f *sourceFile) intern(name string, fields map[string]wire.Rule) string {
	if len(fields) == 0 {
		name = "Empty"
	}
	for k, t := range f.Types {
		if reflect.DeepEqual(t, fields) {
			return k
		}
	}
	f.Types[name] = fields
	return name
}
