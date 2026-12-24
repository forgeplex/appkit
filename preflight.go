package appkit

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// RequireRuntime records the first missing prerequisite of an enabled module.
// Register may only pass a value, never a callback. Start and BuildHandlers
// check it before any constructor or migration. Migrate deliberately ignores
// runtime dependencies because a separate migrator may own its connection.
func (r *Registry) RequireRuntime(err error) {
	r.guardWritable("RequireRuntime")
	if !r.registeringModule || r.registered {
		panic("appkit: RequireRuntime 只能在 Register 阶段声明")
	}
	if r.inspectRuntime != nil {
		if err != nil {
			r.inspectRuntime[r.current]++
		}
		return
	}
	if err != nil && r.runtimeErr == nil {
		r.runtimeErr = fmt.Errorf("appkit: 模块 %q 缺少运行依赖: %w", r.current, err)
	}
}

// Dependency describes a service used by one enabled module. The zero value
// requests the required unnamed binding. Optional permits absence only.
type Dependency struct {
	Name     string
	Optional bool
}

type requirement struct {
	module   string
	key      bindingKey
	optional bool
}

// DeclareDependency records a typed edge during Register without invoking a
// constructor. A type-only import needs no edge. Generated wiring resolves
// this exact key after the graph has passed preflight.
func DeclareDependency[T any](r *Registry, d Dependency) {
	r.guardWritable("DeclareDependency")
	if !r.registeringModule || r.registered {
		panic("appkit: DeclareDependency 只能在 Register 阶段声明")
	}
	if d.Name != "" {
		if err := validateBindingName(d.Name); err != nil {
			panic(err)
		}
	}
	key := bindingKey{typ: typeOf[T](), name: d.Name}
	for _, previous := range r.needs {
		if previous.module == r.current && previous.key == key {
			panic(fmt.Sprintf("appkit: 模块 %q 重复声明依赖 %s", r.current, key))
		}
	}
	r.needs = append(r.needs, requirement{r.current, key, d.Optional})
}

func (a *App) validateDependencies(report *DependencyReport) error {
	r := a.reg
	edges := map[string][]string{}
	for _, d := range r.needs {
		b := r.bindings[d.key]
		_, remote := r.remotes[d.key]
		if report != nil {
			report.record(d, b, remote)
		}
		if b != nil {
			// Different service keys can lead to the same module. Keep
			// every binding, but report each graph edge only once.
			if b.module != d.module && (report == nil || !slices.Contains(edges[d.module], b.module)) {
				edges[d.module] = append(edges[d.module], b.module)
			}
			continue
		}
		if !remote && !d.optional && report == nil {
			return fmt.Errorf("%w: 消费模块 %q 缺少契约 %s (%s)，须提供同名本地或远程绑定", ErrNotProvided, d.module, d.key, d.key.typ.PkgPath())
		}
	}
	visited := map[string]bool{}
	active := map[string]int{}
	var path []string
	var visit func(string) error
	visit = func(m string) error {
		if start, ok := active[m]; ok {
			if report != nil {
				cycle := append([]string(nil), path[start:]...)
				report.Cycles = append(report.Cycles, append(cycle, m))
				return nil
			}
			return fmt.Errorf("appkit: target=%q 模块依赖循环 %s → %s", a.cfg.target, strings.Join(path, " → "), m)
		}
		if visited[m] {
			return nil
		}
		active[m] = len(path)
		path = append(path, m)
		for _, child := range edges[m] {
			if err := visit(child); err != nil {
				return err
			}
		}
		path = path[:len(path)-1]
		delete(active, m)
		visited[m] = true
		return nil
	}
	for _, d := range r.needs {
		if err := visit(d.module); err != nil {
			return err
		}
	}
	return nil
}

// A selected optional dependency must still construct successfully. Undeclared
// remote fallbacks retain their historical lazy behavior.
func (r *Registry) resolveDeclared() error {
	for _, d := range r.needs {
		v, found, err := r.resolveOptional(d.key)
		if err != nil {
			return fmt.Errorf("appkit: 模块 %q 依赖 %s: %w", d.module, d.key, err)
		}
		if !found && d.optional {
			continue
		}
		if !found || nilValue(v) {
			return fmt.Errorf("appkit: 模块 %q 的依赖 %s 为空", d.module, d.key)
		}
	}
	return nil
}

func nilValue(v any) bool {
	if v == nil {
		return true
	}
	x := reflect.ValueOf(v)
	switch x.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return x.IsNil()
	}
	return false
}

func (a *App) validateMigrations(only bool) error {
	sets := a.reg.migrations
	if len(sets) == 0 {
		return nil
	}
	seen := map[string]bool{}
	for _, set := range sets {
		var problem string
		switch {
		case strings.TrimSpace(set.Schema) == "":
			problem = "schema 为空"
		case nilValue(set.FS):
			problem = "迁移文件系统 fs.FS 为空，即使使用 SkipMigrations 也需提供有效迁移集或移除声明"
		case seen[set.Schema]:
			problem = "重复声明 schema"
		}
		if problem != "" {
			return fmt.Errorf("appkit: target=%q 模块 %q 的迁移声明无效，schema %q：%s", a.cfg.target, set.Module, set.Schema, problem)
		}
		seen[set.Schema] = true
	}
	if a.cfg.disableMigrations {
		return fmt.Errorf("appkit: Profile 未启用迁移 capability，但模块 %q 声明了迁移", sets[0].Module)
	}
	if a.cfg.migrator == nil {
		if only {
			return fmt.Errorf("appkit: Migrate 需要迁移执行器：注入 appkit.Migrator(pgmigrate.Runner(pool))")
		}
		if !a.cfg.skipMigrations {
			return fmt.Errorf("appkit: 有 %d 个迁移集待应用（如模块 %q 的 schema %q）但未注入迁移执行器：注入 appkit.Migrator(pgmigrate.Runner(pool))，或以 appkit.SkipMigrations() 声明由进程外施加", len(sets), sets[0].Module, sets[0].Schema)
		}
	}
	return nil
}

// validateRoutes is run twice. Legacy Setup callbacks may introduce routes,
// so repeat validation after Setup and before subscribing or listening.
func (a *App) validateRoutes(start bool) ([]surfaceConfig, error) {
	if err := a.reg.selectOperationRoutes(a.cfg.httpEnabled); err != nil {
		return nil, err
	}
	if err := a.validateHTTPEntries(); err != nil {
		return nil, err
	}
	if err := a.validateOperations(); err != nil {
		return nil, err
	}
	if a.cfg.httpEnabled {
		if err := a.reg.validateRouteSecurity(a.cfg.securityMode, a.cfg.pprof); err != nil {
			return nil, err
		}
	} else if err := a.validateHeadlessRoutes(); err != nil {
		return nil, err
	}
	surfaces, err := a.validateActiveSurfaces(start)
	if err != nil {
		return nil, err
	}
	if err := a.reg.validatePermBindings(); err != nil {
		return nil, err
	}
	if err := a.reg.validateAuthSchemes(); err != nil {
		return nil, err
	}
	return surfaces, nil
}

// preflight checks only data captured during Register. The dry mux uses the
// same ServeMux rules as serving, without running authentication wrappers.
func (a *App) preflight(start bool) error {
	if a.cfg.httpEnabled {
		if err := validateSecurityMode(a.cfg.securityMode); err != nil {
			return err
		}
	}
	if err := a.validateDeclaredSurfaces(); err != nil {
		return err
	}
	if err := a.validateMigrations(false); err != nil {
		return err
	}
	if err := a.validateDependencies(nil); err != nil {
		return err
	}
	if start {
		if err := a.validateConsumers(); err != nil {
			// Both failures are already known. Report them before constructing
			// services, running migrations or subscribing the first handler.
			return errors.Join(err, a.reg.runtimeErr)
		}
	}
	if err := a.preflightRoutes(start); err != nil {
		return err
	}
	return a.reg.runtimeErr
}

func (a *App) preflightRoutes(start bool) error {
	surfaces, err := a.validateRoutes(start)
	if err != nil {
		return err
	}
	if a.cfg.httpEnabled {
		if _, err := a.defaultMux(true); err != nil {
			return err
		}
	}
	for _, s := range surfaces {
		if _, err := a.buildSurfaceMux(s, true); err != nil {
			return err
		}
	}
	return nil
}
