package gen

import (
	"cmp"
	"fmt"
	"go/token"
	"maps"

	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/contract/wire"
	"github.com/forgeplex/appkit/internal/manifest"
)

// SharedSelector selects a database scope from a required, validated query
// enum. Only a generated command may make this choice.
type SharedSelector struct {
	Field      string `yaml:"field"`
	Value      string `yaml:"value"`
	Permission string `yaml:"permission"`
}

// TenantSelector binds a single tenant partition to a validated request field or an authorized object's owner.
// The actor retains the original tenant, including during the transaction.
type TenantSelector struct {
	Lookup     bool   `yaml:"lookup,omitempty"`
	Field      string `yaml:"field,omitempty"`
	Permission string `yaml:"permission"`
}

// BatchSelector requires a second permission for reviewed multi-tenant writes.
type BatchSelector struct {
	Permission string `yaml:"permission"`
}

type Operation struct {
	inputDocs, outputDocs, summaryDocs fieldDocs
	doc                                string
	Declaration                        *Definition `yaml:"-"`

	// AwaitJob binds a synchronous result to an admitted durable job.
	AwaitJob string `yaml:"awaitJob,omitempty"`

	Guarded      bool   `yaml:"guarded,omitempty"`
	Confirmation string `yaml:"confirmation,omitempty"`
	// InvokeMiB bounds the body of an existing, typed V2 capability.
	InvokeMiB       int             `yaml:"-"`
	TenantBatch     *BatchSelector  `yaml:"tenantBatch,omitempty"`
	Scope           string          `yaml:"scope,omitempty"`
	TenantFrom      *TenantSelector `yaml:"tenantFrom,omitempty"`
	InvalidateLocal bool            `yaml:"invalidateLocal,omitempty"`
	SharedWhen      *SharedSelector `yaml:"sharedWhen,omitempty"`
	// Snapshot holds server-owned context reads, never transport fields.
	Snapshot   map[string]string `yaml:"snapshot,omitempty"`
	Resource   string            `yaml:"resource"`
	Action     string            `yaml:"action"`
	Validate   string            `yaml:"validate,omitempty"`
	checked    string
	Summary    map[string]wire.Rule `yaml:"summary,omitempty"`
	Rules      map[string]wire.Rule `yaml:"rules,omitempty"`
	Name       string               `yaml:"name"`
	Method     string               `yaml:"-"`
	Path       string               `yaml:"-"`
	Input      map[string]string    `yaml:"input"`
	Output     []string             `yaml:"output"`
	Permission string               `yaml:"permission"`
	Public     bool                 `yaml:"public"`
	Challenge  bool                 `yaml:"challenge"`
	Success    int                  `yaml:"-"`
	Kind       string               `yaml:"-"`
	Inbox      string               `yaml:"inbox"`
}

var (
	sharedAction = regexp.MustCompile(`^[a-z][a-z0-9]*([_-][a-z0-9]+)*$`)
	opName       = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	resource     = regexp.MustCompile(`^v[1-9][0-9]*/[a-z][a-z0-9_-]*$`)
	fieldName    = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z][a-z0-9]*)*$`)
	topicName    = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+\.v[1-9][0-9]*$`)
)

func OperationField(field string) string  { return camel(field) }
func ValidOperationName(name string) bool { return opName.MatchString(name) }

func (o Operation) Predicate() string { return o.checked }

func (o Operation) RuleLiteral(field string) string {
	return o.contractField(field).literal()
}

// contractField keeps the entire rule tree. After pagination, items itself
// is required and each row retains its own per-field presence rules.
func (o Operation) contractField(name string) fieldDef {
	rule := o.Rules[name]
	return fieldDef{Name: name, Type: "string", Required: !rule.Optional, rule: &rule}
}

func (f fieldDef) literal() string {
	if f.rule == nil {
		return "wire.Rule{}"
	}
	return ruleSource(*f.rule)
}

// Redemption binds an opaque grant to a durable domain attempt. It has no
// HTTP replay cache and must resolve the grant again on every delivery.
func (o Operation) Redemption() bool    { return o.Action == "redeem" }
func (o Operation) GrantRequired() bool { return o.Action == "inspect" || o.Redemption() }

// Handshake issues or answers a short-lived user authentication challenge.
func (o Operation) Handshake() bool { return o.Action == "handshake" }

// Dispatch delegates a confirmed mutation to its external authority. It never
// obtains a local writer or participates in database response replay.
func (o Operation) Dispatch() bool     { return o.Action == "dispatch" }
func (o Operation) Invocation() bool   { return o.Action == "invoke" }
func (o Operation) Capability() string { return strings.TrimPrefix(o.Name, "Invoke") }

// Intake accepts an anonymous form. It has a single generated store call,
// no general command scope and no actor-keyed HTTP response cache.
func (o Operation) Intake() bool      { return o.Action == "intake" }
func (o Operation) ReplayWrite() bool { return o.Write() && !o.Intake() }
func (o Operation) BodyAttempt() bool { return o.Intake() || o.Redemption() }
func (o Operation) Independent() bool {
	return o.Intake() || o.GrantRequired() || (o.Action == "search" && o.Public)
}

func (o Operation) Write() bool { return o.Kind == "command" }

func (o Operation) acceptsBody() bool {
	return o.Method == "POST" || o.Method == "PUT" || o.Method == "PATCH"
}

func (o Operation) Idempotency() string {
	if o.BodyAttempt() {
		return "attempt_key"
	}
	if o.Write() {
		return "required"
	}
	return "none"
}
func (o Operation) Pattern() string { return o.Method + " " + o.Path }

// LookupTenant binds a platform command to the authorized object's owner.
func (o Operation) LookupTenant() bool { return o.TenantFrom != nil && o.TenantFrom.Lookup }

func (o Operation) Platform() bool { return o.Scope == "platform" }

// SharedWrite selects a shared-table transaction for an intake or untargeted platform command.
// A delegated command keeps its platform actor but writes in the specified tenant.
func (o Operation) SharedWrite() bool {
	return o.Intake() || o.Platform() && o.Write() && o.TenantFrom == nil && o.TenantBatch == nil
}

func (o Operation) Command() string { return strings.ToLower(o.Name[:1]) + o.Name[1:] }

// ParseOperations validates the same contract as the standalone SDK generator
// and then enforces the actual application capabilities.
func ParseOperations(p *manifest.Project, data []byte) ([]Operation, []Protocol, map[string][]byte, error) {
	domain, err := ParseOperationContract(p, data)
	return domain.Operations, domain.Protocols, domain.SDK, err
}

// ParseOperationContract keeps the declaration locations from contract.yaml
// alongside the same normalized contract used by the split domain syntax.
func ParseOperationContract(p *manifest.Project, data []byte) (DomainContract, error) {
	doc, err := parseContractSource("contract/contract.yaml", data)
	if err != nil {
		return DomainContract{}, err
	}
	return renderDomain(p, doc)
}

func renderOperations(p *manifest.Project, doc *contractDoc) ([]Operation, []Protocol, map[string][]byte, error) {
	if doc.Operations == nil {
		return nil, nil, nil, fmt.Errorf("需要 operations 列表")
	}
	if doc.System != "" && doc.System != p.Domain {
		return nil, nil, nil, fmt.Errorf("契约归属与项目不一致")
	}
	for _, o := range doc.Operations {
		if o.AwaitJob != "" {
			if p.Kind != "domain" || !p.Tenant || !p.Postgres || p.Embedded ||
				!slices.ContainsFunc(p.Jobs, func(j manifest.Job) bool { return j.Name == o.AwaitJob }) {
				return nil, nil, nil, fmt.Errorf("%s: awaitJob 需要非嵌入式 PostgreSQL 租户域和已声明的同名任务", o.Name)
			}
		}
		if o.Invocation() {
			bound := false
			for _, pkg := range p.Packages {
				if pkg.Path != p.Module+"/contract/"+p.Domain+"v2" {
					continue
				}
				for _, v := range pkg.Provides {
					if v.Type == "ServiceV2" && v.Name == "" {
						bound = true
					}
				}
			}
			if p.Kind != "domain" || !p.Tenant || !bound {
				return nil, nil, nil, fmt.Errorf("%s: invoke 需要租户域提供本域 contract/%sv2.ServiceV2", o.Name, p.Domain)
			}
		}
		if o.TenantBatch != nil && (!p.TenantBatch || p.Kind != "domain" || !p.Tenant || !p.Postgres || p.Embedded || len(doc.Protocols) == 0) {
			return nil, nil, nil, fmt.Errorf("%s 需要显式声明 tenantBatch 的受管 PostgreSQL 租户域", o.Name)
		}
		if o.Intake() && (p.Kind != "domain" || !p.Tenant || !p.Postgres || p.Embedded || len(doc.Protocols) == 0 || len(p.SharedTables) == 0) {
			return nil, nil, nil, fmt.Errorf("%s: intake 需要声明 sharedTables 的非嵌入式 PostgreSQL 租户域和受管适配器", o.Name)
		}
		if o.Platform() && (p.Kind != "domain" || !p.Tenant || !p.Postgres || p.Embedded || len(doc.Protocols) == 0 || o.SharedWrite() && len(p.SharedTables) == 0) {
			return nil, nil, nil, fmt.Errorf("%s: scope: platform 仅适用于带受管适配器的非嵌入式 PostgreSQL 租户域，无目标租户的写入还须声明 sharedTables", o.Name)
		}
		if o.TenantFrom != nil && (p.Kind != "domain" || !p.Postgres || !p.Tenant || p.Embedded) {
			return nil, nil, nil, fmt.Errorf("%s: tenantFrom 需要带有受管 PostgreSQL 适配器的非嵌入式租户域", o.Name)
		}
		if o.Handshake() && (p.Kind != "domain" || !p.Tenant || p.Embedded) {
			return nil, nil, nil, fmt.Errorf("%s: handshake 需要非嵌入式租户域", o.Name)
		}
		if o.Confirmation != "" && (p.Kind != "domain" || !p.Tenant || !p.Postgres || p.Embedded) {
			return nil, nil, nil, fmt.Errorf("%s: confirmation 需要 PostgreSQL 租户域", o.Name)
		}
		if o.InvalidateLocal && (p.Kind != "domain" || !p.Tenant || !p.Postgres || len(doc.Protocols) == 0) {
			return nil, nil, nil, fmt.Errorf("%s: invalidateLocal 需要带有受管适配器的 PostgreSQL 租户域", o.Name)
		}
		if o.SharedWhen != nil && (p.Kind != "domain" || !p.Postgres || !p.Tenant || p.Embedded || len(p.SharedTables) == 0 || len(doc.Protocols) == 0) {
			return nil, nil, nil, fmt.Errorf("%s: sharedWhen 需要声明 sharedTables 和协议的非嵌入式租户域", o.Name)
		}
	}
	for _, g := range doc.Protocols {
		for _, route := range g.Routes {
			if route.Permission != "" {
				if p.Kind != "domain" {
					return nil, nil, nil, fmt.Errorf("%s: permission 协议只能由域提供", g.Name)
				}
				if b, ok := p.Exposure[p.Domain+"."+g.Name]; ok && b.Audience != "user" {
					return nil, nil, nil, fmt.Errorf("%s: permission 协议只能使用 user 受众", g.Name)
				}
			}
			if !g.Probe() && p.Kind == "domain" && route.Pattern == "GET /"+p.Domain+"/ping" {
				return nil, nil, nil, fmt.Errorf("域探针必须选择 Liveness 或 Readiness")
			}
		}
		if g.Probe() && (p.Kind != "domain" || g.Routes[0].Pattern != "GET /"+p.Domain+"/ping") {
			return nil, nil, nil, fmt.Errorf("%s 只允许域的 GET /%s/ping", g.Name, p.Domain)
		}
	}
	if !p.Postgres && (len(doc.Protocols) > 0 || slices.ContainsFunc(doc.Operations, Operation.Write)) {
		return nil, nil, nil, fmt.Errorf("command 和协议适配器需要 postgres")
	}
	files, err := renderResolvedContract("contract/contract.yaml", doc)
	if err != nil {
		return nil, nil, nil, err
	}
	return doc.Operations, doc.Protocols, files, nil
}

func prepareOperations(api *contractDoc) error {
	if api.Methods != nil || api.Mode != "" {
		return fmt.Errorf("operations 不允许并列声明 methods 或 mode")
	}
	if api.Package == "" {
		api.Package = "api"
	}
	if len(api.Operations) > 0 && api.System == "" {
		owner, _, _ := strings.Cut(api.Operations[0].Resource, "/")
		api.System = owner
	}

	names, routes, topics, permissions := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, o := range api.Operations {
		if err := o.route(api.System); err != nil {
			return fmt.Errorf("%s: %w", o.Name, err)
		}
		api.Operations[i] = o
		name := strings.ToLower(o.Name)
		if !opName.MatchString(o.Name) || !token.IsIdentifier(o.Command()) || name == "ping" || names[name] || (o.Declaration == nil && routes[o.Pattern()]) {
			return fmt.Errorf("无效或重复的操作/路由 %q %q", o.Name, o.Pattern())
		}
		names[name] = true
		routes[o.Pattern()] = true
		if err := o.validate(api.System); err != nil {
			return fmt.Errorf("%s: %w", o.Name, err)
		}
		checked, err := predicate(o)
		if err != nil {
			return fmt.Errorf("%s: %w", o.Name, err)
		}
		if o.Paginated() {
			if err := o.paginate(); err != nil {
				return fmt.Errorf("%s: %w", o.Name, err)
			}
		}
		o.checked = checked
		api.Operations[i] = o
		if o.Inbox != "" {
			if topics[o.Inbox] {
				return fmt.Errorf("重复的 inbox topic %q", o.Inbox)
			}
			topics[o.Inbox] = true
		}
		if mode, ok := permissions[o.Permission]; ok && mode != o.Challenge {
			return fmt.Errorf("权限 %q 的 challenge 声明不一致", o.Permission)
		}
		permissions[o.Permission] = o.Challenge
		if extra := o.ScopePermission(); extra != "" {
			if permissions[extra] {
				return fmt.Errorf("权限 %q 的 challenge 声明不一致", extra)
			}
			permissions[extra] = false
		}
		slices.Sort(o.Output)
	}
	for _, o := range api.Operations {
		if o.Redemption() && names["resolve"+strings.ToLower(o.Name)+"grant"] {
			return fmt.Errorf("operation conflicts with grant resolver")
		}
		if (o.Declaration != nil || o.Write() || o.Dispatch()) && names["authorize"+strings.ToLower(o.Name)] {
			return fmt.Errorf("操作名与 %s 的授权方法冲突", o.Name)
		}
	}
	slices.SortFunc(api.Operations, func(a, b Operation) int { return cmp.Compare(a.Name, b.Name) })
	if err := CheckProtocols(api.Protocols, api.Operations, api.System); err != nil {
		return err
	}
	for _, o := range api.Operations {
		// Invocations already have a V2 wire contract. Do not publish an empty
		// second method on the ordinary scalar SDK.
		if o.Invocation() {
			continue
		}
		m := methodDef{predicate: o.checked, Name: o.Name, Path: "/rpc/" + api.System + "/" + o.Name, Doc: o.Name + " " + o.Kind}
		for _, name := range slices.Sorted(maps.Keys(o.Input)) {
			m.Request = append(m.Request, o.contractField(name))
		}
		for _, name := range o.Output {
			m.Response = append(m.Response, o.contractField(name))
		}
		api.Methods = append(api.Methods, m)
	}
	return nil
}

func (o Operation) HasOptionalOutput() bool {
	return slices.ContainsFunc(o.Output, func(name string) bool { return o.Rules[name].Optional })
}

func (o Operation) SensitiveOutput() bool {
	return slices.ContainsFunc(o.Output, func(name string) bool { return o.Rules[name].Sensitive })
}

// NoStore reports whether the generated operation handler disables caching.
// MountContractOperation additionally disables caching for host-bound routes.
func (o Operation) NoStore() bool {
	return o.Handshake() || o.Dispatch() || o.Independent() || o.SensitiveOutput() || o.Action == "current"
}

func (o Operation) SensitiveInput() bool {
	for field := range o.Input {
		if o.Rules[field].Sensitive {
			return true
		}
	}
	return false
}

func (o *Operation) route(owner string) error {
	group, rest, ok := strings.Cut(o.Resource, "/")
	if !ok || group != owner || !resource.MatchString(rest) {
		return fmt.Errorf("resource 必须为 %s/v<主版本>/<资源>", owner)
	}
	o.Path = "/" + o.Resource
	o.Success = 200
	o.Kind = "command"
	switch o.Action {
	case "dispatch", "handshake":
		o.Kind = o.Action
		o.Method = "POST"
		o.Path += "/" + o.Action
	case "invoke":
		o.Kind = "invocation"
		o.Method = "POST"
		o.Path += "/invoke"
	case "list", "report":
		o.Method = "GET"
		o.Kind = "query"
		if o.Action == "report" {
			o.Path += "/reports/summary"
		}
	case "current":
		if o.Public || len(o.Input) != 0 {
			return fmt.Errorf("current 需要权限且不接受请求字段")
		}
		o.Method = "GET"
		o.Kind = "query"
	case "read":
		o.Method = "GET"
		if o.Declaration == nil || o.Input["id"] != "" {
			o.Path += "/{id}"
		}
		o.Kind = "query"
	case "intake":
		o.Method = "POST"
		o.Path += "/intake"
		o.Success = 201
	case "redeem":
		o.Method = "POST"
		o.Path += "/redeem"
		o.Kind = "redemption"
	case "inspect":
		o.Method = "POST"
		o.Path += "/inspect"
		o.Kind = "query"
	case "search":
		o.Method = "POST"
		o.Path += "/search"
		o.Kind = "query"
	case "create":
		o.Method = "POST"
		o.Success = 201
	case "replace", "patch", "delete":
		o.Method = map[string]string{"replace": "PUT", "patch": "PATCH", "delete": "DELETE"}[o.Action]
		o.Path += "/{id}"
	default:
		verb, ok := strings.CutPrefix(o.Action, "action.")
		if !ok || !fieldName.MatchString(verb) || slices.Contains([]string{"handshake", "dispatch", "signal", "invoke", "current", "read", "list", "report", "search", "inspect", "redeem", "intake", "create", "replace", "patch", "delete"}, verb) {
			return fmt.Errorf("无效的资源动作 %q", o.Action)
		}
		o.Method = "POST"
		o.Path += "/{id}/actions/" + verb
	}
	return nil
}

func (o Operation) validateSnapshot() error {
	if o.Snapshot == nil {
		return nil
	}
	if !o.Write() || o.Inbox != "" || len(o.Snapshot) == 0 {
		return fmt.Errorf("snapshot 只适用于无 Inbox 的命令，且必须声明字段")
	}
	seen := map[string]bool{}
	for field, source := range o.Input {
		_, key, _ := strings.Cut(source, ".")
		seen[OperationField(key)] = true
		seen[OperationField(field)] = true
	}
	for _, field := range o.Output {
		seen[OperationField(field)] = true
	}
	for _, field := range slices.Sorted(maps.Keys(o.Snapshot)) {
		name := OperationField(field)
		if !fieldName.MatchString(field) || seen[name] {
			return fmt.Errorf("snapshot 字段无效或与操作字段重名 %q", field)
		}
		seen[name] = true
		switch o.Snapshot[field] {
		case "int64", "string", "bool":
		default:
			return fmt.Errorf("snapshot 字段 %q 只支持 int64、string、bool", field)
		}
	}
	return nil
}

func (o Operation) CommandScope() string {
	if o.TenantBatch != nil {
		return "BatchScope"
	}
	return "CommandScope"
}

func (o Operation) ScopePermission() string {
	if o.TenantBatch != nil {
		return o.TenantBatch.Permission
	}
	if o.SharedWhen != nil {
		return o.SharedWhen.Permission
	}
	if o.TenantFrom != nil {
		return o.TenantFrom.Permission
	}
	return ""
}

func (o Operation) validate(owner string) error {
	if o.AwaitJob != "" {
		if !opName.MatchString(o.AwaitJob) || o.Action != "create" || o.Scope != "" || o.Public || o.Permission == "" ||
			o.TenantFrom != nil || o.TenantBatch != nil || o.SharedWhen != nil || o.Guarded || o.InvalidateLocal || o.Inbox != "" ||
			o.Snapshot != nil || o.Challenge || o.SensitiveOutput() || o.Input["command_id"] != "body.command_id" ||
			o.Rules["command_id"].Format != "uuid" || o.Rules["command_id"].Optional {
			return fmt.Errorf("awaitJob 只允许当前租户持久命令，需要必填 UUID command_id 和非敏感回执")
		}
	}
	if o.Handshake() {
		name, ok := strings.CutPrefix(o.Name, "Handshake")
		issue := slices.Equal(o.Output, []string{"challenge_id", "challenge"})
		answer := slices.Equal(o.Output, []string{"confirmation_id"})
		if !ok || !opName.MatchString(name) || o.Public || o.Guarded || o.Challenge || o.Confirmation != "" || o.Snapshot != nil || o.TenantFrom != nil || o.TenantBatch != nil || o.SharedWhen != nil || o.Inbox != "" || o.InvalidateLocal || len(o.Input) == 0 || (!issue && !answer) {
			return fmt.Errorf("handshake 只允许已登录用户发起或回答认证挑战")
		}
		proof := false
		for name := range o.Input {
			if name != "challenge_id" && o.Rules[name].Sensitive && !o.Rules[name].Optional {
				proof = true
			}
		}
		if answer && (o.Input["challenge_id"] != "body.challenge_id" || o.Rules["challenge_id"].Optional || !proof) {
			return fmt.Errorf("回答挑战需要 challenge_id 与敏感凭证")
		}
		for field, src := range o.Input {
			rule := o.Rules[field]
			if src != "body."+field || rule.Composite() || rule.MaxLength > 65536 || (rule.MaxLength < 1 && len(rule.Enum) == 0) {
				return fmt.Errorf("handshake 只允许同名有界正文字段")
			}
		}
		for _, field := range o.Output {
			rule := o.Rules[field]
			if o.Input[field] != "" || rule.Optional || rule.Composite() || rule.Sensitive || rule.MaxLength < 1 || rule.MaxLength > 4096 || len(rule.Enum) > 0 {
				return fmt.Errorf("handshake 的挑战或确认编号必须是独立有界字段")
			}
		}
	}
	if o.Dispatch() {
		name, ok := strings.CutPrefix(o.Name, "Dispatch")
		if !ok || !opName.MatchString(name) || o.Confirmation == "" || len(o.Input) == 0 || o.Public || o.Guarded || o.TenantFrom != nil || o.TenantBatch != nil || o.SharedWhen != nil || o.Snapshot != nil || o.InvalidateLocal || o.Inbox != "" {
			return fmt.Errorf("dispatch 需要 Dispatch 前缀、逐笔确认、独立用户身份和显式正文字段")
		}
		for name, src := range o.Input {
			if src != "body."+name {
				return fmt.Errorf("dispatch 只接受同名正文字段")
			}
		}
	}
	// A short platform receipt is a constrained dispatch. The target holds
	// the state. There is no separate path without object authorization.
	if o.Dispatch() && o.Platform() && slices.Contains(o.Output, "receipt") && !o.SensitiveOutput() {
		receipt := o.Rules["receipt"]
		if !slices.Equal(o.Output, []string{"receipt"}) || o.Input["receipt"] != "" || receipt.Optional || receipt.Composite() || receipt.Sensitive ||
			receipt.Enum != nil || receipt.Format != "" || receipt.MaxLength < 1 || receipt.MaxLength > 128 {
			return fmt.Errorf("平台单次控制只返回有界 receipt")
		}
		for name, src := range o.Input {
			r := o.Rules[name]
			if src != "body."+name || r.Composite() || r.Sensitive || r.MaxLength > 4096 || (r.MaxLength < 1 && len(r.Enum) == 0) {
				return fmt.Errorf("平台单次控制只接受有界同名正文标量")
			}
		}
	}
	if o.Guarded && (!o.Write() || !o.Platform() || o.Confirmation == "" || o.TenantFrom == nil || o.LookupTenant() || o.Snapshot != nil || o.InvalidateLocal) {
		return fmt.Errorf("guarded 仅适用于显式指定目标租户并逐笔确认的平台命令，不能组合 snapshot 或 invalidateLocal")
	}
	if o.Invocation() {
		if !strings.HasPrefix(o.Name, "Invoke") || !opName.MatchString(o.Capability()) || o.Permission != owner+":invoke" {
			return fmt.Errorf("invoke 需要 Invoke 开头的能力名和本域 invoke 权限")
		}
		if o.Public || o.Confirmation != "" || o.Challenge || o.Scope != "" || o.Inbox != "" || o.Validate != "" || o.Input != nil || o.Output != nil || o.Summary != nil || o.Rules != nil || o.Snapshot != nil || o.TenantFrom != nil || o.SharedWhen != nil || o.TenantBatch != nil || o.InvalidateLocal {
			return fmt.Errorf("invoke 只使用现有 V2 请求和响应类型，不允许其它字段映射、访问策略或写入选项")
		}
		return nil
	}
	if batch := o.TenantBatch; batch != nil {
		action, own := strings.CutPrefix(batch.Permission, owner+":")
		if !o.Write() || o.Permission == "" || o.Public || o.Inbox != "" || o.Challenge || o.InvalidateLocal || o.SharedWhen != nil || o.TenantFrom != nil || !own || !sharedAction.MatchString(action) || batch.Permission == o.Permission {
			return fmt.Errorf("tenantBatch 要求独立的本域批处理权限和受保护命令，不能与 tenantFrom、sharedWhen、Inbox、challenge 或缓存失效组合")
		}
	}
	if o.Scope != "" && (!o.Platform() || o.Public || o.Permission == "" || o.Challenge || o.Inbox != "" || o.SharedWhen != nil) {
		return fmt.Errorf("scope 只支持 platform，不能与公开入口、challenge、Inbox 或 sharedWhen 组合")
	}
	if s := o.TenantFrom; s != nil {
		action, own := strings.CutPrefix(s.Permission, owner+":")
		if !o.Write() || o.Public || o.Inbox != "" || o.Challenge || o.SharedWhen != nil || !own || !sharedAction.MatchString(action) || s.Permission == o.Permission {
			return fmt.Errorf("tenantFrom 仅支持无共享选择、Inbox 和 challenge 的受保护命令，须另设本域权限")
		}
		r := o.Rules[s.Field]
		if s.Lookup {
			id := o.Rules["id"]
			if !o.Platform() || s.Field != "" || o.Input["id"] == "" || id.Optional || id.Composite() || id.Default != "" {
				return fmt.Errorf("tenantFrom.lookup 需要平台命令和必填的对象 id，不能指定 field")
			}
		} else if !strings.HasPrefix(o.Input[s.Field], "body.") || r.Optional || r.Composite() || (r.Format != "uuid" && r.Format != "tenant_key") || r.Default != "" {
			return fmt.Errorf("tenantFrom 需要正文中必填的 uuid 或 tenant_key 字段")
		}
	}
	if o.InvalidateLocal && (!o.Write() || o.Public || o.Inbox != "" || o.SharedWhen != nil || !slices.Contains(o.Output, "id") || o.Complex("id") || o.Rules["id"].Optional) {
		return fmt.Errorf("invalidateLocal 只支持返回必填标量 id 的受保护命令，不支持公开、sharedWhen 或 Inbox 操作")
	}
	if s := o.SharedWhen; s != nil {
		r := o.Rules[s.Field]
		action, own := strings.CutPrefix(s.Permission, owner+":")
		if !o.Write() || o.Public || o.Inbox != "" || o.Challenge || !own || !sharedAction.MatchString(action) || s.Permission == o.Permission {
			return fmt.Errorf("sharedWhen 仅适用于无 Inbox、无 challenge 的受保护命令，须另设本域权限")
		}
		if !strings.HasPrefix(o.Input[s.Field], "query.") || r.Optional || r.Composite() || len(r.Enum) != 2 || !fieldName.MatchString(s.Value) || !slices.Contains(r.Enum, s.Value) {
			return fmt.Errorf("sharedWhen 需要必填查询字段和二选一枚举中的固定值")
		}
	}
	if err := o.validateSnapshot(); err != nil {
		return err
	}
	for _, field := range slices.Sorted(maps.Keys(o.Rules)) {
		if _, ok := o.Input[field]; !ok && !slices.Contains(o.Output, field) {
			return fmt.Errorf("未声明的规则字段 %q", field)
		}
		rule := o.Rules[field]
		if rule.Sensitive {
			if slices.Contains(o.Output, field) {
				id := o.Rules["command_id"]
				confirmed := o.Confirmation != "" && (o.Write() || o.Dispatch())
				identified := o.Input["command_id"] == "body.command_id" && !id.Optional && id.Format == "uuid"
				bounded := !rule.Composite() && rule.Enum == nil && rule.Format == "" && rule.MaxLength >= 1 && rule.MaxLength <= 65536
				if !confirmed || !identified || !bounded || o.Input[field] != "" {
					return fmt.Errorf("%s: 敏感输出需要逐笔确认、必填的 body.command_id UUID 和独立的有界字符串", field)
				}
			} else if !strings.HasPrefix(o.Input[field], "body.") || rule.Enum != nil {
				return fmt.Errorf("%s: 敏感字段只可来自正文，不可枚举或投影", field)
			}
		}
		if other := rule.DistinctFrom; other != "" {
			if o.Complex(other) || o.Rules[other].Optional || other == field || o.Input[field] == "" || o.Input[other] == "" || slices.Contains(o.Output, field) {
				return fmt.Errorf("%s: distinct_from 需要另一个输入字段且不可用于输出", field)
			}
		}
		if err := o.Rules[field].Check(); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
		if rule.Optional && rule.Composite() {
			src, input := o.Input[field]
			output := slices.Contains(o.Output, field)
			bodyOnly := !output && o.acceptsBody() && strings.HasPrefix(src, "body.")
			objectOnly := !input && output && rule.Fields != nil
			if !bodyOnly && !objectOnly {
				return fmt.Errorf("%s: 可选复合字段仅支持独立的正文输入或固定结构的对象输出", field)
			}
		} else if src, input := o.Input[field]; input && hasOptional(rule) {
			filter := !o.Write() && strings.HasPrefix(src, "query.")
			body := o.acceptsBody() && strings.HasPrefix(src, "body.")
			if !(filter || body) || rule.Sensitive && !rule.Optional && rule.Items == nil || slices.Contains(o.Output, field) {
				return fmt.Errorf("%s: optional 输入仅允许独立的只读查询或请求正文中的标量字段，敏感输入中的可选字段只能是顶层标量或数组元素内的标量", field)
			}
		}
		if rule.Composite() {
			if src, ok := o.Input[field]; ok && !strings.HasPrefix(src, "body.") {
				return fmt.Errorf("%s: 复合输入仅支持正文", field)
			}
			if err := validateNames(rule); err != nil {
				return err
			}
		}
	}
	action, own := strings.CutPrefix(o.Permission, owner+":")
	if o.Confirmation != "" {
		current := o.Scope == "" && o.TenantFrom == nil && o.SharedWhen == nil && o.TenantBatch == nil
		// The verifier sees the original request, not the result of an owner lookup.
		platform := o.Platform() && !o.LookupTenant() && (!o.SensitiveOutput() || o.Dispatch())
		// Batch confirmation covers the original caller's request. It grants
		// neither access to a target tenant nor delivery of sensitive output.
		batch := o.TenantBatch != nil && !o.SensitiveOutput()
		if !fieldName.MatchString(o.Confirmation) || (!o.Write() && !o.Dispatch()) || o.Public || o.Challenge || o.Inbox != "" || !(current || platform || batch) {
			return fmt.Errorf("confirmation 仅用于当前租户命令、无敏感输出的租户批处理或无敏感输出的平台命令（共享表或正文指定单个租户）或独立用户 dispatch")
		}
	}
	if o.Public && (o.Permission != "" || o.Challenge) || !o.Public && (!own || !fieldName.MatchString(action)) {
		return fmt.Errorf("显式选择本域 permission 或 public，并仅在权限码上使用 challenge")
	}
	if o.Intake() {
		if !o.Public || !strings.HasPrefix(o.Name, "Submit") || o.Name == "Submit" || o.Inbox != "" || o.Snapshot != nil || o.Validate != "" {
			return fmt.Errorf("intake 需要公开的 Submit 操作，不接受订阅、快照或额外表达式")
		}
		key, receipt := o.Rules["attempt_key"], o.Rules["receipt"]
		if len(o.Input) < 2 || o.Input["attempt_key"] != "body.attempt_key" || key.Optional || key.Format != "uuid" ||
			!slices.Equal(o.Output, []string{"receipt"}) || receipt.Optional || receipt.Format != "uuid" || receipt.Enum != nil || o.Input["receipt"] != "" {
			return fmt.Errorf("intake 仅使用必填的 body.attempt_key UUID 和独立 receipt UUID")
		}
		for name, src := range o.Input {
			r := o.Rules[name]
			if src != "body."+name || !r.Sensitive || r.Composite() || r.MaxLength < 1 || r.MaxLength > 4096 {
				return fmt.Errorf("intake 只允许有界、敏感的同名正文标量字段")
			}
		}
	} else if o.Write() && o.Public {
		return fmt.Errorf("写入动作需要 permission")
	}
	if o.Inbox != "" && (!o.Write() || !topicName.MatchString(o.Inbox)) {
		return fmt.Errorf("inbox 仅限写入且需要有版本的 topic")
	}
	if o.Summary != nil && o.Action != "report" {
		return fmt.Errorf("summary 仅适用于 report")
	}
	if o.Input == nil || len(o.Output) == 0 {
		return fmt.Errorf("必须声明 input 和非空 output")
	}
	keys, sources := map[string]bool{}, map[string]bool{}
	sensitive := o.SensitiveInput()
	if o.Redemption() {
		key := o.Rules["attempt_key"]
		if !strings.HasPrefix(o.Name, "Redeem") || o.Name == "Redeem" || o.Input["attempt_key"] != "body.attempt_key" || key.Optional || key.MaxLength < 1 || key.MaxLength > 128 || !key.Sensitive || o.Complex("attempt_key") || key.Format != "" {
			return fmt.Errorf("redeem requires a Redeem name and a bounded sensitive body.attempt_key")
		}
		for _, name := range o.Output {
			if slices.Contains([]string{"String", "GoString", "LogValue"}, OperationField(name)) {
				return fmt.Errorf("redeem output name conflicts with redaction")
			}
		}
	}
	if o.GrantRequired() {
		r := o.Rules["token"]
		limit := 4096
		if o.Action == "inspect" {
			limit = 8192
		}
		if !o.Public || (!o.Redemption() && len(o.Input) != 1) || o.Input["token"] != "body.token" || !r.Sensitive || r.Optional || o.Complex("token") || r.Format != "" || r.MaxLength < 1 || r.MaxLength > limit {
			return fmt.Errorf("%s 只接受 public 和必填的敏感 body.token 字符串，max_length 必须在 1 到 4096 之间", o.Action)
		}
	}
	if o.Action == "search" {
		if !sensitive {
			return fmt.Errorf("search 需要敏感正文输入")
		}
		if o.Public {
			// A single opaque grant belongs to inspect. Multiple lookup factors
			// must be matched together by the owner, never by an HTTP adapter.
			required := 0
			for name, src := range o.Input {
				r := o.Rules[name]
				if src != "body."+name || !r.Sensitive || r.Composite() || r.MaxLength < 1 || r.MaxLength > 512 || name == "token" {
					return fmt.Errorf("公开 search 只允许长度上限为 1 到 512 的同名敏感正文标量，令牌读取使用 inspect")
				}
				if !r.Optional {
					required++
				}
			}
			if required < 2 {
				return fmt.Errorf("公开 search 至少需要两个必填的敏感条件")
			}
			for _, name := range o.Output {
				if o.Complex(name) {
					return fmt.Errorf("公开 search 只返回单条标量投影")
				}
			}
		}
	}
	for field, src := range o.Input {
		if sensitive && (OperationField(field) == "String" || OperationField(field) == "GoString" || OperationField(field) == "LogValue") {
			return fmt.Errorf("字段 %q 与脱敏方法冲突", field)
		}
		loc, key, _ := strings.Cut(src, ".")
		if !fieldName.MatchString(field) || keys[OperationField(field)] || !fieldName.MatchString(key) || sources[src] {
			return fmt.Errorf("无效或重复的输入映射 %q → %q", field, src)
		}
		if (o.Action == "search" || o.Redemption()) && loc != "body" {
			return fmt.Errorf("%s 只允许正文输入", o.Action)
		}
		if !(loc == "query" || src == "path.id" || o.acceptsBody() && loc == "body") {
			return fmt.Errorf("输入来源 %q 不可用", src)
		}
		keys[OperationField(field)], sources[src] = true, true
	}
	if strings.Contains(o.Path, "/{id}") != sources["path.id"] {
		return fmt.Errorf("路径参数 {id} 必须与 path.id 一一对应")
	}
	keys = map[string]bool{}
	for _, field := range o.Output {
		if o.SensitiveOutput() && slices.Contains([]string{"String", "GoString", "LogValue"}, OperationField(field)) {
			return fmt.Errorf("敏感输出与脱敏方法同名 %q", field)
		}
		if !fieldName.MatchString(field) || keys[OperationField(field)] {
			return fmt.Errorf("无效或重复的输出字段 %q", field)
		}
		keys[OperationField(field)] = true
	}
	return nil
}
