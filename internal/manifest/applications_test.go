package manifest

import (
	"reflect"
	"strings"
	"testing"
)

const shopSystem = `version: 2
kind: system
system: shop
module: example.org/shop
`

func TestApplicationsHaveOneOrderedProjection(t *testing.T) {
	const one = `applications:
  worker: {tasks: [store.Consumer, store.worker-1, orders.api_worker, orders.Consumer, billing.catalog.item.created.v1]}
  shop:
    http:
      portal: {services: [internal/receipts]}
      default:
        services: [{service: internal/office/reports, module: reporting}, internal/receipts]
      alpha: {services: [{service: internal/receipts, module: receipts}]}
    commandFlags: true
    requestGuard: true
    observeResponse: true
  empty: {mode: postgres, tasks: []}
  cli: {mode: command}
adapters: {transport: [internal/receipts, internal/office/reports]}
`
	p, err := ParseV2([]byte(shopSystem + one))
	if err != nil {
		t.Fatal(err)
	}
	want := []Target{
		{Name: "shop", Mode: "postgres", CommandFlags: true, RequestGuard: true, ObserveResponse: true, Handlers: []Handler{
			{Adapter: "internal/office/reports", Module: "reporting"},
			{Adapter: "internal/receipts"},
			{Adapter: "internal/receipts", Surface: "alpha", Module: "receipts"},
			{Adapter: "internal/receipts", Surface: "portal"},
		}},
		{Name: "cli", Mode: "command"},
		{Name: "empty", Mode: "postgres", Tasks: []string{}},
		{Name: "worker", Mode: "postgres", Tasks: []string{"store.Consumer", "store.worker-1", "orders.api_worker", "orders.Consumer", "billing.catalog.item.created.v1"}},
	}
	if !reflect.DeepEqual(p.Targets, want) {
		t.Fatalf("targets: %#v", p.Targets)
	}
	for i, h := range p.Targets[0].Handlers {
		if h.Owner() != []string{"reporting", "receipts", "receipts", "receipts"}[i] {
			t.Fatalf("owner: %#v", h)
		}
	}
}

func TestApplicationsPreserveSelectionAndSessionScope(t *testing.T) {
	for _, tc := range []struct{ app, mode string }{
		{"", ""}, {"applications: {shop: {}}", "postgres"},
		{"applications: {shop: {mode: command}}", "command"},
		{"applications: {shop: {mode: embedded}}", "embedded"},
	} {
		p, err := ParseV2([]byte(shopSystem + tc.app))
		if err != nil {
			t.Fatal(err)
		}
		got, ok := p.TargetIn("cmd/shop")
		if ok != (tc.mode != "") || got.Mode != tc.mode || got.Tasks != nil || len(got.Handlers) != 0 {
			t.Fatalf("%s became %#v", tc.app, p.Targets)
		}
	}
	const declaration = `applications:
  shop:
    mode: embedded
    assembly: internal/view
    requestGuard: true
    http: {default: {services: [internal/view]}}
adapters: {composition: [internal/view], transport: [internal/view]}
`
	p, err := ParseV2([]byte(shopSystem + declaration))
	if err != nil {
		t.Fatal(err)
	}
	got, ok := p.TargetIn("cmd/shop")
	if !ok || !got.RequestGuard || !p.IsHTTPAssembly("internal/view") || len(got.Handlers) != 1 {
		t.Fatalf("lost embedded settings: %#v", got)
	}
	// Removed http.default.contract and session must be rejected with clear errors.
	for _, removed := range []string{
		`applications:
  shop:
    session: {provider: sessions, policy: self, permissions: ["catalog:read"]}
    http: {default: {services: [internal/view]}}
adapters: {transport: [internal/view]}
`,
		`applications:
  shop:
    http: {default: {contract: self}}
`,
	} {
		if _, err := ParseV2([]byte(shopSystem + removed)); err == nil {
			t.Fatalf("accepted removed declaration:\n%s", removed)
		}
	}
}

func TestOnlyLocalServicesNeedAnOwner(t *testing.T) {
	const config = `applications:
  shop:
    http:
      default:
        services: [internal/all, internal/RemoteAPI, {service: internal/ExternalAPI, module: local}]
adapters: {transport: [internal/all, internal/RemoteAPI, internal/ExternalAPI]}
`
	p, err := ParseV2([]byte(shopSystem + config))
	if err != nil {
		t.Fatal(err)
	}
	for i, h := range p.Targets[0].Handlers {
		if h.Owner() != []string{"", "", "local"}[i] {
			t.Fatalf("unexpected owner: %#v", h)
		}
	}
}

func TestRejectAmbiguousApplications(t *testing.T) {
	const prefix = shopSystem + "adapters: {transport: [internal/receipts]}\napplications:\n  shop: "
	for _, bad := range []string{
		"null", "[]", "{name: shop}", "{mode: null}", "{mode: ''}", "{mode: false}", "{mode: wrong}",
		"{commandFlags: yes}", "{commandFlags: \"true\"}", "{commandFlags: null}", "{mode: command, requestGuard: true}",
		"{mode: command, commandFlags: true}", "{mode: embedded, tasks: []}", "{mode: command, tasks: [store.Consumer]}",
		"{http: null}", "{http: {}}", "{http: ops}", "{http: {default: {}}}", "{http: {default: null}}",
		"{http: {portal: {contract: ops}}}", "{http: {default: {contract: ops}}}",
		"{http: {default: {services: []}}}", "{http: {default: {services: null}}}",
		"{http: {default: {services: [internal/receipts, internal/receipts]}}}",
		"{http: {a: {services: [internal/receipts]}, b: {services: [{service: internal/receipts, module: other}]}}}",
		"{http: {a: {services: [internal/receipts]}, a: {services: [internal/receipts]}}}",
		"{http: {a: {services: [internal/receipts], service: internal/receipts}}}",
		"{http: {a: {services: [internal/receipts], services: []}}}",
		"{http: {a: {services: [internal/receipts]}}}\n  shop: {}",
		"{http: {a: {services: [internal/receipts]}}}\n  more: {<<: {mode: command}}",
		"&processor {mode: postgres}\n  more: *processor",
		"{commandFlags: true, unknown: true}", "{unknown: []}", "{assembly: null}",
		"{tasks: null}", "{tasks: true}", "{tasks: [null]}", "{tasks: [3]}", "{tasks: [false]}",
		"{tasks: [store.Consumer, store.Consumer]}", "{tasks: [payment]}", "{tasks: [store.a..b]}",
		"{tasks: [all.Consumer]}", "{tasks: [remote.Consumer]}", "{tasks: [appkit-bus.Consumer]}",
		"{tasks: [store.worker/name]}", "{tasks: [store.-name]}", "{tasks: [store.]}", "{tasks: [store.*]}",
	} {
		if _, err := ParseV2([]byte(prefix + bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, service := range []string{
		"null", "3", "true", "''", "[]", "{}", "internal/other", "{adapter: internal/receipts}",
		"{service: internal/receipts}", "{service: internal/receipts, module: null}",
		"{service: internal/receipts, module: foo, module: bar}", "{service: internal/receipts, module: x, surface: a}",
		"{service: internal/receipts, module: true}", "{service: internal/receipts, module: all}",
		"{service: internal/receipts, module: remote}", "{service: internal/receipts, module: appkit-bus}",
		"{service: internal/receipts, module: a/b}", "{service: internal/receipts, module: hidden, unknown: true}",
	} {
		if _, err := ParseV2([]byte(prefix + "{http: {default: {services: [" + service + "]}}}")); err == nil {
			t.Errorf("accepted service %q", service)
		}
	}
}

func TestApplicationsDoNotSilentlyDowngrade(t *testing.T) {
	for _, body := range []string{
		"applications: {}", "applications: []", "applications: null", "applications: {another: {}}",
		"applications: {shop: null}", "applications: {shop: {}}\n---\napplications: {more: {}}",
		"applications: {shop: {}}\napplications: {other: {}}",
		"applications: {shop: {}}\n<<: {kind: domain}", "adapters: {transport: [internal/receipts]}",
	} {
		if _, err := ParseV2([]byte(shopSystem + body)); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
	if _, err := ParseV2([]byte(strings.Replace(shopSystem, "kind: system\nsystem:", "kind: domain\ndomain:", 1) + "applications: {shop: {}}")); err == nil {
		t.Fatal("accepted applications in a domain")
	}
}

func TestApplicationsReadonlyCorrections(t *testing.T) {
	for _, tc := range []struct{ field, fix string }{
		{"targets: []", "applications."}, {"surfaces: {}", ".services"}, {"handlers: []", ".services"},
		{"middleware: [Auth]", "@middleware"}, {"applications: {shop: {middleware: null}}", "@middleware"},
		{"applications: {shop: {http: {default: {handlers: []}}}}", ".services"},
		{"applications: {shop: {tasks: true}}", "commandFlags"},
		{"applications: {shop: {http: ops}}", "http.<入口>.services"},
		{"applications: {shop: {http: {default: {contract: ops}}}}", "http.default.contract 已移除"},
		{"applications: {shop: {session: {provider: p}}}", "session 已移除"},
		{"applications: {shop: {tasks: [not-a-reference]}}", "applications.shop.tasks"},
	} {
		_, err := ParseV2([]byte(shopSystem + tc.field))
		if err == nil || !strings.Contains(err.Error(), ".appkit.yml:5:") || !strings.Contains(err.Error(), tc.fix) {
			t.Errorf("%s: %v", tc.field, err)
		}
	}
}
