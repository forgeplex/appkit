package gen

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/httpbinding"
)

func (s domainService) document(path string, f sourceFile, types map[string]map[string]wire.Rule) (*contractDoc, error) {
	if len(f.Operations) != len(s.Handlers) {
		return nil, fmt.Errorf("%s: bind each Service method exactly once", path)
	}
	d := contractDoc{Version: 1, localService: true, Operations: []Operation{}, Protocols: s.Protocols, Events: f.Events, Errors: f.Errors}
	for _, group := range d.Protocols {
		for _, route := range group.Routes {
			for i, c := range route.Responses {
				route.Responses[i].docs = f.docs[c.Type]
			}
			if err := route.resolveResponses(types); err != nil {
				return nil, fmt.Errorf("%s: %s: %w", path, route.Pattern, err)
			}
		}
	}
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
		o.inputDocs, o.outputDocs, o.doc = f.docs[def.Input], f.docs[def.Output], h.Doc
		if def.policy != nil {
			o.summaryDocs = f.docs[def.policy.Summary]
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
