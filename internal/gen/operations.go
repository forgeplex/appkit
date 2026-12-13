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

type Operation struct {
	Validate   string `yaml:"validate,omitempty"`
	checked    string
	Rules      map[string]wire.Rule `yaml:"rules,omitempty"`
	Name       string               `yaml:"name"`
	Method     string               `yaml:"method"`
	Path       string               `yaml:"path"`
	Input      map[string]string    `yaml:"input"`
	Output     []string             `yaml:"output"`
	Permission string               `yaml:"permission"`
	Public     bool                 `yaml:"public"`
	Challenge  bool                 `yaml:"challenge"`
	Success    int                  `yaml:"success"`
	Kind       string               `yaml:"kind"`
	Inbox      string               `yaml:"inbox"`
}

var (
	opName    = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	resource  = regexp.MustCompile(`^v[1-9][0-9]*/[a-z][a-z0-9_-]*(/\{id\})?$`)
	fieldName = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z][a-z0-9]*)*$`)
	topicName = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+\.v[1-9][0-9]*$`)
)

func OperationField(field string) string  { return camel(field) }
func ValidOperationName(name string) bool { return opName.MatchString(name) }

func (o Operation) Predicate() string { return o.checked }

func (o Operation) RuleLiteral(field string) string {
	return o.scalar(field).literal()
}

func (o Operation) scalar(name string) fieldDef {
	rule := o.Rules[name]
	return fieldDef{Name: name, Type: "string", Required: true, rule: &rule}
}

func (f fieldDef) literal() string {
	if f.rule == nil {
		return "wire.Rule{}"
	}
	return ruleSource(*f.rule)
}

func (o Operation) Write() bool { return o.Kind == "command" }
func (o Operation) Idempotency() string {
	if o.Write() {
		return "required"
	}
	return "none"
}
func (o Operation) Pattern() string { return o.Method + " " + o.Path }
func (o Operation) Command() string { return strings.ToLower(o.Name[:1]) + o.Name[1:] }

// ParseOperations validates the same contract as the standalone SDK generator
// and then enforces the actual application capabilities.
func ParseOperations(p *manifest.Project, data []byte) ([]Operation, []Protocol, map[string][]byte, error) {
	doc, err := parseContractSource("contract/contract.yaml", data)
	if err != nil {
		return nil, nil, nil, err
	}
	if doc.Operations == nil {
		return nil, nil, nil, fmt.Errorf("需要 operations 列表")
	}
	if doc.System != "" && doc.System != p.Domain {
		return nil, nil, nil, fmt.Errorf("契约归属与项目不一致")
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
		owner, _, _ := strings.Cut(strings.TrimPrefix(api.Operations[0].Path, "/"), "/")
		api.System = owner
	}

	names, routes, topics, permissions := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, o := range api.Operations {
		name := strings.ToLower(o.Name)
		if !opName.MatchString(o.Name) || !token.IsIdentifier(o.Command()) || name == "ping" || names[name] || routes[o.Pattern()] {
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
		api.Operations[i].checked = checked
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
		slices.Sort(o.Output)
	}
	for _, o := range api.Operations {
		if o.Write() && names["authorize"+strings.ToLower(o.Name)] {
			return fmt.Errorf("操作名与 %s 的授权方法冲突", o.Name)
		}
	}
	slices.SortFunc(api.Operations, func(a, b Operation) int { return cmp.Compare(a.Name, b.Name) })
	if err := checkProtocols(api.Protocols, api.Operations); err != nil {
		return err
	}
	for _, o := range api.Operations {
		m := methodDef{predicate: o.checked, Name: o.Name, Path: "/rpc/" + api.System + "/" + o.Name, Doc: o.Name + " " + o.Kind}
		for _, name := range slices.Sorted(maps.Keys(o.Input)) {
			m.Request = append(m.Request, o.scalar(name))
		}
		for _, name := range o.Output {
			m.Response = append(m.Response, o.scalar(name))
		}
		api.Methods = append(api.Methods, m)
	}
	return nil
}

func (o Operation) SensitiveInput() bool {
	for _, rule := range o.Rules {
		if rule.Sensitive {
			return true
		}
	}
	return false
}

func (o Operation) validate(owner string) error {
	for _, field := range slices.Sorted(maps.Keys(o.Rules)) {
		if _, ok := o.Input[field]; !ok && !slices.Contains(o.Output, field) {
			return fmt.Errorf("未声明的规则字段 %q", field)
		}
		rule := o.Rules[field]
		if rule.Sensitive {
			if !strings.HasPrefix(o.Input[field], "body.") || slices.Contains(o.Output, field) || rule.Enum != nil {
				return fmt.Errorf("%s: 敏感字段只可来自正文，不可枚举或投影", field)
			}
		}
		if other := rule.DistinctFrom; other != "" {
			if o.Complex(other) || other == field || o.Input[field] == "" || o.Input[other] == "" || slices.Contains(o.Output, field) {
				return fmt.Errorf("%s: distinct_from 需要另一个输入字段且不可用于输出", field)
			}
		}
		if err := o.Rules[field].Check(); err != nil {
			return fmt.Errorf("%s: %w", field, err)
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
	path, ok := strings.CutPrefix(o.Path, "/"+owner+"/")
	if !ok || !resource.MatchString(path) {
		return fmt.Errorf("path 需要 /%s/v<major>/<resource>，可追加 /{id}", owner)
	}
	action, own := strings.CutPrefix(o.Permission, owner+":")
	if o.Public && (o.Permission != "" || o.Challenge) || !o.Public && (!own || !fieldName.MatchString(action)) {
		return fmt.Errorf("显式选择本域 permission 或 public，并仅在权限码上使用 challenge")
	}
	switch o.Method {
	case "GET":
		if o.Success != 200 || o.Kind != "query" || o.Inbox != "" {
			return fmt.Errorf("GET 需要 kind query 和 success 200，不能声明 inbox")
		}
	case "POST":
		if o.Public || o.Success != 200 && o.Success != 201 || o.Kind != "command" {
			return fmt.Errorf("POST 需要 kind command、permission 和 success 200/201")
		}
		if o.Inbox != "" && !topicName.MatchString(o.Inbox) {
			return fmt.Errorf("inbox 需要有版本的 topic")
		}
	default:
		return fmt.Errorf("仅支持 GET 和 POST")
	}
	if o.Input == nil || len(o.Output) == 0 {
		return fmt.Errorf("必须声明 input 和非空 output")
	}
	keys, sources := map[string]bool{}, map[string]bool{}
	sensitive := o.SensitiveInput()
	for field, src := range o.Input {
		if sensitive && (OperationField(field) == "String" || OperationField(field) == "GoString" || OperationField(field) == "LogValue") {
			return fmt.Errorf("字段 %q 与脱敏方法冲突", field)
		}
		loc, key, _ := strings.Cut(src, ".")
		if !fieldName.MatchString(field) || keys[OperationField(field)] || !fieldName.MatchString(key) || sources[src] {
			return fmt.Errorf("无效或重复的输入映射 %q → %q", field, src)
		}
		if !(loc == "query" || src == "path.id" || o.Write() && loc == "body") {
			return fmt.Errorf("输入来源 %q 不可用", src)
		}
		keys[OperationField(field)], sources[src] = true, true
	}
	if strings.HasSuffix(path, "/{id}") != sources["path.id"] {
		return fmt.Errorf("路径参数 {id} 必须与 path.id 一一对应")
	}
	keys = map[string]bool{}
	for _, field := range o.Output {
		if !fieldName.MatchString(field) || keys[OperationField(field)] {
			return fmt.Errorf("无效或重复的输出字段 %q", field)
		}
		keys[OperationField(field)] = true
	}
	return nil
}
