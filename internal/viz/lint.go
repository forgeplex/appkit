package viz

import (
	"bytes"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

type lineRange struct {
	start int
	end   int
}

type gitChangedRepo struct {
	files     map[string]bool
	untracked map[string]bool
	hunks     map[string][]lineRange
}

func (g *gitChangedRepo) hasLine(relFile string, line int) bool {
	if g == nil || relFile == "" {
		return false
	}
	if g.untracked[relFile] {
		return true
	}
	if line <= 0 {
		return g.files[relFile]
	}
	for _, r := range g.hunks[relFile] {
		if line >= r.start && line <= r.end {
			return true
		}
	}
	return false
}

var diffHunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// LintOptions controls filtering and scope for the unified workspace linter.
type LintOptions struct {
	Repos           []string // empty = all repos
	Categories      []string // empty = all ("permission", "rls", "route-doc")
	ChangedOnly     bool     // only report issues in git-modified/untracked files
	IncludeInfo     bool     // include "info" severity issues (e.g. perm-unused-declared)
	IncludeExternal bool     // include upstream ext:* advisory findings
}

// BuildUnifiedLintReport aggregates permission, RLS, and @route doc checks into one
// severity-tiered report designed for both CI and AI coding agents.
func BuildUnifiedLintReport(snap *WorkspaceSnapshot, opts LintOptions) UnifiedLintReport {
	rep := UnifiedLintReport{
		WorkspaceRoot: snap.RootPath,
		Scope:         describeLintScope(opts),
		Summary: UnifiedLintSummary{
			ByCategory: map[string]int{},
			ByRule:     map[string]int{},
		},
	}

	repoFilter := toSet(opts.Repos)
	catFilter := toSet(opts.Categories)
	allowCat := func(cat string) bool {
		if len(catFilter) == 0 {
			return true
		}
		if cat == "permission" && (catFilter["perm"] || catFilter["permissions"] || catFilter["auth"]) {
			return true
		}
		if cat == "auth" && (catFilter["permission"] || catFilter["perm"] || catFilter["permissions"] || catFilter["auth-scheme"]) {
			return true
		}
		if cat == "route-doc" && (catFilter["route"] || catFilter["routes"] || catFilter["doc"]) {
			return true
		}
		return catFilter[cat]
	}

	// Optional git-changed file & hunk filter per repo
	var changedByRepo map[string]*gitChangedRepo
	if opts.ChangedOnly {
		changedByRepo = map[string]*gitChangedRepo{}
		for _, r := range snap.Repos {
			if len(repoFilter) > 0 && !repoFilter[r.Name] && !repoFilter[r.Domain] {
				continue
			}
			ch := collectGitChangedRepo(r.AbsPath)
			if len(ch.files) > 0 {
				changedByRepo[r.Name] = ch
				rep.ChangedFiles += len(ch.files)
			}
		}
	}

	matchesScope := func(repoName, domain, relFile string, line int, severity string, isExt bool) bool {
		if isExt && !opts.IncludeExternal {
			return false
		}
		if len(repoFilter) > 0 && !repoFilter[repoName] && !repoFilter[domain] {
			return false
		}
		if opts.ChangedOnly {
			if isExt {
				return false
			}
			ch := changedByRepo[repoName]
			if ch == nil || len(ch.files) == 0 || relFile == "" {
				return false
			}
			norm := filepath.ToSlash(relFile)
			// For migration findings, match changes anywhere in the migration sequence.
			if norm == "migrations" || norm == "db/migrations" || strings.HasPrefix(norm, "db/migrations/") {
				for cf := range ch.files {
					if cf == norm || strings.HasPrefix(cf, "db/migrations/") {
						return true
					}
				}
				return false
			}
			if !ch.files[norm] {
				return false
			}
			// Keep file-level checking for error-level issues; use exact git diff hunk line filtering
			// for warnings/advisories so touching 1 line in a large route file does not spam legacy warnings.
			if severity == "error" || line <= 0 {
				return true
			}
			return ch.hasLine(norm, line)
		}
		return true
	}

	addIssue := func(iss UnifiedLintIssue) {
		if iss.Severity == "info" && !opts.IncludeInfo {
			rep.Summary.Infos++
			return
		}
		rep.Issues = append(rep.Issues, iss)
		rep.Summary.Total++
		rep.Summary.ByCategory[iss.Category]++
		rep.Summary.ByRule[iss.Rule]++
		switch iss.Severity {
		case "error":
			rep.Summary.Errors++
		case "warning":
			rep.Summary.Warnings++
		case "advisory":
			rep.Summary.Advisories++
		case "info":
			rep.Summary.Infos++
		}
	}

	// Per-project totals, never changed-line totals.
	if opts.ChangedOnly && catFilter["declaration"] {
		addIssue(UnifiedLintIssue{Category: "declaration", Rule: "declaration-scope", Severity: "error", Message: "declaration requires a full project scan without -changed"})
	} else if !opts.ChangedOnly && allowCat("declaration") {
		matched := map[string]bool{}
		for _, r := range snap.Repos {
			if len(repoFilter) > 0 && !repoFilter[r.Name] && !repoFilter[r.Domain] {
				continue
			}
			if r.Declarations == nil {
				continue
			}
			matched[r.Name] = true
			matched[r.Domain] = true
			rep.Declarations = append(rep.Declarations, *r.Declarations)
			if r.Declarations.Error != "" {
				addIssue(UnifiedLintIssue{Repo: r.Name, Domain: r.Domain, Category: "declaration", Rule: "declaration-invalid", Severity: "error", Message: r.Declarations.Error})
			}
		}
		if catFilter["declaration"] {
			if len(repoFilter) == 0 && len(rep.Declarations) == 0 {
				addIssue(UnifiedLintIssue{Category: "declaration", Rule: "declaration-empty", Severity: "error", Message: "no local projects discovered"})
			}
			for name := range repoFilter {
				if !matched[name] {
					addIssue(UnifiedLintIssue{Repo: name, Category: "declaration", Rule: "declaration-empty", Severity: "error", Message: "requested project not found"})
				}
			}
		}
	}
	// Build declared permission set (local + shared external domains)
	allDeclared := map[string]bool{}
	for _, r := range snap.Repos {
		for _, p := range r.Permissions {
			allDeclared[p.Code] = true
		}
	}
	for _, ext := range snap.ExternalDomains {
		for _, p := range ext.Permissions {
			allDeclared[p.Code] = true
		}
	}

	// 1. Permission consistency checks
	if allowCat("permission") {
		for _, r := range snap.Repos {
			pinned := map[string]bool{}
			for _, p := range r.ModulePermissions {
				pinned[p.Code] = true
			}
			for _, rt := range r.Routes {
				if rt.Permission == "" || allDeclared[rt.Permission] || pinned[rt.Permission] {
					continue
				}
				if !matchesScope(r.Name, rt.Domain, rt.File, rt.Line, "error", false) {
					continue
				}
				target := formatLintRouteTarget(rt)
				addIssue(UnifiedLintIssue{
					Severity: "error",
					Category: "permission",
					Rule:     "perm-undeclared-bound",
					Repo:     r.Name,
					Domain:   rt.Domain,
					File:     rt.File,
					Line:     rt.Line,
					Target:   target,
					Message:  fmt.Sprintf("route %s binds permission %q without a matching declaration in the scanned sources", target, rt.Permission),
					Fix:      "Check the permission in the operation declaration or protocolPermissions for custom protocols. Regenerate with make gen and verify the registered catalog.",
				})
			}

			// Local declared permissions with 0 HTTP routes bound -> info only
			for _, p := range r.Permissions {
				if p.BoundRoutes > 0 {
					continue
				}
				if !matchesScope(r.Name, r.Domain, "", 0, "info", false) {
					continue
				}
				addIssue(UnifiedLintIssue{
					Severity: "info",
					Category: "permission",
					Rule:     "perm-unused-declared",
					Repo:     r.Name,
					Domain:   r.Domain,
					Target:   p.Code,
					Message:  fmt.Sprintf("permission %q is declared in %s but not bound to any HTTP route", p.Code, r.Name),
					Fix:      fmt.Sprintf("Check whether %q is enforced in domain/RPC/BFF code or intentionally reserved; do NOT delete blindly.", p.Code),
				})
			}
		}
	}

	// 1b. AuthScheme & AuthPolicy consistency checks + suspicious MountPublic on /v1/*
	if allowCat("auth") || allowCat("permission") {
		declaredSchemes := map[string]bool{}
		declaredPolicies := map[string]bool{}
		for _, r := range snap.Repos {
			for _, sc := range r.AuthSchemes {
				declaredSchemes[sc.Name] = true
			}
			for _, pol := range r.AuthPolicies {
				declaredPolicies[pol.Scheme+"/"+pol.Code] = true
			}
		}
		for _, r := range snap.Repos {
			for _, rt := range r.Routes {
				target := formatLintRouteTarget(rt)
				// An imported protocol's scheme and policy are owned by the
				// linked domain. Registration is verified during preflight.
				if rt.Security == "api-auth" && rt.Expose == "" {
					if rt.AuthScheme != "" && !declaredSchemes[rt.AuthScheme] {
						if matchesScope(r.Name, rt.Domain, rt.File, rt.Line, "error", false) {
							addIssue(UnifiedLintIssue{
								Severity: "error",
								Category: "permission",
								Rule:     "auth-undeclared-scheme",
								Repo:     r.Name,
								Domain:   rt.Domain,
								File:     rt.File,
								Line:     rt.Line,
								Target:   target,
								Message:  fmt.Sprintf("route %s binds AuthScheme %q which is not declared via appkit.AuthSchemeDecl", target, rt.AuthScheme),
								Fix:      fmt.Sprintf("Declare reg.AuthScheme(appkit.AuthSchemeDecl{Name: %q, DisplayName: \"...\", Mechanism: \"...\"}, wrap) in Register.", rt.AuthScheme),
							})
						}
					} else if rt.AuthScheme != "" && rt.AuthPolicy != "" && !declaredPolicies[rt.AuthScheme+"/"+rt.AuthPolicy] {
						if matchesScope(r.Name, rt.Domain, rt.File, rt.Line, "error", false) {
							addIssue(UnifiedLintIssue{
								Severity: "error",
								Category: "permission",
								Rule:     "auth-undeclared-policy",
								Repo:     r.Name,
								Domain:   rt.Domain,
								File:     rt.File,
								Line:     rt.Line,
								Target:   target,
								Message:  fmt.Sprintf("route %s binds AuthPolicy (%q, %q) which is not declared via appkit.AuthPolicyDecl", target, rt.AuthScheme, rt.AuthPolicy),
								Fix:      fmt.Sprintf("Declare appkit.AuthPolicyDecl{Scheme: %q, Code: %q, Name: \"...\", Category: \"...\"} via reg.AuthPolicies(...).", rt.AuthScheme, rt.AuthPolicy),
							})
						}
					}
				}
				if rt.Security == "public" && strings.HasPrefix(rt.Pattern, "/v1/") && !strings.Contains(rt.Pattern, "/public/") && !strings.HasSuffix(rt.Pattern, "/ping") {
					if matchesScope(r.Name, rt.Domain, rt.File, rt.Line, "warning", false) {
						mountFix := "Review @public in the HTTP declaration and select @scheme if required."
						if rt.Expose != "" {
							mountFix = "Review the original domain protocol before selecting this binding."
						}
						if rt.Surface != "" {
							mountFix += fmt.Sprintf(" Check the target binding for surface %q.", rt.Surface)
						}
						addIssue(UnifiedLintIssue{
							Severity: "warning",
							Category: "permission",
							Rule:     "route-public-api-path",
							Repo:     r.Name,
							Domain:   rt.Domain,
							File:     rt.File,
							Line:     rt.Line,
							Target:   target,
							Message:  fmt.Sprintf("public route %s is on an external /v1/* API path. Review its access policy and audience.", target),
							Fix:      mountFix,
						})
					}
				}
			}
		}
	}

	// 2. Schema & RLS isolation checks
	if allowCat("rls") {
		for _, issue := range snap.RLSAudit {
			isExt := strings.HasPrefix(issue.Repo, "ext:")
			sev := "warning"
			if isExt {
				sev = "advisory"
			} else if !issue.EnableRLS {
				sev = "error"
			}
			if !matchesScope(issue.Repo, issue.Domain, issue.File, 0, sev, isExt) {
				continue
			}
			tableRef := issue.Table
			if issue.Schema != "" {
				tableRef = issue.Schema + "." + issue.Table
			}
			var rule, msg, fix string
			if isExt {
				if !issue.EnableRLS {
					rule = "rls-upstream-missing-enable"
					msg = fmt.Sprintf("upstream shared table %s has tenant_id without ENABLE ROW LEVEL SECURITY", tableRef)
				} else {
					rule = "rls-upstream-missing-force"
					msg = fmt.Sprintf("upstream shared table %s has ENABLE RLS without FORCE ROW LEVEL SECURITY", tableRef)
				}
				fix = fmt.Sprintf("Upstream dependency (%s); do not patch in local repo — track/fix in upstream domain repo.", issue.Repo)
			} else if !issue.EnableRLS {
				rule = "rls-missing-enable"
				msg = fmt.Sprintf("migration scan found tenant_id on %s without ENABLE ROW LEVEL SECURITY", tableRef)
				fix = "Verify the migration result in disposable PostgreSQL. If the gap is real, add a forward migration for ENABLE, FORCE and the tenant isolation policy. Run appkit schema -check and verify the policy under the service role."
			} else {
				rule = "rls-missing-force"
				msg = fmt.Sprintf("migration scan found ENABLE RLS on %s without FORCE ROW LEVEL SECURITY", tableRef)
				fix = "Verify the migration result in disposable PostgreSQL. If the gap is real, add a forward migration for FORCE ROW LEVEL SECURITY. Run appkit schema -check and verify the policy under the service role."
			}
			addIssue(UnifiedLintIssue{
				Severity: sev,
				Category: "rls",
				Rule:     rule,
				Repo:     issue.Repo,
				Domain:   issue.Domain,
				File:     issue.File,
				Target:   tableRef,
				Message:  msg,
				Fix:      fix,
				External: isExt,
			})
		}
	}

	// 3. @route documentation checks
	if allowCat("route-doc") {
		for _, r := range snap.Repos {
			for _, rt := range r.Routes {
				if len(rt.DocIssues) == 0 {
					continue
				}
				for _, di := range rt.DocIssues {
					sev := di.Severity
					fix := ""
					switch di.Rule {
					case "route-doc-missing":
						// Downgrade missing @route on legacy routes to warning so -fail-on error stays clean
						// while -changed -fail-on warning enforces it strictly on newly added/edited route lines.
						sev = "warning"
						fix = "Add above route mount or handler:\n" + rt.DocStub
					case "route-doc-summary-empty":
						sev = "error"
						fix = "Provide a concise summary after // @route, e.g.:\n" + rt.DocStub
					case "route-doc-unknown-directive":
						sev = "error"
						fix = "Use supported @route directives only: summary, desc, tag, req, res, query, enum, deprecated."
					case "route-doc-untyped-response":
						sev = "advisory"
						fix = fmt.Sprintf("Add // @route res: 200 <ResponseStruct> above %s %s, or return a named struct in writeJSON.", rt.Method, rt.Pattern)
					}
					if b := rt.declaredBinding; di.Rule == "route-doc-untyped-response" && b != nil {
						fix = "Declare returns in the HTTP DSL when the response can be described."
						if b.VerifiedModule != "" {
							fix = fmt.Sprintf("Declare returns in @protocol %s when applicable. Leave generated Go unchanged.", b.Group)
						}
					} else if rt.Adapter != "" {
						fix = "Review @doc in the HTTP declaration.\n" + rt.DocStub
					}
					if !matchesScope(r.Name, rt.Domain, di.File, di.Line, sev, false) {
						continue
					}
					addIssue(UnifiedLintIssue{
						Severity: sev,
						Category: "route-doc",
						Rule:     di.Rule,
						Repo:     r.Name,
						Domain:   rt.Domain,
						File:     di.File,
						Line:     di.Line,
						Target:   di.Route,
						Message:  di.Message,
						Fix:      fix,
					})
				}
			}
		}
	}

	sevRank := map[string]int{"error": 0, "warning": 1, "advisory": 2, "info": 3}
	sort.Slice(rep.Issues, func(i, j int) bool {
		a, b := rep.Issues[i], rep.Issues[j]
		if sevRank[a.Severity] != sevRank[b.Severity] {
			return sevRank[a.Severity] < sevRank[b.Severity]
		}
		if a.Repo != b.Repo {
			return a.Repo < b.Repo
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Rule < b.Rule
	})

	return rep
}

// ShouldFailLint returns true if the lint report exceeds the requested fail threshold.
func ShouldFailLint(rep UnifiedLintReport, failOn string) bool {
	switch strings.ToLower(strings.TrimSpace(failOn)) {
	case "error", "errors":
		return rep.Summary.Errors > 0
	case "warning", "warnings", "warn":
		return rep.Summary.Errors > 0 || rep.Summary.Warnings > 0
	default:
		return false
	}
}

// FormatUnifiedLintText formats the report into crisp, grep-friendly terminal text for humans and AI agents.
func FormatUnifiedLintText(rep UnifiedLintReport, showFix bool) string {
	var buf strings.Builder
	for _, iss := range rep.Issues {
		loc := iss.Repo
		if iss.File != "" {
			loc = iss.Repo + "/" + iss.File
			if iss.Line > 0 {
				loc = fmt.Sprintf("%s:%d", loc, iss.Line)
			}
		}
		fmt.Fprintf(&buf, "%s: [%s] [%s] %s\n", loc, strings.ToUpper(iss.Severity), iss.Rule, iss.Message)
		if showFix && iss.Fix != "" {
			for idx, fl := range strings.Split(iss.Fix, "\n") {
				if idx == 0 {
					fmt.Fprintf(&buf, "  fix: %s\n", fl)
				} else {
					fmt.Fprintf(&buf, "       %s\n", fl)
				}
			}
		}
	}
	fmt.Fprintf(&buf, "\nappkit-viz lint summary (scope=%s): errors=%d, warnings=%d, advisory=%d, info=%d\n",
		rep.Scope, rep.Summary.Errors, rep.Summary.Warnings, rep.Summary.Advisories, rep.Summary.Infos)
	for _, row := range rep.Declarations {
		if c := row.Counts; c != nil {
			fmt.Fprintf(&buf, "%s declarations: reads=%d writes=%d invocations=%d inboxes=%d adapter-groups=%d adapter-bindings=%d liveness-bindings=%d rpc-bindings=%d readiness-bindings=%d mount-candidates=%d\n", row.Repo, c.Reads, c.Writes, c.Invocations, c.Inboxes, c.AdapterGroups, c.AdapterBindings, c.LivenessBindings, c.RPCBindings, c.ReadinessBindings, len(row.MountCandidates))
			if showFix {
				for _, s := range row.MountCandidates {
					fmt.Fprintf(&buf, "  %s/%s:%d:%d [%s] %s\n", row.Repo, s.File, s.Line, s.Column, s.Call, s.Next)
				}
			}
		}
	}
	if len(rep.Summary.ByRule) > 0 {
		var rules []string
		for k := range rep.Summary.ByRule {
			rules = append(rules, k)
		}
		sort.Strings(rules)
		parts := make([]string, 0, len(rules))
		for _, r := range rules {
			parts = append(parts, fmt.Sprintf("%s=%d", r, rep.Summary.ByRule[r]))
		}
		fmt.Fprintf(&buf, "rules: %s\n", strings.Join(parts, ", "))
	}
	return buf.String()
}

func formatLintRouteTarget(rt RouteInfo) string {
	if rt.Surface != "" {
		return fmt.Sprintf("[%s] %s %s", rt.Surface, rt.Method, rt.Pattern)
	}
	return fmt.Sprintf("%s %s", rt.Method, rt.Pattern)
}

func describeLintScope(opts LintOptions) string {
	var parts []string
	if len(opts.Repos) > 0 {
		parts = append(parts, "repo:"+strings.Join(opts.Repos, ","))
	} else {
		parts = append(parts, "all-repos")
	}
	if opts.ChangedOnly {
		parts = append(parts, "git-changed(hunks)")
	}
	if len(opts.Categories) > 0 {
		parts = append(parts, "cat:"+strings.Join(opts.Categories, ","))
	}
	return strings.Join(parts, "+")
}

func toSet(items []string) map[string]bool {
	out := map[string]bool{}
	for _, it := range items {
		for _, p := range strings.Split(it, ",") {
			if s := strings.TrimSpace(p); s != "" {
				out[s] = true
			}
		}
	}
	return out
}

func collectGitChangedRepo(repoDir string) *gitChangedRepo {
	ch := &gitChangedRepo{
		files:     map[string]bool{},
		untracked: map[string]bool{},
		hunks:     map[string][]lineRange{},
	}
	if repoDir == "" {
		return ch
	}
	runGit := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		var stdout bytes.Buffer
		cmd.Stdout = &stdout
		if err := cmd.Run(); err != nil {
			return ""
		}
		return stdout.String()
	}

	// 1. Parse unstaged & staged unified diffs with 0 context lines for exact modified/added line numbers
	parseGitDiffHunks(runGit("diff", "-U0", "--no-color", "--diff-filter=ACMRTUXB"), ch)
	parseGitDiffHunks(runGit("diff", "--cached", "-U0", "--no-color", "--diff-filter=ACMRTUXB"), ch)

	// 2. Also record file names for files with pure deletions or mode-only changes
	for _, out := range []string{
		runGit("diff", "--name-only", "--diff-filter=ACMRTUXB"),
		runGit("diff", "--cached", "--name-only", "--diff-filter=ACMRTUXB"),
	} {
		for _, line := range strings.Split(out, "\n") {
			if f := strings.TrimSpace(line); f != "" {
				ch.files[filepath.ToSlash(f)] = true
			}
		}
	}

	// 3. Untracked non-ignored files -> every line is new
	for _, line := range strings.Split(runGit("ls-files", "--others", "--exclude-standard"), "\n") {
		if f := strings.TrimSpace(line); f != "" {
			norm := filepath.ToSlash(f)
			ch.files[norm] = true
			ch.untracked[norm] = true
		}
	}
	return ch
}

// parseGitDiffHunks extracts new-side added/modified line ranges from `git diff -U0` output.
func parseGitDiffHunks(diffText string, out *gitChangedRepo) {
	if diffText == "" || out == nil {
		return
	}
	curFile := ""
	for _, line := range strings.Split(diffText, "\n") {
		if strings.HasPrefix(line, "+++ ") {
			p := strings.TrimSpace(strings.TrimPrefix(line, "+++ "))
			if p == "/dev/null" {
				curFile = ""
				continue
			}
			// Handle quoted paths and standard b/ prefix
			p = strings.Trim(p, "\"")
			p = strings.TrimPrefix(p, "b/")
			curFile = filepath.ToSlash(p)
			if curFile != "" {
				out.files[curFile] = true
			}
			continue
		}
		if curFile == "" || !strings.HasPrefix(line, "@@ ") {
			continue
		}
		m := diffHunkRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		start, err := strconv.Atoi(m[1])
		if err != nil || start <= 0 {
			continue
		}
		count := 1
		if m[2] != "" {
			if c, err := strconv.Atoi(m[2]); err == nil {
				count = c
			}
		}
		if count <= 0 {
			// Pure deletion hunk (+start,0): no new/modified lines on the new side
			continue
		}
		out.hunks[curFile] = append(out.hunks[curFile], lineRange{
			start: start,
			end:   start + count - 1,
		})
	}
}
