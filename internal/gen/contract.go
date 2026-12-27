package gen

import (
	"bytes"
	"context"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
	yaml "go.yaml.in/yaml/v3"
)

const (
	contractModeFull      = "full"
	contractModeInProcess = "inprocess"
)

// contractDoc 是 contract.yaml 的顶层 schema——契约包的事实源：
// 接口、DTO、wrapper、client、openapi 导出全部由它派生（DESIGN §3）。
// Mode 为 "full"（默认）时生成含 HTTP client/server/openapi 的全套契约文件；
// 为 "inprocess" 时仅生成 service.gen.go 与 wrap.gen.go，供纯进程内集成。
type contractDoc struct {
	localService bool
	labels       map[string]string
	Operations   []Operation `yaml:"operations,omitempty"`
	Protocols    []Protocol  `yaml:"protocols,omitempty"`

	Version int         `yaml:"version"`
	Mode    string      `yaml:"mode"`
	Package string      `yaml:"package"`
	System  string      `yaml:"system"`
	Types   []typeDef   `yaml:"types"`
	Errors  []codeDef   `yaml:"errors"`
	Events  []eventDef  `yaml:"events"`
	Methods []methodDef `yaml:"methods"`
}

// typeDef 是命名 DTO。普通契约嵌套封顶一层，V2 单次能力在 prepareInvocations 校验。
type typeDef struct {
	Alias  string     `yaml:"alias,omitempty"`
	Name   string     `yaml:"name"`
	Doc    string     `yaml:"doc"`
	Fields []fieldDef `yaml:"fields"`
	line   int
}

func (t *typeDef) UnmarshalYAML(n *yaml.Node) error {
	type plain typeDef
	if err := n.Decode((*plain)(t)); err != nil {
		return err
	}
	t.line = n.Line
	return nil
}

// methodDef 是一条契约方法。request/response 为字段列表：空 request 表示
// 无请求 DTO，空 response 表示仅 error 返回——与 wrap.go 的 shapeDoc 同构。
type methodDef struct {
	Permission  string `yaml:"permission,omitempty"`
	InternalRPC string `yaml:"internalRPC"`
	predicate   string
	Name        string     `yaml:"name"`
	Path        string     `yaml:"path"`
	Doc         string     `yaml:"doc"`
	Idempotent  bool       `yaml:"idempotent"`
	Request     []fieldDef `yaml:"request"`
	Response    []fieldDef `yaml:"response"`
	line        int
}

func (m *methodDef) UnmarshalYAML(n *yaml.Node) error {
	if err := checkMappingKeys("contract", *n, "method", "name", "doc", "path", "internalRPC", "permission", "idempotent", "request", "response"); err != nil {
		return err
	}
	type plain methodDef
	if err := n.Decode((*plain)(m)); err != nil {
		return err
	}
	if m.Permission == "" {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "permission" {
				return fmt.Errorf("line %d: permission must not be empty", n.Line)
			}
		}
	}
	m.line = n.Line
	return nil
}

// rePath 约束契约路径：绝对路径、段内只允许安全字符。
var rePath = regexp.MustCompile(`^/[a-zA-Z0-9/_-]*[a-zA-Z0-9_-]$`)

// Contract 读取契约 yaml，在 outDir 生成契约包的全套文件：
//
//	service.gen.go  Service 接口 + 传值 DTO（本文件渲染）
//	wrap.gen.go     进程内 wrapper（复用 Wrap 的接口校验与渲染链路）
//	client.gen.go   远程 client：同一接口，contract.Call + 幂等有界重试
//	server.gen.go   HTTP 暴露：与 client 互为镜像的编解码
//	openapi.yaml    派生导出（文档 / oasdiff 门禁；非事实源）
//
// 方法 HTTP 形态唯一：POST + JSON body，错误一律 problem+json——
// 契约调用是 RPC 语义，client/server 两侧的编解码因此只有一份约定。
func Contract(inPath, outDir string) error {
	if inPath == "" || outDir == "" {
		return fmt.Errorf("gen contract 需要 -in <contract.yaml> 与 -dir <pkgdir>")
	}
	files, err := RenderContract(inPath)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录: %w", err)
	}
	plan, err := PlanContractOutputs(outDir, ".", "", workspace.File{}, files)
	if err != nil {
		return err
	}
	_, err = workspace.Apply(context.Background(), outDir, plan)
	return err
}

// contractFilenames gives both generation and drift diagnostics a stable order.
var contractFilenames = []string{
	"client.gen.go", "openapi.yaml", "server.gen.go", "service.gen.go", "wrap.gen.go",
}

// contractV2Filenames use distinct names so a V2 schema can be generated next
// to an existing V1 package without replacing its stable Unary artifacts.
var contractV2Filenames = []string{
	"client_v2.gen.go", "openapi_v2.yaml", "server_v2.gen.go", "service_v2.gen.go",
}

func contractOutputFilenames(files map[string][]byte) []string {
	return slices.Sorted(maps.Keys(files))
}

// RenderContract reads and validates contract.yaml, returning every generated
// filename and its exact contents. It performs no writes and does not inspect an
// output directory. Callers can use the same rendering for generation, checking,
// or a reviewable workspace plan. Returned buffers belong to the caller.
func RenderContract(inPath string) (map[string][]byte, error) {
	if inPath == "" {
		return nil, fmt.Errorf("gen contract 需要 -in <contract.yaml>")
	}
	data, err := os.ReadFile(inPath)
	if err != nil {
		return nil, fmt.Errorf("读取输入: %w", err)
	}
	return RenderContractSource(inPath, data)
}

// RenderContractSource renders exactly the supplied contract bytes without
// reading or writing files. sourceName is used only for validation diagnostics;
// it need not name an existing file. This lets a workspace plan render the same
// input snapshot whose digest it records, without reopening a mutable path.
func RenderContractSource(sourceName string, data []byte) (map[string][]byte, error) {
	return renderPackageSource(sourceName, data, "", nil)
}

// PublishedPackage describes both artifacts and the explicitly opted-in
// internal methods from a single decoded package declaration.
type PublishedPackage struct {
	invocations *contractDocV2
	Events      []EventDeclaration
	Errors      []ErrorDeclaration
	// InvocationLimits carries the validated caps of service-only, non-retrying unary methods.
	InvocationLimits map[string]int
	Version          int
	Files            map[string][]byte
	Internal         []Binding
}

// RenderPublishedPackage renders a domain's named RPC, stream or value package.
// Only the root application declaration may define ordinary operations.
func RenderPublishedPackage(sourceName string, data []byte, pkg string) (*PublishedPackage, error) {
	if !rePackage.MatchString(pkg) {
		return nil, fmt.Errorf("%s: 非法契约包名 %q", sourceName, pkg)
	}
	var result PublishedPackage
	files, err := renderPackageSource(sourceName, data, pkg, &result)
	if err != nil {
		return nil, err
	}
	result.Files = files
	return &result, nil
}

func (p *PublishedPackage) addInternal(path, access, permission string) {
	if p != nil && access != "" {
		p.Internal = append(p.Internal, Binding{Pattern: "POST " + path, Internal: true, RPCPermission: permission, TenantRPC: access == "tenant"})
	}
}

func validateRPC(at, name, access, system, permission, kind string) error {
	local := kind == contractModeInProcess
	if permission != "" {
		owner, action, ok := strings.Cut(permission, ":")
		if !ok || system == "" || owner != system || !fieldName.MatchString(action) {
			return fmt.Errorf("%s: %s 的 permission 必须属于本域", at, name)
		}
		if !local && access != "tenant" {
			return fmt.Errorf("%s: %s 的 permission 要求 internalRPC: tenant", at, name)
		}
	}
	if access == "" {
		return nil
	}
	if kind != "unary" {
		return fmt.Errorf("%s: %s 只允许完整单次调用方法声明 internalRPC", at, name)
	}
	if access != "service" && access != "tenant" {
		return fmt.Errorf("%s: %s 的 internalRPC 只允许 service 或 tenant", at, name)
	}
	return nil
}

func renderPackageSource(sourceName string, data []byte, pkg string, published *PublishedPackage) (map[string][]byte, error) {
	if isContractDSL(sourceName, data) {
		version, v1doc, v2doc, err := parseContractDSL(sourceName, data)
		if err != nil {
			return nil, err
		}
		if published != nil {
			published.Version = version
		}
		if version == 2 {
			return renderPublishedV2(sourceName, v2doc, pkg, published)
		}
		return renderPublishedV1(sourceName, v1doc, pkg, published)
	}
	version, err := contractSourceVersion(sourceName, data)
	if err != nil {
		return nil, err
	}
	if published != nil {
		published.Version = version
	}
	if version == 2 {
		doc, err := parseContractV2Source(sourceName, data)
		if err != nil {
			return nil, err
		}
		return renderPublishedV2(sourceName, doc, pkg, published)
	}
	if version != 1 {
		return nil, fmt.Errorf("%s: 不支持的 version %d（当前支持 1、2）", sourceName, version)
	}
	doc, err := parseContractSource(sourceName, data)
	if err != nil {
		return nil, err
	}
	return renderPublishedV1(sourceName, doc, pkg, published)
}

func renderPublishedV2(sourceName string, doc *contractDocV2, pkg string, published *PublishedPackage) (map[string][]byte, error) {
	if pkg != "" && doc.Package != pkg {
		return nil, fmt.Errorf("%s: package 必须与目录 %s 一致", sourceName, pkg)
	}
	for _, method := range doc.Methods {
		if published != nil && method.InvokeMiB > 0 {
			published.invocations = doc
			if published.InvocationLimits == nil {
				published.InvocationLimits = map[string]int{}
			}
			published.InvocationLimits[method.Name] = method.InvokeMiB
		}
		published.addInternal(method.Path, method.InternalRPC, method.Permission)
	}
	files := renderContractV2(doc)
	for _, name := range contractV2Filenames {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		formatted, err := format.Source(files[name])
		if err != nil {
			return nil, fmt.Errorf("格式化生成代码失败（生成器 bug，目标 %s）: %w", name, err)
		}
		files[name] = formatted
	}
	if len(doc.Events) > 0 {
		if published != nil {
			published.Events = eventDeclarations(doc.Package, sourceName, 2, doc.Events, doc.Types)
		}
		var err error
		files[v2EventsFile], err = doc.renderEvents(sourceName)
		if err != nil {
			return nil, err
		}
		if err := checkPackageNames(sourceName, files); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func renderPublishedV1(sourceName string, doc *contractDoc, pkg string, published *PublishedPackage) (map[string][]byte, error) {
	if pkg != "" {
		if doc.Package != pkg {
			return nil, fmt.Errorf("%s: package 必须与目录 %s 一致", sourceName, pkg)
		}
		if doc.Operations != nil || doc.Protocols != nil {
			return nil, fmt.Errorf("%s: 普通操作和协议只能声明在 contract/contract.yaml", sourceName)
		}
	}
	if published != nil {
		published.Events = eventDeclarations(doc.Package, sourceName, 1, doc.Events, doc.Types)
		published.Errors = doc.errorDeclarations()
	}
	for _, method := range doc.Methods {
		published.addInternal(method.Path, method.InternalRPC, method.Permission)
	}
	return renderResolvedContract(sourceName, doc)
}

func renderResolvedContract(sourceName string, doc *contractDoc) (map[string][]byte, error) {
	files, err := renderContractAPI(doc)
	if err != nil {
		return nil, err
	}
	if len(doc.Errors) > 0 {
		codes, err := validateCodes(sourceName, codesDoc{Version: doc.Version, Package: doc.Package, Codes: doc.Errors})
		if err != nil {
			return nil, err
		}
		files["contract_errors.gen.go"], err = formatGo(sourceName, renderCodes(codes))
		if err != nil {
			return nil, err
		}
	}
	if len(doc.Events) > 0 {
		named := map[string]bool{}
		for _, t := range doc.Types {
			named[t.Name] = true
		}
		events, err := validateEvents(sourceName, eventsDoc{Version: doc.Version, Package: doc.Package, Events: doc.Events, named: named})
		if err != nil {
			return nil, err
		}
		files["contract_events.gen.go"], err = formatGo(sourceName, renderEvents(events))
		if err != nil {
			return nil, err
		}
	}
	if len(doc.Errors)+len(doc.Events) > 0 {
		if err := checkPackageNames(sourceName, files); err != nil {
			return nil, err
		}
	}
	if doc.Operations != nil {
		for name, data := range files {
			files[name] = stampSDK(name, data)
		}
	}
	return files, nil
}

func checkPackageNames(sourceName string, files map[string][]byte) error {
	names := map[string]string{}
	for _, name := range contractOutputFilenames(files) {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), name, files[name], 0)
		if err != nil {
			return err
		}
		for _, id := range slices.Sorted(maps.Keys(f.Scope.Objects)) {
			if prev, ok := names[id]; ok {
				return fmt.Errorf("%s: %s 和 %s 重复定义 %s", sourceName, prev, name, id)
			}
			names[id] = name
		}
	}
	return nil
}

func renderContractAPI(doc *contractDoc) (map[string][]byte, error) {
	if len(doc.Methods)+len(doc.Types) == 0 {
		return map[string][]byte{}, nil
	}
	if len(doc.Methods) == 0 {
		var b bytes.Buffer
		b.WriteString(header)
		fmt.Fprintf(&b, "package %s\n\n", doc.Package)
		if doc.usesTime() {
			b.WriteString("import \"time\"\n")
		}
		if doc.usesRefs() {
			b.WriteString("import \"github.com/forgeplex/appkit/refs\"\n")
		}
		for _, t := range doc.Types {
			renderStruct(&b, t.Name, t.Doc, t.Fields, nil, false)
		}
		formatted, err := format.Source(b.Bytes())
		if err != nil {
			return nil, fmt.Errorf("types.gen.go: %w", err)
		}
		return map[string][]byte{"types.gen.go": formatted}, nil
	}
	service := renderService(doc)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "service.gen.go", service, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("解析生成的 service.gen.go 失败: %w", err)
	}
	decl, err := findInterfaceDecl(fset, file, "Service")
	if err != nil {
		return nil, err
	}
	if decl == nil {
		return nil, fmt.Errorf("生成的 service.gen.go 缺少 Service 接口")
	}
	methods, err := checkMethods(fset, "Service", decl)
	if err != nil {
		return nil, err
	}
	for i, m := range methods {
		if m.name != doc.Methods[i].Name {
			return nil, fmt.Errorf("契约方法顺序与声明不符")
		}
		methods[i].permission = doc.Methods[i].Permission
	}
	imports, err := collectImports(fset, file, "Service", methods)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{
		"service.gen.go": service,
		"wrap.gen.go":    renderWrap(doc.Package, "Service", doc.System, methods, imports, doc.Operations != nil),
	}
	if doc.Mode != contractModeInProcess {
		files["client.gen.go"] = renderClient(doc)
		files["server.gen.go"] = renderServer(doc)
		files["openapi.yaml"] = renderOpenAPI(doc)
	}
	for _, name := range contractOutputFilenames(files) {
		if !strings.HasSuffix(name, ".go") {
			continue
		}
		formatted, err := format.Source(files[name])
		if err != nil {
			return nil, fmt.Errorf("格式化生成代码失败（生成器 bug，目标 %s）: %w", name, err)
		}
		files[name] = formatted
	}
	return files, nil
}

func contractSourceVersion(sourceName string, data []byte) (int, error) {
	if isContractDSL(sourceName, data) {
		version, _, _, err := parseContractDSL(sourceName, data)
		return version, err
	}
	var header struct {
		Version int `yaml:"version"`
	}
	if err := yaml.Unmarshal(data, &header); err != nil {
		return 0, fmt.Errorf("%s: 解析 yaml: %w", sourceName, err)
	}
	return header.Version, nil
}

func parseContractSource(inPath string, data []byte) (*contractDoc, error) {
	if isContractDSL(inPath, data) {
		version, doc, _, err := parseContractDSL(inPath, data)
		if err != nil {
			return nil, err
		}
		if version != 1 {
			return nil, fmt.Errorf("%s: 不支持的 version %d（当前仅支持 1）", inPath, version)
		}
		return doc, nil
	}
	if err := rejectV2MethodKeys(inPath, data); err != nil {
		return nil, err
	}
	var doc contractDoc
	if err := manifest.Strict(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: 解析 yaml: %w", inPath, err)
	}
	for i := range doc.Errors {
		doc.Errors[i].file = inPath
	}
	return resolveDocument(inPath, doc)
}

func resolveDocument(inPath string, doc contractDoc) (*contractDoc, error) {
	if doc.Version != 1 {
		return nil, fmt.Errorf("%s: 不支持的 version %d（当前仅支持 1）", inPath, doc.Version)
	}
	if doc.Operations != nil {
		if err := prepareOperations(&doc); err != nil {
			return nil, err
		}
	} else if doc.Protocols != nil {
		return nil, fmt.Errorf("protocols 需要 operations")
	}
	switch doc.Mode {
	case "", contractModeFull, contractModeInProcess:
	default:
		return nil, fmt.Errorf("%s: mode %q 非法（只允许 full 或 inprocess）", inPath, doc.Mode)
	}
	if !rePackage.MatchString(doc.Package) {
		return nil, fmt.Errorf("%s: package %q 非法（须匹配 ^[a-z][a-z0-9]*$）", inPath, doc.Package)
	}
	if (len(doc.Methods) > 0 || doc.System != "") && !rePackage.MatchString(doc.System) {
		return nil, fmt.Errorf("%s: system %q 非法（须匹配 ^[a-z][a-z0-9]*$，span 命名与错误归属用它）", inPath, doc.System)
	}
	if len(doc.Methods) == 0 && doc.Mode != "" {
		return nil, fmt.Errorf("%s: 纯类型包不允许指定服务 mode", inPath)
	}
	if doc.Operations == nil && len(doc.Methods)+len(doc.Types)+len(doc.Errors)+len(doc.Events) == 0 {
		return nil, fmt.Errorf("%s: methods 为空，没有可生成的内容", inPath)
	}

	named, err := checkTypes(inPath, &doc)
	if err != nil {
		return nil, err
	}
	if err := checkMethodsDoc(inPath, &doc, named); err != nil {
		return nil, err
	}
	return &doc, nil
}

func rejectV2MethodKeys(sourceName string, data []byte) error {
	var root yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("%s: 解析 yaml: %w", sourceName, err)
	}
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		root = *root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "methods" || root.Content[i+1].Kind != yaml.SequenceNode {
			continue
		}
		for _, method := range root.Content[i+1].Content {
			if method.Kind != yaml.MappingNode {
				continue
			}
			for j := 0; j+1 < len(method.Content); j += 2 {
				key := method.Content[j]
				switch key.Value {
				case "kind", "cursor_field", "terminal_event":
					return fmt.Errorf("%s:%d: V1 Unary contract does not accept V2 method field %q; use version: 2", sourceName, key.Line, key.Value)
				}
			}
		}
	}
	return nil
}

// checkTypes 校验 types 段并返回命名 DTO 集合（含各方法自动生成的
// Request/Reply 名——types 不得与它们撞名）。
func checkTypes(inPath string, doc *contractDoc) (map[string]bool, error) {
	// An event-only value may omit an empty field. RPC DTOs must retain
	// the same presence rules even when also referenced by an event.
	eventOnly := map[string]bool{}
	for _, ev := range doc.Events {
		for _, f := range ev.Fields {
			if name, ok := strings.CutPrefix(f.Type, "[]"); ok {
				eventOnly[name] = true
			}
		}
	}
	for _, m := range doc.Methods {
		for _, fields := range [][]fieldDef{m.Request, m.Response} {
			for _, f := range fields {
				delete(eventOnly, strings.TrimLeft(f.Type, "[]"))
			}
		}
	}
	named := map[string]bool{}
	for i := range doc.Types {
		t := &doc.Types[i]
		at := fmt.Sprintf("%s:%d", inPath, t.line)
		if t.Alias != "" {
			return nil, fmt.Errorf("%s: aliases require an invocation response", at)
		}
		if !reEventName.MatchString(t.Name) {
			return nil, fmt.Errorf("%s: 类型名 %q 非法（须为导出 CamelCase，匹配 ^[A-Z][A-Za-z0-9]*$）", at, t.Name)
		}
		if named[t.Name] {
			return nil, fmt.Errorf("%s: 类型名 %q 重复", at, t.Name)
		}
		named[t.Name] = true
		if len(t.Fields) == 0 {
			return nil, fmt.Errorf("%s: 类型 %s 没有字段（空 struct 不是契约）", at, t.Name)
		}
		// named=nil：命名 DTO 的字段不得再引用命名 DTO，嵌套封顶一层。
		if err := checkDTOFields(inPath, "类型 "+t.Name, t.Fields, nil, eventOnly[t.Name], false); err != nil {
			return nil, err
		}
	}
	return named, nil
}

func checkMethodsDoc(inPath string, doc *contractDoc, named map[string]bool) error {
	seenName := map[string]int{}
	seenPath := map[string]int{}
	for i := range doc.Methods {
		m := &doc.Methods[i]
		at := fmt.Sprintf("%s:%d", inPath, m.line)
		if !reEventName.MatchString(m.Name) {
			return fmt.Errorf("%s: 方法名 %q 非法（须为导出 CamelCase，匹配 ^[A-Z][A-Za-z0-9]*$）", at, m.Name)
		}
		if prev, dup := seenName[m.Name]; dup {
			return fmt.Errorf("%s: 方法名 %q 与 %s:%d 重复", at, m.Name, inPath, prev)
		}
		seenName[m.Name] = m.line
		kind := "unary"
		if doc.Mode == contractModeInProcess {
			kind = contractModeInProcess
		}
		if err := validateRPC(at, m.Name, m.InternalRPC, doc.System, m.Permission, kind); err != nil {
			return err
		}
		if m.Path != "" || doc.Mode != contractModeInProcess {
			if !rePath.MatchString(m.Path) {
				return fmt.Errorf("%s: 方法 %s 的 path %q 非法（须为 / 开头的安全路径）", at, m.Name, m.Path)
			}
			if prev, dup := seenPath[m.Path]; dup {
				return fmt.Errorf("%s: path %q 与 %s:%d 重复", at, m.Path, inPath, prev)
			}
			seenPath[m.Path] = m.line
		}
		if m.Doc == "" {
			// 契约是给别的团队读的：没有 doc 的方法不该进合约仓库。
			return fmt.Errorf("%s: 方法 %s 缺少 doc（契约方法的用途说明）", at, m.Name)
		}
		// 自动生成的 DTO 名与命名 DTO 撞名会让 service.gen.go 编译失败——拦截在生成前。
		for _, goName := range []string{m.Name + "Request", m.Name + "Reply"} {
			if named[goName] {
				return fmt.Errorf("%s: 方法 %s 将生成 DTO %s，与 types 里的命名 DTO 撞名，请改其一", at, m.Name, goName)
			}
		}
		omitEmptyString := kind == "unary" && m.InternalRPC == "service"
		if err := checkDTOFields(inPath, "方法 "+m.Name+" 的 request", m.Request, named, false, omitEmptyString); err != nil {
			return err
		}
		if err := checkFields(inPath, "方法 "+m.Name+" 的 response", m.Response, named); err != nil {
			return err
		}
	}
	return nil
}

// checkFields 校验一组 DTO 字段。named 为可引用的命名 DTO 集合，
// nil 表示禁止引用（types 段内部）。
func checkFields(inPath, owner string, fields []fieldDef, named map[string]bool) error {
	return checkDTOFields(inPath, owner, fields, named, false, false)
}
func checkDTOFields(inPath, owner string, fields []fieldDef, named map[string]bool, eventOnly, omitEmptyString bool) error {
	seenField := map[string]string{} // Go 字段名 → 原始名（转换后撞名检测）
	for j := range fields {
		f := &fields[j]
		at := fmt.Sprintf("%s:%d", inPath, f.line)
		if f.Omit != "" && (f.Omit != "empty" || f.Required || !(eventOnly || omitEmptyString && f.Type == "string")) {
			return fmt.Errorf("%s: invalid omit on %s.%s", at, owner, f.Name)
		}
		if !reFieldName.MatchString(f.Name) {
			return fmt.Errorf("%s: %s 字段名 %q 非法（须匹配 ^[a-z][a-z0-9_]*$）", at, owner, f.Name)
		}
		if _, err := resolveType(f, named); err != nil {
			return fmt.Errorf("%s: %s 字段 %q: %w", at, owner, f.Name, err)
		}
		if f.Required && f.Type != "string" {
			return fmt.Errorf("%s: %s 字段 %q：required 仅支持 string 字段（其余类型无可判定的空值）", at, owner, f.Name)
		}
		goName := camel(f.Name)
		if orig, dup := seenField[goName]; dup {
			return fmt.Errorf("%s: %s 字段 %q 与 %q 生成同名 Go 字段 %s", at, owner, f.Name, orig, goName)
		}
		seenField[goName] = f.Name
	}
	return nil
}

// resolveType 把字段类型串解析为 Go 类型表达式：标量走 goTypes，
// [] 前缀表示数组，其余匹配 types 段声明的命名 DTO。
func resolveType(f *fieldDef, named map[string]bool) (string, error) {
	t := f.Type
	if strings.HasPrefix(t, "[]") {
		elem, err := resolveType(&fieldDef{Type: t[2:]}, named)
		if err != nil {
			return "", err
		}
		return "[]" + elem, nil
	}
	// refs is opt-in for contracts. Do not add it to goTypes: that table is
	// also consumed by the separate events generator.
	if t == "refs" {
		return "refs.Values", nil
	}
	if goType, ok := goTypes[t]; ok {
		return goType, nil
	}
	if named != nil && named[t] {
		return t, nil
	}
	if named == nil {
		return "", fmt.Errorf("类型 %q 不支持（命名 DTO 的字段仅允许 string|int64|bool|decimal|timestamp|refs 及其数组，嵌套封顶一层）", t)
	}
	return "", fmt.Errorf("类型 %q 不支持（仅允许 string|int64|bool|decimal|timestamp|refs、其数组、或 types 段声明的命名 DTO）", t)
}

// usesTime 报告生成物是否需要 import time。
func (d *contractDoc) usesTime() bool {
	has := func(fields []fieldDef) bool {
		for _, f := range fields {
			if f.Type == "timestamp" || f.Type == "[]timestamp" {
				return true
			}
		}
		return false
	}
	for _, t := range d.Types {
		if has(t.Fields) {
			return true
		}
	}
	for _, m := range d.Methods {
		if has(m.Request) || has(m.Response) {
			return true
		}
	}
	return false
}

func (d *contractDoc) usesRefs() bool {
	for _, t := range d.Types {
		if d.fieldsUseRefs(t.Fields) {
			return true
		}
	}
	for _, m := range d.Methods {
		if d.fieldsUseRefs(m.Request) || d.fieldsUseRefs(m.Response) {
			return true
		}
	}
	return false
}

// scalarType mirrors resolveType's recursive array handling.
func scalarType(typeName string) string {
	for strings.HasPrefix(typeName, "[]") {
		typeName = typeName[2:]
	}
	return typeName
}

// fieldsUseRefs includes named DTOs, whose own fields cannot reference another
// named DTO. Both direct values and arbitrarily nested array forms are covered.
func (d *contractDoc) fieldsUseRefs(fields []fieldDef) bool {
	for _, f := range fields {
		base := scalarType(f.Type)
		if base == "refs" {
			return true
		}
		for _, typ := range d.Types {
			if typ.Name != base {
				continue
			}
			for _, nested := range typ.Fields {
				if scalarType(nested.Type) == "refs" {
					return true
				}
			}
		}
	}
	return false
}

// renderStruct 写出一个 DTO struct。doc 为 GoDoc 首行，可为空。
func renderStruct(b *bytes.Buffer, name, doc string, fields []fieldDef, named map[string]bool, unaryInput bool) {
	if doc != "" {
		fmt.Fprintf(b, "// %s %s\n", name, doc)
	}
	fmt.Fprintf(b, "type %s struct {\n", name)
	for _, f := range fields {
		goType, _ := resolveType(&f, named) // checkFields 已校验，err 不可能非 nil
		goName := camel(f.Name)
		if f.rule != nil {
			goName = goFieldName(f.Name, *f.rule)
			goType = goShape(*f.rule)
		}
		if base := strings.TrimPrefix(f.Type, "[]"); base == "decimal" {
			fmt.Fprintf(b, "\t// %s 是十进制数字符串：用 money.Parse 解析，全系统禁 float 金额。\n", goName)
		}
		if f.Required {
			fmt.Fprintf(b, "\t// %s 必填。\n", goName)
		}
		key := jsonField(f.Name, f.rule)
		if f.Omit == "empty" {
			key += ",omitempty"
		}
		// Preserve nil versus present-empty collections without emitting JSON null.
		if unaryInput && f.rule == nil && strings.HasPrefix(goType, "[]") {
			key += ",omitzero"
		}
		fmt.Fprintf(b, "\t%s %s `json:%q`\n", goName, goType, key)
	}
	b.WriteString("}\n\n")
}

// Named DTOs are one level deep. A private wire view keeps nil slices
// absent on request encoding without changing the shared response type.
// The compiler checks the conversion, including field order and types.
func unaryViews(types []typeDef, requests [][]fieldDef) []typeDef {
	used := map[string]bool{}
	for _, fields := range requests {
		for _, f := range fields {
			used[scalarType(f.Type)] = true
		}
	}
	var views []typeDef
	for _, t := range types {
		if used[t.Name] && slices.ContainsFunc(t.Fields, func(f fieldDef) bool { return strings.HasPrefix(f.Type, "[]") }) {
			views = append(views, t)
		}
	}
	return views
}

func (d *contractDoc) unaryViews() []typeDef {
	if d.Mode == contractModeInProcess {
		return nil
	}
	var requests [][]fieldDef
	for _, m := range d.Methods {
		requests = append(requests, m.Request)
	}
	return unaryViews(d.Types, requests)
}

func renderService(doc *contractDoc) []byte {
	var b bytes.Buffer
	b.WriteString(header)
	fmt.Fprintf(&b, "package %s\n\n", doc.Package)
	if slices.ContainsFunc(doc.Operations, Operation.Paginated) {
		b.WriteString("import \"strconv\"\n")
	}
	if slices.ContainsFunc(doc.Operations, func(o Operation) bool { return o.Handshake() || o.SensitiveInput() || o.SensitiveOutput() }) {
		b.WriteString("import \"log/slog\"\n")
	}
	if len(doc.Operations) > 0 {
		b.WriteString("import \"github.com/forgeplex/appkit/apperr\"\n")
		b.WriteString("import \"github.com/forgeplex/appkit/contract/wire\"\n")
	}
	if doc.usesRefs() {
		b.WriteString("import (\n\t\"context\"\n")
		if doc.usesTime() {
			b.WriteString("\t\"time\"\n")
		}
		b.WriteString("\n\t\"github.com/forgeplex/appkit/refs\"\n)\n\n")
	} else if doc.usesTime() {
		b.WriteString("import (\n\t\"context\"\n\t\"time\"\n)\n\n")
	} else {
		b.WriteString("import \"context\"\n\n")
	}

	named := map[string]bool{}
	for _, t := range doc.Types {
		named[t.Name] = true
	}
	// Shared DTOs also appear in responses. Keep request-only tags off them.
	for _, t := range doc.Types {
		renderStruct(&b, t.Name, t.Doc, t.Fields, nil, false)
	}
	for _, t := range doc.unaryViews() {
		renderStruct(&b, "unaryInput"+t.Name, "", t.Fields, nil, true)
	}
	for _, m := range doc.Methods {
		if len(m.Request) > 0 {
			renderStruct(&b, m.Name+"Request", "是 "+m.Name+" 的请求 DTO：契约边界传值、可序列化。", m.Request, named, true)
		}
		if len(m.Response) > 0 {
			renderStruct(&b, m.Name+"Reply", "是 "+m.Name+" 的响应 DTO。", m.Response, named, false)
		}
	}

	if doc.Mode == contractModeInProcess {
		fmt.Fprintf(&b, "// Service 是 %s 域的进程内契约接口（事实源 contract.yaml）。\n", doc.System)
	} else {
		fmt.Fprintf(&b, "// Service 是 %s 域的契约接口（事实源 contract.yaml）。进程内 wrapper\n", doc.System)
		b.WriteString("// 与远程 client 实现同一个接口，调用方无从（也不需要）分辨对端形态。\n")
	}
	b.WriteString("type Service interface {\n")
	for _, m := range doc.Methods {
		docLine := m.Doc
		if m.Idempotent {
			if doc.Mode == contractModeInProcess {
				docLine += "幂等：重复执行安全。"
			} else {
				docLine += "幂等：重复执行安全，client 会对可用性故障做有界重试。"
			}
		}
		fmt.Fprintf(&b, "\t// %s %s\n", m.Name, docLine)
		fmt.Fprintf(&b, "\t%s\n", methodSig(&m))
	}
	b.WriteString("}\n")
	if len(doc.Operations) > 0 {
		for _, op := range doc.Operations {
			if op.Paginated() {
				renderPageDecoder(&b, op)
			}
		}
		for _, m := range doc.Methods {
			fmt.Fprintf(&b, "func(r *%sReply) UnmarshalJSON(data []byte)error{fields,err:=wire.DecodeReply(data,%s);if err!=nil{return apperr.New(\"INVALID_OUTPUT\",500,\"操作输出不符合契约\")};var v %sReply\n", m.Name, fieldRules(m.Response), m.Name)
			var bindings strings.Builder
			bindFields(&bindings, m.Response, "v", "return err")
			b.WriteString(bindings.String())
			b.WriteString("*r=v;return nil}\n")
			fmt.Fprintf(&b, "func checked%s(r %sReply,err error)(%sReply,error){if err!=nil{return %sReply{},err}\n", m.Name, m.Name, m.Name, m.Name)
			for _, f := range m.Response {
				goName := camel(f.Name)
				if f.rule != nil {
					goName = goFieldName(f.Name, *f.rule)
				}
				fmt.Fprintf(&b, "if (%s).Validate(\"\",r.%s)!=nil{return %sReply{},apperr.New(\"INVALID_OUTPUT\",500,\"操作输出不符合契约\")}\n", f.literal(), goName, m.Name)
			}
			b.WriteString("return r,nil}\n")
			if len(m.Request) == 0 {
				continue
			}
			if slices.ContainsFunc(doc.Operations, func(o Operation) bool {
				return o.Name == m.Name && (o.Handshake() || o.BodyAttempt() || o.SensitiveOutput())
			}) {
				fmt.Fprintf(&b, `func(%[1]sReply)String()string{return "[REDACTED]"}
func(%[1]sReply)GoString()string{return "[REDACTED]"}
func(%[1]sReply)LogValue()slog.Value{return slog.StringValue("[REDACTED]")}
`, m.Name)
			}
			if slices.ContainsFunc(m.Request, func(f fieldDef) bool { return f.rule != nil && f.rule.Sensitive }) {
				fmt.Fprintf(&b, `func(%[1]sRequest)String()string{return "[REDACTED]"}
func(%[1]sRequest)GoString()string{return "[REDACTED]"}
func(%[1]sRequest)LogValue()slog.Value{return slog.StringValue("[REDACTED]")}
`, m.Name)
			}
			reqFieldName := func(jsonName string) string {
				for _, rf := range m.Request {
					if rf.Name == jsonName && rf.rule != nil {
						return goFieldName(rf.Name, *rf.rule)
					}
				}
				return camel(jsonName)
			}
			fmt.Fprintf(&b, "\nfunc (r %sRequest) validateInput()error{\n", m.Name)
			for _, f := range m.Request {
				fmt.Fprintf(&b, "if err:=(%s).Validate(%q,r.%s);err!=nil{return err}\n", f.literal(), f.Name, reqFieldName(f.Name))
			}
			for _, f := range m.Request {
				if f.rule == nil {
					continue
				}
				if other := f.rule.DistinctFrom; other != "" {
					fmt.Fprintf(&b, "if err:=wire.Distinct(%q,r.%s,r.%s);err!=nil{return err}\n", f.Name, reqFieldName(f.Name), reqFieldName(other))
				}
			}
			if m.predicate != "" {
				fmt.Fprintf(&b, "in:=r;if !(%s){return apperr.InvalidArgument(\"输入不符合契约校验\")}\n", m.predicate)
			}
			b.WriteString("return nil\n}\n")
		}
	}
	return b.Bytes()
}

// methodSig 渲染接口方法签名（四种合法形态）。
func methodSig(m *methodDef) string {
	req := ""
	if len(m.Request) > 0 {
		req = ", req " + m.Name + "Request"
	}
	if len(m.Response) > 0 {
		return fmt.Sprintf("%s(ctx context.Context%s) (%sReply, error)", m.Name, req, m.Name)
	}
	return fmt.Sprintf("%s(ctx context.Context%s) error", m.Name, req)
}
