package gen

import (
	"cmp"
	"slices"
)

// ContractDirections describes potential failures when different generated
// unary clients and servers meet. It never inspects or runs either SDK.
type ContractDirections struct {
	Runtime    string              `json:"runtime"`
	Directions []ContractDirection `json:"directions"`
}

type ContractDirection struct {
	Client     string                       `json:"client"`
	Server     string                       `json:"server"`
	Issues     []ContractCompatibilityIssue `json:"issues"`
	Unverified []ContractCompatibilityIssue `json:"unverified"`
}

// CompareContractDirections uses only the two validated snapshots. In
// particular a "base" document is not evidence about a deployed decoder.
func CompareContractDirections(base, candidate []byte) (ContractDirections, error) {
	a, err := readRPCModel("base", base)
	if err != nil {
		return ContractDirections{}, err
	}
	b, err := readRPCModel("candidate", candidate)
	if err != nil {
		return ContractDirections{}, err
	}
	return ContractDirections{
		Runtime:    "not_verified",
		Directions: []ContractDirection{compareRPC(a, b), compareRPC(b, a)},
	}, nil
}

type rpcModel struct {
	name       string
	version    int
	system     string
	unverified string
	methods    map[string]methodDefV2
	types      map[string][]fieldDef
}

func readRPCModel(name string, data []byte) (rpcModel, error) {
	var m rpcModel
	// Validate generated symbol collisions and renderer constraints too.
	if _, err := RenderContractSource(name, data); err != nil {
		return m, err
	}
	version, err := contractSourceVersion(name, data)
	if err != nil {
		return m, err
	}
	m = rpcModel{name: name, version: version, methods: map[string]methodDefV2{}, types: map[string][]fieldDef{}}
	var types []typeDef
	if version == 2 {
		doc, err := parseContractV2Source(name, data)
		if err != nil {
			return m, err
		}
		m.system, types = doc.System, doc.Types
		for _, method := range doc.Methods {
			m.methods[method.Name] = method
		}
	} else {
		doc, err := parseContractSource(name, data)
		if err != nil {
			return m, err
		}
		switch {
		case doc.Mode == contractModeInProcess:
			m.unverified = "inprocess_only"
		case doc.Operations != nil:
			m.unverified = "managed_operations"
		case len(doc.Methods) == 0:
			m.unverified = "no_rpc_methods"
		}
		m.system, types = doc.System, doc.Types
		for _, method := range doc.Methods {
			m.methods[method.Name] = methodDefV2{
				Kind: "unary", Name: method.Name, Path: method.Path, Permission: method.Permission, InternalRPC: method.InternalRPC,
				Idempotent: method.Idempotent, Request: method.Request, Response: method.Response,
			}
		}
	}
	for _, typ := range types {
		m.types[typ.Name] = typ.Fields
	}
	return m, nil
}

func compareRPC(client, server rpcModel) ContractDirection {
	d := ContractDirection{Client: client.name, Server: server.name, Issues: []ContractCompatibilityIssue{}, Unverified: []ContractCompatibilityIssue{}}
	add := func(at, reason string) { d.Issues = append(d.Issues, ContractCompatibilityIssue{at, reason}) }
	if client.version != server.version {
		add("version", "contract_version_changed")
	}
	for _, m := range []rpcModel{client, server} {
		if m.unverified != "" {
			d.Unverified = append(d.Unverified, ContractCompatibilityIssue{m.name, m.unverified})
		}
	}
	if len(d.Unverified) > 0 || client.version != server.version {
		return d
	}
	if client.system != server.system {
		add("system", "system_changed")
	}
	for name, c := range client.methods {
		at := "methods." + name
		s, exists := server.methods[name]
		if !exists {
			add(at, "method_not_on_server")
			continue
		}
		if c.Kind != s.Kind {
			add(at+".kind", "call_shape_changed")
			continue
		}
		if c.Path != s.Path {
			add(at+".path", "path_changed")
		}
		if c.Permission != s.Permission {
			add(at+".permission", "rpc_permission_changed")
		}
		if c.InternalRPC != s.InternalRPC {
			add(at+".internalRPC", "internal_rpc_changed")
		}
		if c.Idempotent && !s.Idempotent {
			add(at+".idempotent", "retry_not_guaranteed")
		}
		if c.Kind != "unary" || c.InvokeMiB != 0 || s.InvokeMiB != 0 {
			d.Unverified = append(d.Unverified, ContractCompatibilityIssue{at, "stream_or_invocation"})
			continue
		}
		// The request receiver rejects unrecognized members. The ordinary
		// unary response decoder ignores extras. Reverse the data flow here.
		compareRPCFields(at+".request", c.Request, s.Request, client, server, true, add)
		compareRPCFields(at+".response", s.Response, c.Response, server, client, false, add)
	}
	order := func(a, b ContractCompatibilityIssue) int {
		return cmp.Or(cmp.Compare(a.Location, b.Location), cmp.Compare(a.Reason, b.Reason))
	}
	slices.SortFunc(d.Issues, order)
	slices.SortFunc(d.Unverified, order)
	return d
}

func compareRPCFields(at string, sent, received []fieldDef, from, to rpcModel, request bool, add func(string, string)) {
	// Only requests switch between no body and a JSON object. A method
	// returning only error still writes {} and its client ignores extra keys.
	if request && (len(sent) == 0) != (len(received) == 0) {
		add(at, "body_shape_changed")
	}
	expected := make(map[string]fieldDef, len(received))
	for _, f := range received {
		expected[f.Name] = f
	}
	for _, f := range sent {
		field := at + "." + f.Name
		other, ok := expected[f.Name]
		if !ok {
			if request {
				add(field, "unknown_request_field_if_sent")
			}
			continue
		}
		delete(expected, f.Name)
		if f.Type != other.Type {
			add(field, "field_type_changed")
			continue
		}
		if other.Required && !f.Required {
			add(field, "required_field_not_guaranteed")
		}
		// Ordinary V1/V2 unary DTOs may use arrays of named types, whose
		// fields are restricted to scalars and scalar arrays by checkTypes.
		if typ := scalarType(f.Type); from.types[typ] != nil {
			compareRPCFields(field, from.types[typ], to.types[typ], from, to, request, add)
		}
	}
	for name, f := range expected {
		if f.Required {
			add(at+"."+name, "required_field_missing")
		} else if !request {
			// An older client can silently decode a zero value after the
			// server drops a response field, even on HTTP 200.
			add(at+"."+name, "response_field_unavailable")
		}
	}
}
