package assembly

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/forgeplex/appkit/internal/dbaccess"
	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/internal/workspace"
)

const maxFile = 8 << 20
const declaration = ".appkit.yml"
const accessFile = "db/access.yaml"

var operationFile = regexp.MustCompile(`^op_[a-z][a-z0-9]*\.gen\.go$`)

type Problem struct {
	File    string
	Line    int
	Message string
}
type UseCase struct {
	Name  string
	Write bool
}
type Report struct {
	Adapters          []AdapterBinding
	ConsumerContracts map[string]ConsumerContract
	// LocalServiceRequiresConform excludes a protocol-only root. RPCs from
	// published packages are checked independently.
	LocalServiceRequiresConform bool
	// ErrorDeclarations come from the same input snapshot as Files.
	ErrorDeclarations []gen.ErrorDeclaration

	UseCases []UseCase
	Files    map[string][]byte
	Problems []Problem
	Access   map[string]RouteAccess
}

// RouteAccess keeps the review decision independent of the human-readable policy.
type RouteAccess struct {
	Policy                 string
	AuthenticatedOperation bool
}

func applicationInput(dir string, p *manifest.Project) ([]byte, workspace.File, error) {
	data, state, err := workspace.ReadFile(dir, APIFile, maxFile)
	if err == nil && state.Exists && len(data) == 0 {
		return nil, state, fmt.Errorf("%s 不能为空", APIFile)
	}
	return data, state, err
}

func required(dir, path string) ([]byte, workspace.File, error) {
	b, f, err := workspace.ReadFile(dir, path, maxFile)
	if err == nil && !f.Exists {
		err = fmt.Errorf("%s: 缺少声明文件", path)
	}
	return b, f, err
}

// Resolve the login once from the same optional permission contract used by
// db-access. The plan also binds absence so a concurrent addition is detected.
func resolveWorkspace(dir string, p *manifest.Project, api []byte) (model, workspace.File, error) {
	return resolveSources(dir, p, api, gen.CurrentDSL)
}

func resolveSources(dir string, p *manifest.Project, api []byte, syntax gen.DSLInput) (model, workspace.File, error) {
	if p.Kind == "domain" || api != nil {
		if _, state, err := workspace.ReadFile(dir, retiredAPIFile, maxFile); err != nil {
			return model{}, workspace.File{}, err
		} else if state.Exists {
			return model{}, workspace.File{}, fmt.Errorf("%s 已退役，只允许使用 %s", retiredAPIFile, APIFile)
		}
		// Never delete a retired tool on the strength of its generated header.
		const retired = "internal/postgres/schematool"
		snap, err := workspace.CaptureDirectory(dir, retired)
		if err != nil {
			return model{}, workspace.File{}, err
		}
		if len(snap.Entries) != 0 {
			return model{}, workspace.File{}, fmt.Errorf("%s/%s: 已移除独立快照工具，请核对并删除旧工具，使用 db/migrations", retired, snap.Entries[0].Path)
		}
	}
	var packages packageInputs
	if p.Kind == "domain" {
		var err error
		packages, err = publishedPackages(dir, p)
		if err != nil {
			return model{}, workspace.File{}, err
		}
		if len(packages.domain) > 0 && api != nil {
			return model{}, workspace.File{}, fmt.Errorf("contract/*.appkit cannot coexist with %s", APIFile)
		}
		if api == nil && len(packages.domain) == 0 {
			return model{}, workspace.File{}, fmt.Errorf("%s: 缺少声明文件", APIFile)
		}
	} else {
		var err error
		packages, err = targetSources(dir, p, syntax)
		if err != nil {
			return model{}, workspace.File{}, err
		}
	}
	packages.syntax = syntax
	if err := packages.loadConsumerContracts(dir, p); err != nil {
		return model{}, workspace.File{}, err
	}
	m, err := resolveWithPackages(p, api, packages)
	m.packages.sources = packages.sources
	m.packages.loadTypes = nil
	if err != nil || p.Kind != "domain" || !p.Postgres {
		return m, workspace.File{}, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, "db/migrations"))
	if err != nil && !os.IsNotExist(err) {
		return model{}, workspace.File{}, err
	}
	if m.packages.files == nil {
		m.packages.files = map[string][]byte{}
	}
	if err := retentionMigration(dir, p, m.packages.files); err != nil {
		return model{}, workspace.File{}, err
	}
	m.migrations = map[string][]byte{}
	for name, data := range m.packages.files {
		if strings.HasPrefix(name, "db/migrations/") {
			m.migrations[name] = data
		}
	}

	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		name := "db/migrations/" + e.Name()
		if _, owned := m.migrations[name]; owned {
			continue
		}
		data, state, err := workspace.ReadFile(dir, name, maxFile)
		if err != nil {
			return model{}, workspace.File{}, err
		}
		m.packages.sources = append(m.packages.sources, state)
		m.migrations[name] = data
	}
	raw, f, err := workspace.ReadFile(dir, accessFile, maxFile)
	if err != nil || !f.Exists {
		return m, f, err
	}
	access, err := dbaccess.Parse(bytes.NewReader(raw))
	if err != nil {
		return model{}, f, fmt.Errorf("%s: %w", accessFile, err)
	}
	m.LoginRole = access.Roles.Login.Name
	return m, f, nil
}

// Inspect is deliberately source-only. In particular, it never loads a
// candidate Go package or runs generators from the candidate checkout.
func Inspect(dir string, p *manifest.Project) (Report, error) {
	return inspect(dir, p, nil)
}

// Distinguish permission codes such as "public" from access categories.
func bindingAccess(b gen.Binding) string {
	if b.Permission != "" {
		return "permission " + b.Permission
	}
	return b.Access()
}

// Include all status branches and resolved types. Keep example values,
// header literals and validation rules out of boundary review logs.
func responseDigest(b gen.Binding, input any) (string, error) {
	if len(b.Responses) == 0 {
		return "", nil
	}
	shape := []any{input}
	for _, c := range b.Responses {
		shape = append(shape, c, c.Fields)
	}
	data, err := json.Marshal(shape)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf(" schema=%x", sha256.Sum256(data)), nil
}

func inspect(dir string, p *manifest.Project, drift *DriftReport) (Report, error) {
	api, _, err := applicationInput(dir, p)
	if err != nil {
		return Report{}, err
	}
	m, _, err := resolveWorkspace(dir, p, api)
	if err != nil {
		return Report{}, err
	}
	out, err := m.renderFiles()
	if err != nil {
		return Report{}, err
	}
	var reads *driftReads
	if drift != nil {
		reads = &driftReads{}
	}
	if err := lifecycleFiles(dir, m, out, nil, nil, reads); err != nil {
		return Report{}, err
	}
	report := Report{Files: out, Access: map[string]RouteAccess{}}
	m.handlerAccess(&report)
	_, report.Adapters = m.adapterBindings()
	report.LocalServiceRequiresConform = m.localService && (len(m.Operations) > 0 || len(m.Protocols) == len(m.packages.rpc))
	report.ErrorDeclarations = m.errors
	report.ConsumerContracts = m.packages.consumers
	if drift != nil {
		// Include the generation plan's retired paths in this comparison.
		// They must not also be scanned as unrelated Go sources.
		if p.Kind == "system" {
			if err := retireTargets(dir, p, out, reads); err != nil {
				return Report{}, err
			}
		}
		if err := retireOutputs(dir, m, out, reads); err != nil {
			return Report{}, err
		}
	} else if p.Kind == "domain" {
		for _, name := range m.packages.retired {
			report.Problems = append(report.Problems, Problem{name, 1, "契约包生成物已退役，请执行 appkit gen app"})
		}
	}
	for key, set := range m.packages.adapters {
		for _, r := range set.Routes {
			policy := fmt.Sprintf("%s%s %s middleware=%v input=%s bind=%v output=%s", r.Expose, r.Handler, bindingAccess(r.Access), r.Middleware, r.Input, r.Bind, r.Access.OutputType())
			if r.When != "" {
				policy += " when=" + r.When
			}
			schema, err := responseDigest(r.Access, set.Types[r.Input])
			if err != nil {
				return Report{}, err
			}
			policy += schema
			report.Access["HTTP adapter "+key+" "+r.Service+" "+r.Pattern()] = RouteAccess{Policy: policy}
		}
	}
	for _, o := range m.Operations {
		report.UseCases = append(report.UseCases, UseCase{Name: o.Name, Write: o.Write()})
		access := fmt.Sprintf("%s challenge=%t", o.Permission, o.Challenge)
		if o.Confirmation != "" {
			access += " confirmation=" + o.Confirmation
		}
		if o.Public {
			access = "public"
		}
		if m.Embedded {
			access += " unless=Headless"
			if m.HasRPC() {
				access += " unless=RPCMux"
			}
			if o.Write() {
				access += " unless=Embedded"
			}
		}
		pattern := o.Pattern()
		if o.Declaration != nil {
			pattern = "operation " + p.Domain + "." + o.Name
			access += " output=" + strings.Join(o.Output, ",")
		}
		report.Access[pattern] = RouteAccess{Policy: access, AuthenticatedOperation: !o.Public}
		if o.Inbox != "" {
			report.Access["inbox "+o.Inbox] = RouteAccess{Policy: pattern}
		}
	}
	for _, group := range m.Protocols {
		for _, b := range group.Routes {
			access := bindingAccess(b)
			schema, err := responseDigest(b, nil)
			if err != nil {
				return Report{}, err
			}
			access += schema
			if group.When != "" {
				access += " when=" + group.When
			}
			if group.Unless != "" {
				access += " unless=" + group.Unless
			}
			if m.Embedded && m.HasRPC() {
				if group.RPC != "" {
					access += " target=RPCMux|Registry"
				} else {
					access += " unless=RPCMux"
				}
			}
			if group.RPC != "" {
				report.Access[b.Pattern] = RouteAccess{Policy: access + " generated=rpc"}
			} else if group.Readiness() {
				report.Access[b.Pattern] = RouteAccess{Policy: access + " generated=readiness"}
			} else if group.Liveness() {
				report.Access[b.Pattern] = RouteAccess{Policy: access + " generated=liveness"}
			} else {
				report.Access[b.Pattern] = RouteAccess{Policy: access + " adapter=" + group.Name}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(out)) {
		b, f, e := workspace.ReadFile(dir, name, maxFile)
		if e != nil {
			if drift == nil {
				return Report{}, e
			}
			reads.record(name, e)
			continue
		}
		want := out[name]
		if want == nil && !f.Exists || want != nil && f.Exists && bytes.Equal(b, want) {
			continue
		}
		if drift != nil {
			drift.add(m, name, want, b, f.Exists)
			continue
		}
		if key, ok := strings.CutPrefix(name, "contract/api/"); ok && f.Exists && !gen.IntactSDK(key, b) {
			report.Problems = append(report.Problems, Problem{name, 1, sdkMigration})
			continue
		}
		why := "内容不一致"
		if !f.Exists {
			why = "缺失"
		}
		report.Problems = append(report.Problems, Problem{name, 1, "受管文件" + why + "，请恢复手改后执行 appkit gen app"})
	}
	if drift == nil && (p.Kind == "domain" || m.Composition) {
		if _, ok := out[typePins]; !ok && p.Kind == "domain" {
			if _, f, e := workspace.ReadFile(dir, typePins, maxFile); e != nil {
				return Report{}, e
			} else if f.Exists {
				report.Problems = append(report.Problems, Problem{typePins, 1, "契约引用已退役，请执行 appkit gen app"})
			}
		}
		for _, name := range gen.RetiredContractFiles(m.SDK) {
			path := "contract/api/" + name
			b, f, e := workspace.ReadFile(dir, path, maxFile)
			if e != nil {
				return Report{}, e
			}
			if f.Exists {
				hint := "契约生成物已退役，请执行 appkit gen app"
				if !gen.IntactSDK(name, b) {
					hint = sdkMigration
				}
				report.Problems = append(report.Problems, Problem{path, 1, hint})
			}
		}
	}
	extra, err := scan(dir, m, out, drift != nil)
	extra = append(extra, m.handlerProblems()...)
	report.Problems = append(report.Problems, extra...)
	if drift != nil {
		for _, v := range extra {
			drift.Issues = append(drift.Issues, DriftIssue{Path: v.File, Line: v.Line, Source: declaration, Kind: "rule", Message: v.Message, Next: "按声明核对源码归属并修正后重新检查"})
		}
	}
	if reads != nil && reads.err != nil {
		drift.Error = reads.name + ": " + driftFailure("读取失败", reads.err)
		return report, reads.err
	}
	return report, err
}

// Generate checks or atomically updates a single v2 application. The inputs
// and unchanged outputs participate as assertions in the same workspace plan.
func Generate(ctx context.Context, dir string, check bool) error {
	plan, err := inspectPlan(ctx, dir, check, "")
	if err != nil || check || plan.SnapshotDigest() == plan.FinalDigest() {
		return err
	}
	_, err = workspace.Apply(ctx, dir, plan)
	return err
}

// Plan is the exact same generation as gen app, detached for Agent review.
func Plan(ctx context.Context, dir string) (workspace.Plan, error) {
	return inspectPlan(ctx, dir, false, "")
}

func inspectPlan(ctx context.Context, dir string, check bool, add string) (workspace.Plan, error) {
	var plan workspace.Plan
	err := withProject(ctx, dir, func(p *manifest.Project, f workspace.File) error {
		if check {
			r, err := Inspect(dir, p)
			if err != nil {
				return err
			}
			if len(r.Problems) > 0 {
				v := r.Problems[0]
				return fmt.Errorf("%s:%d: %s", v.File, v.Line, v.Message)
			}
			return nil
		}
		var err error
		plan, err = prepare(dir, p, f, add)
		return err
	})
	return plan, err
}

func withProject(ctx context.Context, dir string, inspect func(*manifest.Project, workspace.File) error) error {
	return workspace.WithReadLock(ctx, dir, func() error {
		data, f, err := required(dir, declaration)
		if err != nil {
			return err
		}
		p, err := manifest.ParseV2(data)
		if err != nil {
			return err
		}
		return inspect(p, f)
	})
}

func prepare(dir string, p *manifest.Project, config workspace.File, add string) (workspace.Plan, error) {
	before := map[string]workspace.File{declaration: config}
	changes := []workspace.Change{{Path: declaration, Operation: workspace.OperationAssert}}
	api, state, err := applicationInput(dir, p)
	if err != nil {
		return workspace.Plan{}, err
	}
	before[APIFile] = state
	changes = append(changes, workspace.Change{Path: APIFile, Operation: workspace.OperationAssert})
	if p.Kind == "domain" || state.Exists {
		before[retiredAPIFile] = workspace.File{Path: retiredAPIFile}
		changes = append(changes, workspace.Change{Path: retiredAPIFile, Operation: workspace.OperationAssert})
	}
	m, access, err := resolveWorkspace(dir, p, api)
	if err != nil {
		return workspace.Plan{}, err
	}
	if p.Kind == "domain" && p.Postgres {
		before[accessFile] = access
		changes = append(changes, workspace.Change{Path: accessFile, Operation: workspace.OperationAssert})
	}
	for _, f := range m.packages.sources {
		before[f.Path] = f
		changes = append(changes, workspace.Change{Path: f.Path, Operation: workspace.OperationAssert})
	}
	out, err := m.renderFiles()
	if err != nil {
		return workspace.Plan{}, err
	}
	if issues := m.handlerProblems(); len(issues) != 0 {
		v := issues[0]
		return workspace.Plan{}, fmt.Errorf("%s:%d: %s", v.File, v.Line, v.Message)
	}
	if p.Kind == "system" {
		if err := retireTargets(dir, p, out, nil); err != nil {
			return workspace.Plan{}, err
		}
	}
	if err := lifecycleFiles(dir, m, out, before, &changes, nil); err != nil {
		return workspace.Plan{}, err
	}
	var guards []workspace.DirectorySnapshot
	if m.packages.tree.Path != "" {
		packages := m.packages
		guards = append(guards, packages.tree)
	}
	if err := retireOutputs(dir, m, out, nil); err != nil {
		return workspace.Plan{}, err
	}

	for _, path := range slices.Sorted(maps.Keys(out)) {
		want := out[path]
		b, f, e := workspace.ReadFile(dir, path, maxFile)
		if e != nil {
			return workspace.Plan{}, e
		}
		if original, ok := before[path]; ok && original != f {
			return workspace.Plan{}, fmt.Errorf("%s: changed while generating", path)
		}
		before[path] = f
		c := workspace.Change{Path: path, Operation: workspace.OperationAssert}
		if want == nil && !f.Exists {
			changes = append(changes, c)
			continue
		}
		if !f.Exists || !bytes.Equal(b, want) {
			if f.Exists && strings.HasSuffix(path, retention.MigrationSuffix) {
				return workspace.Plan{}, fmt.Errorf("%s: 保留策略迁移已变更，拒绝覆盖历史迁移", path)
			}
			if f.Exists && !verifiedOutput(path, b) {
				if strings.HasPrefix(path, "contract/api/") {
					return workspace.Plan{}, fmt.Errorf("%s: %s", path, sdkMigration)
				}
				return workspace.Plan{}, fmt.Errorf("%s: 拒绝覆盖或删除未验证的内容，请先恢复手改或移走同名文件", path)
			}

			if want == nil {
				c.Operation = workspace.OperationDelete
			} else {
				c.Content, c.Mode = want, 0644
				c.Operation = workspace.OperationCreate
				if f.Exists {
					c.Operation = workspace.OperationUpdate
				}
			}
		}
		changes = append(changes, c)
	}

	if add != "" {
		found := false
		for _, op := range m.Operations {
			if op.Name != add {
				continue
			}
			pair, e := starter(op, p.Name())
			if e != nil {
				return workspace.Plan{}, e
			}
			for _, c := range pair {
				_, f, e := workspace.ReadFile(dir, c.Path, maxFile)
				if e != nil {
					return workspace.Plan{}, e
				}
				if f.Exists {
					return workspace.Plan{}, fmt.Errorf("%s 已存在，拒绝覆盖业务文件", c.Path)
				}
				before[c.Path] = f
				changes = append(changes, c)
			}
			found = true
			break
		}
		if !found {
			return workspace.Plan{}, fmt.Errorf("未声明普通操作 %q", add)
		}
	}
	plan, err := workspace.BuildPlanWithGuards(dir, changes, guards)
	if err != nil {
		return workspace.Plan{}, err
	}
	for _, f := range plan.Preconditions() {
		if f != before[f.Path] {
			return workspace.Plan{}, fmt.Errorf("%s: 生成期间文件已变更，请重试", f.Path)
		}
	}
	return plan, nil
}

// retireOutputs adds the same nil (delete if present) candidates to the
// read-only comparison and to generation. Neither path trusts a header alone.
func retireOutputs(dir string, m model, out map[string][]byte, reads *driftReads) error {
	p := m.Project
	for _, name := range m.packages.retired {
		out[name] = nil
	}
	// Retire only known managed outputs.
	// Never remove a directory, an arbitrary path from a manifest or an
	// unrecognised file based on its generated header.
	if p.Kind == "domain" || m.Composition {
		if _, ok := out[typePins]; !ok && p.Kind == "domain" {
			if reads != nil {
				out[typePins] = nil
			} else if _, f, err := workspace.ReadFile(dir, typePins, maxFile); err != nil {
				return err
			} else if f.Exists {
				out[typePins] = nil
			}
		}
		for _, name := range gen.RetiredContractFiles(m.SDK) {
			out["contract/api/"+name] = nil
		}
		if !p.Layout.Declared() {
			const iso = "internal/postgres/isolation.gen.go"
			if reads != nil {
				// Optional outputs are read once in the sorted comparison.
				out[iso] = nil
			} else if _, f, err := workspace.ReadFile(dir, iso, maxFile); err != nil {
				return err
			} else if f.Exists {
				out[iso] = nil
			}
		}
		for _, name := range []string{"internal/http/handler.go", "internal/" + p.Name() + "/ops.gen.go", "gen/dto/dto.gen.go", "gen/http/ops.gen.go", "gen/inbox/ops.gen.go", "gen/model/model.gen.go", "gen/infra/deps.gen.go", "gen/infra/crud.gen.sql"} {
			if _, ok := out[name]; !ok {
				if reads != nil {
					out[name] = nil
				} else if _, f, err := workspace.ReadFile(dir, name, maxFile); err != nil {
					return err
				} else if f.Exists {
					out[name] = nil
				}
			}
		}
		for _, base := range []string{"internal/http", "internal/inbox", "internal/" + p.Name()} {
			entries, e := reads.outputDir(dir, base)
			if e != nil {
				return e
			}
			for _, entry := range entries {
				name := base + "/" + entry.Name()
				if operationFile.MatchString(entry.Name()) && out[name] == nil {
					out[name] = nil
				}
			}
		}
	}

	return nil
}

// Keep applied migration bytes immutable across policy edits and removal.
// Only the first explicit opt-in appends the v1 migration.
func retentionMigration(dir string, p *manifest.Project, files map[string][]byte) error {
	if p.Retention == nil {
		return nil
	}
	const base = "db/migrations/"
	entries, err := os.ReadDir(filepath.Join(dir, base))
	if err != nil {
		return fmt.Errorf("%s: %w", base, err)
	}
	var name string
	var last int
	for _, entry := range entries {
		n := entry.Name()
		if !strings.HasSuffix(n, ".sql") {
			continue
		}
		if !entry.Type().IsRegular() || len(n) < 6 || n[4] != '_' {
			return fmt.Errorf("%s%s: 迁移文件无效", base, n)
		}
		seq, err := strconv.Atoi(n[:4])
		if err != nil || seq <= last {
			return fmt.Errorf("%s%s: 迁移序号冲突或无效", base, n)
		}
		last = seq
		if n[4:] == retention.MigrationSuffix {
			if name != "" {
				return fmt.Errorf("%s: 重复的保留策略迁移", base)
			}
			name = n
		}
	}
	if name == "" {
		if last == 0 || last >= 9999 {
			return fmt.Errorf("%s: 需要已有基础表迁移和可用的下一序号", base)
		}
		name = fmt.Sprintf("%04d%s", last+1, retention.MigrationSuffix)
	}
	files[base+name] = []byte(retention.MigrationSQL(p.Domain))
	return nil
}

const sdkMigration = "SDK 校验和缺失或不符，拒绝覆盖或删除。请先备份并移出旧文件，再执行 appkit gen app 并对比差异"
