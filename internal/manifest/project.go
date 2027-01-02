// Package manifest parses the single declaration shared by check, sync and
// application generation. The project format is independent of protocol versions.
package manifest

import (
	"bytes"
	"fmt"
	"go/token"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/module"

	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/internal/tenantplan"
)

const Org = "github.com/forgeplex/"
const Framework = Org + "appkit"

type HTTPExposure struct {
	Provider string `yaml:"provider"`
	Audience string `yaml:"audience"`
	Scheme   string `yaml:"scheme"`
	Policy   string `yaml:"policy"`
}

type Job struct {
	Name     string `yaml:"name"`
	Interval int    `yaml:"intervalSeconds"`
	Timeout  int    `yaml:"timeoutSeconds"`
	Backoff  int    `yaml:"backoffSeconds"`
	Attempts int    `yaml:"maxAttempts"`
}
type Project struct {
	ErrorCodes        string                  `yaml:"errorCodes,omitempty"`
	Deployment        *Deployment             `yaml:"deployment"`
	Jobs              []Job                   `yaml:"jobs"`
	Exposure          map[string]HTTPExposure `yaml:"exposure"`
	ManagedPrefix     string                  `yaml:"managedPrefix"`
	Targets           []Target                `yaml:"-"`
	Adapters          Adapters                `yaml:"adapters"`
	Settings          bool                    `yaml:"settings"`
	WriteCodec        bool                    `yaml:"writeCodec"`
	TenantBatch       bool                    `yaml:"tenantBatch"`
	Embedded          bool                    `yaml:"embedded"`
	tenantplan.Layout `yaml:",inline"`
	BuiltinPackages   bool              `yaml:"builtinPackages"`
	Version           int               `yaml:"version"`
	Kind              string            `yaml:"kind"`
	Domain            string            `yaml:"domain"`
	System            string            `yaml:"system"`
	Module            string            `yaml:"module"`
	Contracts         string            `yaml:"contracts"`
	AllowRequires     []string          `yaml:"allowRequires"`
	Libraries         []string          `yaml:"libraries"`
	Packages          []Package         `yaml:"packages"`
	Postgres          bool              `yaml:"postgres"`
	Tenant            bool              `yaml:"tenant"`
	Retention         *retention.Policy `yaml:"retention"`
	Modules           []Module          `yaml:"modules"`
}
type Module struct {
	Builtins []string `yaml:"builtins"`
	Path     string   `yaml:"path"`
	Postgres bool     `yaml:"postgres"`
}

// Worker binds a local event processor to its generated contract without
// linking a domain server. Dependencies are named types from declared contracts.
type Worker struct {
	Writes bool          `yaml:"writes,omitempty"`
	Name   string        `yaml:"name"`
	Inputs []WorkerInput `yaml:"inputs,omitempty"`
}
type WorkerInput struct {
	Field string `yaml:"field"`
	Path  string `yaml:"path"`
	Type  string `yaml:"type"`
}
type Package struct {
	Worker   *Worker    `yaml:"worker,omitempty"`
	Path     string     `yaml:"path"`
	Provides []Instance `yaml:"provides"`
	Consumes []Use      `yaml:"consumes"`
	Remotes  []Remote   `yaml:"remotes"`
}
type Instance struct {
	Type string `yaml:"type"`
	Name string `yaml:"name"`
}
type Use struct {
	Methods     []string `yaml:"methods,omitempty"`
	MethodsLine int      `yaml:"-"`
	NameFrom    string   `yaml:"nameFrom"`
	Instance    `yaml:",inline"`
	Field       string `yaml:"field"`
	Optional    bool   `yaml:"optional"`
}
type Remote struct {
	Instance `yaml:",inline"`
	Config   string `yaml:"config"`
}

var ident = regexp.MustCompile(`^[a-z][a-z0-9]*$`)
var binding = regexp.MustCompile(`^[a-z][a-z0-9._-]*$`)

// ParseV2 is the only project decoder. Reject older formats before processing
// optional fields, loading source, running tools or materializing any files.
func ParseV2(data []byte) (*Project, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, fmt.Errorf(".appkit.yml: 解析 version: %w", err)
	}
	var header struct {
		Version int `yaml:"version"`
	}
	if err := document.Decode(&header); err != nil {
		return nil, fmt.Errorf(".appkit.yml: 解析 version: %w", err)
	}
	if header.Version != 2 {
		return nil, fmt.Errorf(".appkit.yml: 仅支持 version: 2，当前为 %d。请先迁移项目声明、入口和装配，参见 docs/APPLICATIONS.md", header.Version)
	}
	if err := checkDeclaration(&document, nil); err != nil {
		return nil, err
	}
	var declaration struct {
		Project      `yaml:",inline"`
		Applications map[string]application `yaml:"applications"`
	}
	if err := Strict(data, &declaration); err != nil {
		return nil, fmt.Errorf(".appkit.yml: 解析失败: %w", err)
	}
	p := declaration.Project
	if err := p.selectApplications(declaration.Applications); err != nil {
		return nil, err
	}
	if err := p.consumerMethods(data); err != nil {
		return nil, err
	}
	if err := p.validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

func Strict(data []byte, out any) error {
	d := yaml.NewDecoder(bytes.NewReader(data))
	d.KnownFields(true)
	if err := d.Decode(out); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("只允许一个 YAML 文档")
	}
	return nil
}

func (p Project) Name() string {
	if p.Kind == "system" {
		return p.System
	}
	return p.Domain
}
func (p Project) HasRemotes() bool {
	for _, pkg := range p.Packages {
		if len(pkg.Remotes) > 0 {
			return true
		}
	}
	return false
}

func (p Project) Service() string {
	if p.Kind == "system" {
		return p.System
	}
	return p.Domain + "d"
}
func Under(path, base string) bool {
	return base != "" && (path == base || strings.HasPrefix(path, base+"/"))
}

// namespace returns a complete module path prefix without a trailing slash.
// A hosted repository and its nested modules share one owner. Other module
// paths can name a managed parent explicitly (for example a GitLab group).
func (p Project) namespace() string {
	if p.ManagedPrefix != "" {
		return p.ManagedPrefix
	}
	base, _, ok := module.SplitPathVersion(p.Module)
	if !ok {
		return ""
	}
	parts := strings.Split(base, "/")
	if len(parts) < 3 {
		return ""
	}
	if parts[0] == "github.com" || parts[0] == "bitbucket.org" {
		return strings.Join(parts[:2], "/")
	}
	return strings.Join(parts[:len(parts)-1], "/")
}

// ManagedPrefixes is the single policy used for imports, requirements and lint.
// A trailing slash prevents an owner such as "acme" from matching "acme-tools".
func (p Project) ManagedPrefixes() []string {
	prefixes := []string{Org}
	if ns := p.namespace(); ns != "" && ns+"/" != Org {
		prefixes = append(prefixes, ns+"/")
	}
	return prefixes
}
func (p Project) Managed(imp string) bool {
	for _, base := range p.ManagedPrefixes() {
		if strings.HasPrefix(imp, base) {
			return true
		}
	}
	return false
}

func (p Project) nested(path string) string {
	if Under(path, Framework) {
		return ""
	}
	for _, base := range p.ManagedPrefixes() {
		rest, ok := strings.CutPrefix(path, base)
		if !ok {
			continue
		}
		repo, tail, ok := strings.Cut(rest, "/")
		if !ok || repo == "" {
			continue
		}
		owner := base + repo
		if segment, rest, more := strings.Cut(tail, "/"); more && Under(rest, "contract") {
			// Accept only canonical Go major-version suffixes, never a facade
			// such as domain-catalog/public/contract.
			if _, major, valid := module.SplitPathVersion(owner + "/" + segment); valid && major == "/"+segment {
				return owner + major + "/contract"
			}
		}
		if Under(tail, "contract") {
			return owner + "/contract"
		}
	}
	return ""
}
func (p Project) isDomain(path string) bool {
	for _, base := range p.ManagedPrefixes() {
		if strings.HasPrefix(path, base+"domain-") {
			return true
		}
	}
	return false
}

func (p Project) ContractModule(path string) string {
	if Under(path, p.Contracts) {
		return p.Contracts
	}
	if Under(path, p.Module+"/contract") {
		return p.Module + "/contract"
	}
	return p.nested(path)
}

var workerName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func (p Project) validate() error {
	if p.ErrorCodes != "" && (p.Kind != "domain" || p.ErrorCodes != "strict" && p.ErrorCodes != "baseline") {
		return fmt.Errorf("errorCodes 仅用于域，支持 strict 或 baseline")
	}
	if len(p.Jobs) > 0 && (p.Kind != "domain" || !p.Postgres || p.Embedded) {
		return fmt.Errorf("jobs 需要 PostgreSQL 域宿主")
	}
	names := map[string]bool{}
	for _, j := range p.Jobs {
		if !token.IsIdentifier(j.Name) || !token.IsExported(j.Name) || names[j.Name] || j.Interval < 1 || j.Interval > 86400 || j.Timeout < 1 || j.Timeout > 86400 || j.Backoff < 1 || j.Backoff > 3600 || j.Attempts < 1 || j.Attempts > 100 {
			return fmt.Errorf("jobs: 无效或重复的任务 %q", j.Name)
		}
		names[j.Name] = true
	}

	if len(p.Targets) > 0 && len(p.Exposure) > 0 {
		return fmt.Errorf("多程序宿主不能共享 HTTP 暴露清单")
	}
	if err := validateExposure(p.Exposure); err != nil {
		return err
	}
	for _, target := range p.Targets {
		if len(target.Exposure) > 0 && target.Mode != "postgres" && !(target.Mode == "embedded" && target.RequestGuard) {
			return fmt.Errorf("exposure 只允许 postgres 或声明 requestGuard 的 embedded 目标")
		}
		if err := validateExposure(target.Exposure); err != nil {
			return err
		}
	}
	if p.Kind != "domain" && p.Kind != "system" {
		return fmt.Errorf("version 2 需要 kind: domain 或 system")
	}
	if !ident.MatchString(p.Name()) || !token.IsIdentifier(p.Name()) || slices.Contains([]string{"appkit", "domain", "main", "internal", "http", "postgres", "module", "inbox", "contract", "cmd", "sqlc", "root", "remote", "test", "db", "vendor"}, p.Name()) {
		return fmt.Errorf("version 2 的 %s 名称 %q 非法或保留", p.Kind, p.Name())
	}
	if prefix := p.ManagedPrefix; prefix != "" {
		if module.CheckPath(prefix) != nil || prefix == p.Module || !Under(p.Module, prefix) || prefix == "github.com" || prefix == "bitbucket.org" || prefix == "gitlab.com" {
			return fmt.Errorf("managedPrefix 必须为本项目所属的上级模块路径，得到 %q", prefix)
		}
		if strings.HasPrefix(p.Module, "github.com/") || strings.HasPrefix(p.Module, "bitbucket.org/") {
			if strings.Count(prefix, "/") != 1 {
				return fmt.Errorf("managedPrefix 须覆盖完整仓库所有者 %q", prefix)
			}
		}
	}
	if err := module.CheckPath(p.Module); err != nil || Under(p.Module, Framework) || p.nested(p.Module) != "" {
		return fmt.Errorf("module 无效 %q", p.Module)
	}
	if p.Kind == "domain" && (p.System != "" || len(p.Modules) > 0 || p.Tenant && !p.Postgres) {
		return fmt.Errorf("domain 不能声明 system/modules，tenant 必须使用 postgres")
	}
	if p.Kind == "system" && (p.Domain != "" || p.Postgres || p.Tenant || p.BuiltinPackages) {
		return fmt.Errorf("system 只能通过 modules 声明模块资源")
	}
	if err := p.validateDeployment(); err != nil {
		return err
	}
	if err := p.validateTargets(); err != nil {
		return err
	}
	if p.WriteCodec && (!p.Postgres || p.Kind != "domain") {
		return fmt.Errorf("writeCodec 仅用于 PostgreSQL 域")
	}
	if p.TenantBatch && (!p.Tenant || !p.Postgres || p.Embedded || p.Kind != "domain") {
		return fmt.Errorf("tenantBatch 仅允许在独立租户域声明")
	}
	if p.Embedded && (!p.Postgres || p.Kind != "domain" || p.Retention != nil) {
		return fmt.Errorf("embedded 需要可嵌入的 PostgreSQL domain，不能为本地执行设置数据库清理任务")
	}
	if p.Settings && (p.Kind != "domain" || !p.Postgres) {
		return fmt.Errorf("settings 要求 PostgreSQL domain")
	}
	if p.Layout.Declared() {
		if !p.Postgres || p.Kind != "domain" {
			return fmt.Errorf("sharedTables、sharedRows 和 tenantChildren 仅允许 PostgreSQL domain 声明")
		}
		if !p.Tenant && (len(p.SharedRows) > 0 || len(p.TenantChildren) > 0) {
			return fmt.Errorf("sharedRows 和 tenantChildren 需要 tenant: true")
		}
		if _, err := p.Layout.Owners(); err != nil {
			return err
		}
	}
	if p.Retention != nil {
		if !p.Postgres || p.Kind != "domain" {
			return fmt.Errorf("retention 只允许由 PostgreSQL domain 声明")
		}
		if err := p.Retention.Validate(p.Domain); err != nil {
			return err
		}
	}
	if c := p.Contracts; c != "" && (module.CheckPath(c) != nil || p.isDomain(c) || Under(c, p.Module) || Under(p.Module, c) || Under(c, Framework) || p.nested(c) != "") {
		return fmt.Errorf("contracts 须为独立共享契约模块，得到 %q", c)
	}
	seen := map[string]bool{}
	for _, m := range p.Modules {
		if module.CheckPath(m.Path) != nil || m.Path == p.Module || p.ContractModule(m.Path) != "" || Under(m.Path, Framework) || seen[m.Path] {
			return fmt.Errorf("modules 中模块无效或重复 %q", m.Path)
		}
		seen[m.Path] = true
		names := map[string]bool{}
		for _, name := range m.Builtins {
			if !commandName.MatchString(name) || names[name] || len(p.Targets) == 0 || module.CheckImportPath(m.Path+"/builtin/"+name) != nil {
				return fmt.Errorf("modules.builtins 需要独立且不重复的包名 %q", name)
			}
			names[name] = true
		}
	}
	for _, list := range [][]string{p.AllowRequires, p.Libraries} {
		seen = map[string]bool{}
		for _, v := range list {
			if module.CheckImportPath(v) != nil || seen[v] || Under(v, Framework) || Under(v, p.Module) || p.ContractModule(v) != "" || p.isDomain(v) || strings.Contains(v, "-contracts/") || slices.Contains(p.ManagedPrefixes(), v+"/") {
				return fmt.Errorf("allowRequires/libraries 不能放行域实现、契约或重复项 %q，请在 packages 中声明精确的契约包", v)
			}
			seen[v] = true
		}
	}
	seen = map[string]bool{}
	workers := map[string]bool{}
	fields := map[string]bool{"DeclaredPermissions": p.Kind == "system"}
	for _, pkg := range p.Packages {
		base := p.ContractModule(pkg.Path)
		if module.CheckImportPath(pkg.Path) != nil || base == "" || base == pkg.Path || seen[pkg.Path] {
			return fmt.Errorf("packages 需要不重复的完整契约包路径，得到 %q", pkg.Path)
		}
		seen[pkg.Path] = true
		if w := pkg.Worker; w != nil {
			if p.Kind != "domain" || !p.BuiltinPackages || !strings.HasPrefix(pkg.Path, p.Module+"/contract/") || !workerName.MatchString(w.Name) || !token.IsIdentifier(w.Name) || w.Name == "main" || w.Name == "init" || workers[w.Name] {
				return fmt.Errorf("worker %q 需要 builtinPackages、本域契约与唯一的一级 Go 包名", w.Name)
			}
			workers[w.Name] = true
			used := map[string]bool{"Deps": true, "Pool": true, "Log": true}
			paths := map[string]bool{pkg.Path: true}
			for _, in := range w.Inputs {
				if used[in.Field] || !token.IsIdentifier(in.Field) || !token.IsExported(in.Field) || !token.IsIdentifier(in.Type) || !token.IsExported(in.Type) || paths[in.Path] || !slices.ContainsFunc(p.Packages, func(dep Package) bool { return dep.Path == in.Path }) {
					return fmt.Errorf("worker %s 需要不重复的导出字段、类型与已声明契约包，得到 %v", w.Name, in)
				}
				used[in.Field] = true
				paths[in.Path] = true
			}
		}
		if p.Kind == "system" && len(pkg.Provides) > 0 {
			return fmt.Errorf("system 不提供领域服务")
		}
		provided := map[Instance]bool{}
		consumed := map[Instance]bool{}
		remote := map[Instance]bool{}
		for _, v := range pkg.Provides {
			if !v.valid() || provided[v] {
				return fmt.Errorf("%s provides 实例无效或重复 %v", pkg.Path, v)
			}
			provided[v] = true
		}
		for _, v := range pkg.Consumes {
			where := pkg.Path
			if v.MethodsLine > 0 {
				where = fmt.Sprintf(".appkit.yml:%d: %s", v.MethodsLine, pkg.Path)
			}
			if v.NameFrom != "" && (v.Name != "" || !token.IsIdentifier(v.NameFrom) || !token.IsExported(v.NameFrom)) {
				return fmt.Errorf("%s: nameFrom 必须是唯一的导出选项名", where)
			}
			if !v.valid() || consumed[v.Instance] || provided[v.Instance] || !token.IsIdentifier(v.Field) || !token.IsExported(v.Field) || fields[v.Field] {
				return fmt.Errorf("%s consumes 需要唯一的服务实例及导出字段，得到 %v", where, v)
			}
			fields[v.Field] = true
			consumed[v.Instance] = true
		}
		for _, v := range pkg.Remotes {
			if v.Type == "StreamingServiceV2" {
				return fmt.Errorf("流式传输必须使用契约生成的流客户端，不可装作普通 RPC")
			}
			if !v.valid() || !ident.MatchString(v.Config) || remote[v.Instance] || provided[v.Instance] || p.Kind == "domain" && !consumed[v.Instance] {
				return fmt.Errorf("%s remotes 实例无效、未消费或重复 %v", pkg.Path, v)
			}
			remote[v.Instance] = true
		}
	}
	return nil
}

func (i Instance) valid() bool {
	return (i.Type == "Service" || i.Type == "ServiceV2" || i.Type == "StreamingServiceV2") && (i.Name == "" || binding.MatchString(i.Name))
}

func (p Project) AllowsModule(path string, contract bool) bool {
	if path == Framework || path == Framework+"/lint" || path == Framework+"/cache/redis" && !contract {
		return true
	}
	if contract && (path == p.Module || path == p.Module+"/contract") {
		return false
	}
	if path == p.Contracts && path != "" {
		return true
	}
	if path == p.Module+"/contract" && !contract {
		return true
	}
	for _, pkg := range p.Packages {
		if path == p.ContractModule(pkg.Path) {
			return true
		}
	}
	if !contract {
		for _, m := range p.Modules {
			if m.Path == path {
				return true
			}
		}
	}
	if p.isDomain(path) || p.ContractModule(path) != "" {
		return false
	}
	return slices.Contains(p.AllowRequires, path) || slices.Contains(p.Libraries, path)
}

// InNodeModules recognizes a dependency directory as a complete path component.
// A case-only change must not let Go resolve a package through a frontend link.
func InNodeModules(name string) bool {
	for part := range strings.SplitSeq(name, "/") {
		if strings.EqualFold(part, "node_modules") {
			return true
		}
	}
	return false
}

// AllowsImport checks project-level imports only. Source-layer restrictions
// (including contract isolation) are applied separately by archcheck.
// A go.mod exception never grants permission to import a package.
func (p Project) AllowsImport(path string) bool {
	if p.Kind == "system" && Under(path, p.Module) && InNodeModules(strings.TrimPrefix(path, p.Module+"/")) {
		return false
	}
	if Under(path, Framework) || Under(path, p.Module) {
		return true
	}
	if p.ContractModule(path) != "" {
		for _, pkg := range p.Packages {
			if pkg.Path == path {
				return true
			}
		}
		return false
	}
	for _, m := range p.Modules {
		if m.Path == path || slices.Contains(m.Builtins, strings.TrimPrefix(path, m.Path+"/builtin/")) && strings.HasPrefix(path, m.Path+"/builtin/") {
			return true
		}
	}
	return !p.Managed(path) || slices.Contains(p.Libraries, path)
}

// LintAllow uses depguard's exact match suffix for external packages.
func (p Project) LintAllow() []string {
	list := []string{Framework + "$", Framework + "/", p.Module + "$", p.Module + "/"}
	// depguard only tests the closest predecessor in its sorted prefix
	// list. An exact local contract would hide the module prefix for
	// subsequent imports, such as internal/. Keep each subtree disjoint.
	exact := func(path string) {
		if !Under(path, p.Module) && !Under(path, Framework) {
			list = append(list, path+"$")
		}
	}
	for _, pkg := range p.Packages {
		exact(pkg.Path)
	}
	for _, m := range p.Modules {
		exact(m.Path)
		for _, name := range m.Builtins {
			exact(m.Path + "/builtin/" + name)
		}
	}
	for _, lib := range p.Libraries {
		exact(lib)
	}
	slices.Sort(list)
	return list
}

func validateExposure(exposures map[string]HTTPExposure) error {
	for name, b := range exposures {
		if !regexp.MustCompile(`^[a-z][a-z0-9]*[.][A-Z][a-zA-Z0-9]*$`).MatchString(name) {
			return fmt.Errorf("exposure 需要 module.Operation")
		}
		requiresProvider := b.Audience == "api" || b.Audience == "user" && b.Policy != ""
		if requiresProvider != (b.Provider != "") || b.Provider != "" && (b.Provider == "all" || !regexp.MustCompile(`^[a-z][a-z0-9_-]*$`).MatchString(b.Provider)) {
			return fmt.Errorf("exposure %s 签名 API 和带会话策略的用户操作必须指定有效 provider，其他操作不允许指定", name)
		}
		switch b.Audience {
		case "user":
			if b.Scheme != "" || strings.TrimSpace(b.Policy) != b.Policy {
				return fmt.Errorf("exposure %s 用户策略只接受有效 policy 名称", name)
			}
		case "service", "public":
			if b.Scheme != "" || b.Policy != "" {
				return fmt.Errorf("exposure %s service 和 public 不接受认证策略", name)
			}
		case "api":
			if strings.TrimSpace(b.Scheme) == "" || strings.TrimSpace(b.Scheme) != b.Scheme || strings.TrimSpace(b.Policy) == "" || strings.TrimSpace(b.Policy) != b.Policy {
				return fmt.Errorf("exposure %s 需要有效的 provider、scheme 和 policy", name)
			}
		default:
			return fmt.Errorf("exposure %s 缺少有效 audience", name)
		}
	}
	return nil
}

// BuiltinWiring matches only builtin/name/*.go importing internal/module/name.
func (p Project) BuiltinWiring(rel, imp string) bool {
	dir := path.Dir(rel)
	return p.BuiltinPackages && strings.HasPrefix(dir, "builtin/") && strings.Count(dir, "/") == 1 && imp == p.Module+"/internal/module/"+path.Base(dir)
}
