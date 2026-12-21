// Command upgrade compares two published AppKit versions in scratch copies of
// one reviewed commit. It is a framework-maintainer tool, not a consumer step.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime"
	"slices"
	"time"

	"github.com/forgeplex/appkit/internal/frameworkpin"
)

type report struct {
	Commit, Input, Target, Go, PostgreSQL string
	Repository                            string
	Manifest                              int
	Original, Upgrade                     execution
	Files                                 []string
	Existing, Regressions, Unverified     []string
	Review                                []string
	Conditions                            []string
}

func (p *report) compare() {
	for k, v := range p.Original.Checks {
		if v.Status != "pass" {
			p.Existing = append(p.Existing, k+": "+v.Status)
		}
		for _, s := range v.Skipped {
			p.Existing = append(p.Existing, k+": skipped "+s)
		}
		if _, ok := p.Upgrade.Checks[k]; !ok {
			p.Unverified = append(p.Unverified, k+": missing upgrade result")
		}
	}
	for k, v := range p.Upgrade.Checks {
		base, exists := p.Original.Checks[k]
		if v.Status != "pass" {
			if v.Status == "fail" && (!exists || base.Status == "pass") {
				p.Regressions = append(p.Regressions, k)
			} else {
				p.Unverified = append(p.Unverified, k+": "+v.Status)
			}
		}
		for _, f := range v.Failed {
			if !slices.Contains(base.Failed, f) {
				p.Regressions = append(p.Regressions, k+": "+f)
			}
		}
		for _, s := range v.Skipped {
			p.Unverified = append(p.Unverified, k+": skipped "+s)
		}
	}
	slices.Sort(p.Existing)
	slices.Sort(p.Regressions)
	slices.Sort(p.Unverified)
	p.Review = []string{
		"API 影响只覆盖本仓已编译和测试的调用。按 Original、Upgrade 分开复核各模块及契约。",
		"配置与默认行为须对照发布说明。实际运行影响未知。",
		"核对 Files 中的依赖与生成物差异。文件计划另走 appkit plan，当前报告不能 apply。",
		"目标库结构与数据未知。单独演练追加迁移和恢复。",
	}
	if p.Manifest == 1 {
		p.Review = append(p.Review, "只记录旧提交的对照结果。升级前须迁移到 version: 2 并重新验收，报告不会代写声明或启动代码。")
	}
	p.Conditions = []string{"GOWORK=off", "GOTOOLCHAIN=local", "GOPROXY=file://<module-cache>/cache/download", "go build -mod=readonly ./...", "go test -mod=readonly -race -json -count=1 ./...", "fresh local PostgreSQL per test run", "go run " + appkit + "/cmd/appkit@<CLI> check"}
	if _, ok := p.Upgrade.Checks["sqlc"]; ok {
		p.Review = append(p.Review, "核对数据库域 Makefile 的 gen 目标和 sqlc.gen.sha256。旧版先在输入未改动时接管，再改查询。")
	}
}

func (r runner) compare(repo, commit, target string) (report, error) {
	p := report{Commit: commit, Target: target, Go: runtime.Version(), PostgreSQL: r.pg}
	if !frameworkpin.Release(target) {
		return p, fmt.Errorf("need a full released -to version")
	}
	for _, up := range []bool{false, true} {
		dir, err := os.MkdirTemp("", "appkit-version-*")
		if err != nil {
			return p, err
		}
		defer os.RemoveAll(dir)
		if err = checkout(r.ctx, repo, commit, dir); err != nil {
			return p, err
		}
		before, err := snapshot(dir)
		if err != nil {
			return p, err
		}
		cfg, err := readInput(dir)
		if err != nil {
			return p, err
		}
		mod, err := readModule(dir)
		if err != nil {
			return p, err
		}
		if !up {
			p.Repository = mod.Name
			p.Manifest = cfg.Version
			p.Input = before.Digest()
			p.Original, err = r.lane(dir, mod.AppKit, false, cfg)
			if err != nil {
				return p, err
			}
			if err = before.Verify(dir); err != nil {
				return p, err
			}
			continue
		}
		if p.Input != before.Digest() {
			return p, fmt.Errorf("input changed between runs")
		}
		p.Upgrade, err = r.lane(dir, target, true, cfg)
		if err != nil {
			return p, err
		}
		after, err := snapshot(dir)
		if err != nil {
			return p, err
		}
		p.Files = changes(before, after)
	}
	p.compare()
	return p, r.ctx.Err()
}

func execute() error {
	repo := flag.String("repo", "", "reviewed consumer checkout (read only)")
	commit := flag.String("commit", "", "full Git commit SHA")
	target := flag.String("to", "", "published AppKit version, e.g. v0.20.0")
	baseline := flag.String("verify", "", "only verify a previous plan's commit, version and file preconditions")
	flag.Parse()
	if *repo == "" || *commit == "" || !frameworkpin.Release(*target) || flag.NArg() != 0 {
		return fmt.Errorf("require -repo DIR -commit SHA -to vX.Y.Z")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if *baseline != "" {
		data, err := os.ReadFile(*baseline)
		if err != nil {
			return err
		}
		var p report
		if err = json.Unmarshal(data, &p); err != nil {
			return err
		}
		return verify(ctx, *repo, *commit, *target, p)
	}
	home, err := os.MkdirTemp("", "appkit-upgrade-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(home)
	r, err := newRunner(ctx, home)
	if err != nil {
		return err
	}
	p, err := r.compare(*repo, *commit, *target)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err = enc.Encode(p); err != nil {
		return err
	}
	if len(p.Regressions)+len(p.Existing)+len(p.Unverified) > 0 {
		return fmt.Errorf("review existing=%d regressions=%d unverified=%d", len(p.Existing), len(p.Regressions), len(p.Unverified))
	}
	return nil
}

func main() {
	if err := execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
