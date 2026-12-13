package assembly

import (
	"cmp"
	"fmt"
	"go/token"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

const retiredAPIFile = "api/http.yaml"
const APIFile = "contract/contract.yaml"

type operation struct {
	Name       string            `yaml:"name"`
	Method     string            `yaml:"method"`
	Path       string            `yaml:"path"`
	Input      map[string]string `yaml:"input"`
	Output     []string          `yaml:"output"`
	Permission string            `yaml:"permission"`
	Public     bool              `yaml:"public"`
	Challenge  bool              `yaml:"challenge"`
	Success    int               `yaml:"success"`
	Kind       string            `yaml:"kind"`
	Inbox      string            `yaml:"inbox"`
}

var (
	opName    = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)
	resource  = regexp.MustCompile(`^v[1-9][0-9]*/[a-z][a-z0-9_-]*(/\{id\})?$`)
	fieldName = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z][a-z0-9]*)*$`)
	topicName = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+\.v[1-9][0-9]*$`)
)

func exported(field string) string {
	var b strings.Builder
	for _, word := range strings.Split(field, "_") {
		switch word {
		case "id", "url", "http", "api", "uuid":
			b.WriteString(strings.ToUpper(word))
		default:
			b.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return b.String()
}

func (o operation) Write() bool { return o.Kind == "command" }
func (o operation) Idempotency() string {
	if o.Write() {
		return "required"
	}
	return "none"
}
func (o operation) Pattern() string { return o.Method + " " + o.Path }
func (o operation) Command() string { return strings.ToLower(o.Name[:1]) + o.Name[1:] }

type apiDescription struct {
	Version    int         `yaml:"version"`
	Operations []operation `yaml:"operations"`
	Protocols  []protocol  `yaml:"protocols"`
}

func parseAPI(p *manifest.Project, data []byte) (*apiDescription, error) {
	var api apiDescription
	if err := manifest.Strict(data, &api); err != nil {
		return nil, err
	}
	if api.Version != 1 || api.Operations == nil {
		return nil, fmt.Errorf("需要 version 1 和 operations 列表")
	}
	names, routes, topics, permissions := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, o := range api.Operations {
		name := strings.ToLower(o.Name)
		if !opName.MatchString(o.Name) || !token.IsIdentifier(o.Command()) || name == "ping" || names[name] || routes[o.Pattern()] {
			return nil, fmt.Errorf("无效或重复的操作/路由 %q %q", o.Name, o.Pattern())
		}
		names[name] = true
		routes[o.Pattern()] = true
		if err := o.validate(p); err != nil {
			return nil, fmt.Errorf("%s: %w", o.Name, err)
		}
		if o.Inbox != "" {
			if topics[o.Inbox] {
				return nil, fmt.Errorf("重复的 inbox topic %q", o.Inbox)
			}
			topics[o.Inbox] = true
		}
		if mode, ok := permissions[o.Permission]; ok && mode != o.Challenge {
			return nil, fmt.Errorf("权限 %q 的 challenge 声明不一致", o.Permission)
		}
		permissions[o.Permission] = o.Challenge
		slices.Sort(o.Output)
	}
	for _, o := range api.Operations {
		if o.Write() && names["authorize"+strings.ToLower(o.Name)] {
			return nil, fmt.Errorf("操作名与 %s 的授权方法冲突", o.Name)
		}
	}
	slices.SortFunc(api.Operations, func(a, b operation) int { return cmp.Compare(a.Name, b.Name) })
	if err := checkProtocols(p, api.Protocols, api.Operations); err != nil {
		return nil, err
	}
	return &api, nil
}

func (o operation) validate(p *manifest.Project) error {
	path, ok := strings.CutPrefix(o.Path, "/"+p.Domain+"/")
	if !ok || !resource.MatchString(path) {
		return fmt.Errorf("path 需要 /%s/v<major>/<resource>，可追加 /{id}", p.Domain)
	}
	action, own := strings.CutPrefix(o.Permission, p.Domain+":")
	if o.Public && (o.Permission != "" || o.Challenge) || !o.Public && (!own || !fieldName.MatchString(action)) {
		return fmt.Errorf("显式选择本域 permission 或 public，并仅在权限码上使用 challenge")
	}
	switch o.Method {
	case "GET":
		if o.Success != 200 || o.Kind != "query" || o.Inbox != "" {
			return fmt.Errorf("GET 需要 kind query 和 success 200，不能声明 inbox")
		}
	case "POST":
		if !p.Postgres || o.Public || o.Success != 200 && o.Success != 201 || o.Kind != "command" {
			return fmt.Errorf("POST 需要 kind command、postgres、permission 和 success 200/201")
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
	for field, src := range o.Input {
		loc, key, _ := strings.Cut(src, ".")
		if !fieldName.MatchString(field) || keys[exported(field)] || !fieldName.MatchString(key) || sources[src] {
			return fmt.Errorf("无效或重复的输入映射 %q → %q", field, src)
		}
		if !(loc == "query" || src == "path.id" || o.Write() && loc == "body") {
			return fmt.Errorf("输入来源 %q 不可用", src)
		}
		keys[exported(field)], sources[src] = true, true
	}
	if strings.HasSuffix(path, "/{id}") != sources["path.id"] {
		return fmt.Errorf("路径参数 {id} 必须与 path.id 一一对应")
	}
	keys = map[string]bool{}
	for _, field := range o.Output {
		if !fieldName.MatchString(field) || keys[exported(field)] {
			return fmt.Errorf("无效或重复的输出字段 %q", field)
		}
		keys[exported(field)] = true
	}
	return nil
}
