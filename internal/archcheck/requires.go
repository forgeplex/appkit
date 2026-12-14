package archcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
)

// isNestedContractModule reports whether mp matches a nested domain contract submodule
// of the form "github.com/forgeplex/<repo>/contract" (excluding appkit itself).
func isNestedContractModule(mp string) bool {
	if !strings.HasPrefix(mp, forgeplexPrefix) {
		return false
	}
	rest := strings.TrimPrefix(mp, forgeplexPrefix)
	if !strings.HasSuffix(rest, "/contract") {
		return false
	}
	repo := strings.TrimSuffix(rest, "/contract")
	return repo != "" && repo != "appkit" && !strings.Contains(repo, "/")
}

// CheckRequires 检查 go.mod 的 require 清单：github.com/forgeplex/* 中
// 只放行 appkit、appkit/lint、.appkit.yml 的 contracts、任意 */contract 嵌套契约子模块与 allowRequires，
// 其余一律违规（域仓库互不依赖铁律，跨域调用只依赖 contracts 生成的类型）。
// V2 域必须独立声明 contract/go.mod。系统只在拥有该模块时校验它。
func CheckRequires(dir string, cfg *Config) ([]Violation, error) {
	p := filepath.Join(dir, "go.mod")
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("%s: 读取失败: %v", p, err)
	}
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: 解析失败: %v", p, err)
	}
	allowed := map[string]bool{
		"github.com/forgeplex/appkit":             true,
		"github.com/forgeplex/appkit/lint":        true,
		"github.com/forgeplex/appkit/cache/redis": true,
	}
	if cfg.Contracts != "" {
		allowed[cfg.Contracts] = true
	}
	for _, m := range cfg.AllowRequires {
		allowed[m] = true
	}
	var vs = checkReplacements("go.mod", f, cfg)
	for _, r := range f.Require {
		mp := r.Mod.Path
		if cfg.Project != nil {
			// A system's selected domains bring their nested contract modules
			// into the pruned module graph. This does not grant source imports.
			if cfg.Kind == KindSystem && r.Indirect && cfg.Project.ContractModule(mp) == mp && strings.HasSuffix(mp, "/contract") {
				continue
			}
			if cfg.Project.Managed(mp) && !cfg.Project.AllowsModule(mp, false) {
				vs = append(vs, Violation{File: "go.mod", Line: r.Syntax.Start.Line, Msg: fmt.Sprintf("禁止 require %s，请使用获准的契约模块并在 .appkit.yml packages 声明具体包", mp)})
			}
			continue
		}
		if !strings.HasPrefix(mp, forgeplexPrefix) || allowed[mp] || isNestedContractModule(mp) {
			continue
		}
		line := 0
		if r.Syntax != nil {
			line = r.Syntax.Start.Line
		}
		vs = append(vs, Violation{
			File: "go.mod",
			Line: line,
			Msg:  fmt.Sprintf("require %s 违反域仓库互不依赖铁律（跨域调用只依赖 contracts；确需放行请加入 .appkit.yml 的 allowRequires）", mp),
		})
	}
	// 嵌套 contract 子模块的依赖边界更窄：cache/redis 是运行时适配器依赖，
	// 契约模块（纯类型）不该 require 它。给嵌套检查传收缩后的集合，避免
	// 根 go.mod 的放行泄漏到 contract/go.mod（Wen review P1）。
	nestedAllowed := make(map[string]bool, len(allowed))
	for k, v := range allowed {
		nestedAllowed[k] = v
	}
	delete(nestedAllowed, "github.com/forgeplex/appkit/cache/redis")
	nvs, err := checkNestedContractRequires(dir, cfg, nestedAllowed)
	if err != nil {
		return nil, err
	}
	vs = append(vs, nvs...)
	return vs, nil
}

func checkNestedContractRequires(dir string, cfg *Config, allowed map[string]bool) ([]Violation, error) {
	rel := "contract/go.mod"
	p := filepath.Join(dir, rel)
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		if cfg.Version == 2 && cfg.Kind == KindDomain {
			return []Violation{{File: rel, Line: 1, Msg: fmt.Sprintf("域必须提供独立契约模块 %s/contract，请创建 contract/go.mod 并在该目录运行 GOWORK=off go mod tidy", cfg.Module)}}, nil
		}
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: 读取失败: %v", p, err)
	}
	f, err := modfile.Parse(rel, data, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: 解析失败: %v", p, err)
	}
	var vs = checkReplacements(rel, f, cfg)
	wantMod := ""
	if cfg.Module != "" {
		wantMod = cfg.Module + "/contract"
		gotMod := ""
		if f.Module != nil {
			gotMod = f.Module.Mod.Path
		}
		if gotMod != wantMod {
			vs = append(vs, Violation{
				File: rel,
				Line: 1,
				Msg:  fmt.Sprintf("contract 子模块 module 必须为 %s（当前为 %s）", wantMod, gotMod),
			})
		}
	}
	for _, r := range f.Require {
		mp := r.Mod.Path
		line := 0
		if r.Syntax != nil {
			line = r.Syntax.Start.Line
		}
		switch {
		case mp == "github.com/jackc/pgx" || strings.HasPrefix(mp, "github.com/jackc/pgx/"):
			vs = append(vs, Violation{
				File: rel,
				Line: line,
				Msg:  fmt.Sprintf("contract 子模块禁止 require pgx（%s，须零数据库驱动依赖）", mp),
			})
		case strings.HasPrefix(mp, "github.com/gin-gonic/"):
			vs = append(vs, Violation{
				File: rel,
				Line: line,
				Msg:  fmt.Sprintf("contract 子模块禁止 require gin（%s）", mp),
			})
		case cfg.Module != "" && mp == cfg.Module:
			vs = append(vs, Violation{
				File: rel,
				Line: line,
				Msg:  fmt.Sprintf("contract 子模块禁止反向 require 根域模块 %s（避免循环依赖）", mp),
			})
		case cfg.Project != nil && cfg.Project.Managed(mp) || cfg.Project == nil && strings.HasPrefix(mp, forgeplexPrefix):
			if cfg.Project != nil {
				if !cfg.Project.AllowsModule(mp, true) {
					vs = append(vs, Violation{File: rel, Line: line, Msg: fmt.Sprintf("contract 子模块禁止 require %s，请检查 .appkit.yml packages 中的契约来源", mp)})
				}
				continue
			}
			okSelfAllowed := allowed[mp] && mp != cfg.Module && mp != wantMod
			okPeerContract := isNestedContractModule(mp) && mp != wantMod
			if mp == "github.com/forgeplex/appkit" || okSelfAllowed || okPeerContract {
				continue
			}
			vs = append(vs, Violation{
				File: rel,
				Line: line,
				Msg:  fmt.Sprintf("contract 子模块禁止 require %s（仅允许 appkit 或契约模块）", mp),
			})
		}
	}
	return vs, nil
}

// A dependency cannot keep an approved package name while replacing its
// module with a sibling implementation. Local worktree replacements are
// observable by the independent protected comparison, never resolved here.
func checkReplacements(rel string, f *modfile.File, cfg *Config) []Violation {
	if cfg.Project == nil {
		return nil
	}
	var vs []Violation
	for _, r := range f.Replace {
		if r.New.Version == "" || r.New.Path == r.Old.Path {
			continue
		}
		if cfg.Project.Managed(r.New.Path) || cfg.Project.Managed(r.Old.Path) || cfg.Project.ContractModule(r.New.Path) != "" || cfg.Project.ContractModule(r.Old.Path) != "" {
			vs = append(vs, Violation{File: rel, Line: r.Syntax.Start.Line, Msg: fmt.Sprintf("禁止通过 replace 将 %s 改指向 %s，请使用已声明的同路径版本", r.Old.Path, r.New.Path)})
		}
	}
	return vs
}
