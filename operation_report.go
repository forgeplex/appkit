package appkit

import (
	"cmp"
	"errors"
	"slices"
	"strings"
)

// OperationReport describes one target at the end of Register. Dependencies
// is the report for the very same registration, including RequireRuntime
// counts. Runtime is always "not_verified". An empty report does not prove readiness.
type OperationReport struct {
	Target       string            `json:"target"`
	Runtime      string            `json:"runtime"`
	Operations   []OperationStatus `json:"operations"`
	Issues       []OperationIssue  `json:"issues"`
	Dependencies DependencyReport  `json:"dependencies"`
}

// OperationStatus describes a host binding or an operation observed in an
// enabled module. Selection is selected, not_exposed, module_excluded or
// provider_excluded. Bound means Register actually added an HTTP mount.
// Policy belongs to the route. Confirmation and Scope describe the command
// requirement, even if the operation was not selected.
type OperationStatus struct {
	Operation    string `json:"operation"`
	Selection    string `json:"selection"`
	Bound        bool   `json:"bound"`
	Audience     string `json:"audience,omitempty"`
	Provider     string `json:"provider,omitempty"`
	Scheme       string `json:"scheme,omitempty"`
	Policy       string `json:"policy,omitempty"`
	Confirmation string `json:"confirmation,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// OperationIssue is a stable diagnostic without error text. Target-wide
// findings have an empty Operation. See docs/reference/OPERATIONS.md for codes.
type OperationIssue struct {
	Operation string `json:"operation,omitempty"`
	Code      string `json:"code"`
}

// HasFailures includes dependency findings and operation issues. Optional
// absences and operations not selected by this target are not failures.
func (report OperationReport) HasFailures() bool {
	d := report.Dependencies
	return len(report.Issues) > 0 || len(d.Cycles) > 0 || len(d.RuntimeFailures) > 0 ||
		slices.ContainsFunc(d.Bindings, func(b DependencyBinding) bool { return b.Status == "missing" })
}

// InspectOperations checks one target's registered operation bindings,
// confirmations and dependencies without constructing services, migrating,
// running Setup, invoking verifiers, subscribing or listening. Pass the same
// modules and options as startup. Register must only declare resources.
// Use non-sensitive names for all identifiers, including policies and scopes.
// An error means inspection was incomplete. On success check HasFailures.
// Callbacks and the availability of external resources remain unverified.
func InspectOperations(modules []Module, opts ...Option) (OperationReport, error) {
	a := New(modules, opts...)
	if a.reg.operationErr != nil {
		// configureOperations can stop partway through the bindings. Never
		// present that partial selection as a complete report.
		return OperationReport{}, errors.New("appkit: 无法检查操作，请核对操作绑定、监听面和代理配置")
	}
	inspection := &operationInspection{
		entries:   make(map[string]*OperationStatus),
		apiMounts: make(map[string]mountReg),
		issues:    []OperationIssue{},
	}
	a.reg.inspectOps = inspection
	deps, err := a.inspectDependencies()
	if err != nil {
		return OperationReport{}, err
	}
	for _, b := range a.cfg.operations {
		entry := inspection.entry(b.Operation)
		entry.Audience, entry.Provider, entry.Scheme, entry.Policy = b.Audience, b.Provider, b.Scheme, b.Policy
		module, _, _ := strings.Cut(b.Operation, ".")
		if _, selected := a.reg.operations[b.Operation]; selected {
			entry.Selection = "selected"
			// WithoutHTTP deliberately suppresses actual mounts while
			// accepting the declaration. Surface this host-side conflict
			// to the caller without changing startup behavior.
			if a.reg.boundOperations[b.Operation] && !entry.Bound {
				inspection.issue(b.Operation, "operation_suppressed")
			}
		} else if !operationTarget(a.cfg.target, module) {
			entry.Selection = "module_excluded"
		} else {
			entry.Selection = "provider_excluded"
		}
	}
	for issue := range a.operationFailures {
		inspection.issues = append(inspection.issues, issue)
	}
	// Policy owners may register after consumers. Resolve the declared
	// wrapper without invoking it.
	for key, mount := range inspection.apiMounts {
		if _, err := a.reg.resolveAuthWrapper(mount); err != nil {
			inspection.issue(key, "api_provider_missing")
		}
	}
	if a.cfg.httpEnabled && validateSecurityMode(a.cfg.securityMode) != nil {
		inspection.issue("", "security_invalid")
	}
	if a.validateDeclaredSurfaces() != nil {
		inspection.issue("", "surface_invalid")
	}
	if a.validateConsumers() != nil {
		inspection.issue("", "consumer_invalid")
	}
	if a.validateMigrations(false) != nil {
		inspection.issue("", "migration_invalid")
	}
	if a.reg.validatePermBindings() != nil {
		inspection.issue("", "permission_missing")
	}
	// The dry route check also catches mux collisions, incompatible
	// security modes and routes that have no active listener. Do not
	// duplicate a more precise route finding with a generic one.
	if len(inspection.issues) == 0 && a.preflightRoutes(true) != nil {
		inspection.issue("", "route_invalid")
	}
	return inspection.report(deps), nil
}

type operationInspection struct {
	entries   map[string]*OperationStatus
	apiMounts map[string]mountReg
	issues    []OperationIssue
}

func (i *operationInspection) entry(key string) *OperationStatus {
	if i.entries[key] == nil {
		i.entries[key] = &OperationStatus{Operation: key, Selection: "not_exposed"}
	}
	return i.entries[key]
}

func (i *operationInspection) issue(key, code string) {
	if i != nil {
		i.issues = append(i.issues, OperationIssue{Operation: key, Code: code})
	}
}

func (i *operationInspection) report(deps DependencyReport) OperationReport {
	entries := make([]OperationStatus, 0, len(i.entries))
	for _, row := range i.entries {
		entries = append(entries, *row)
	}
	slices.SortFunc(entries, func(a, b OperationStatus) int { return cmp.Compare(a.Operation, b.Operation) })
	slices.SortFunc(i.issues, func(a, b OperationIssue) int {
		return cmp.Or(cmp.Compare(a.Operation, b.Operation), cmp.Compare(a.Code, b.Code))
	})
	return OperationReport{Target: deps.Target, Runtime: "not_verified", Operations: entries, Issues: slices.Compact(i.issues), Dependencies: deps}
}
