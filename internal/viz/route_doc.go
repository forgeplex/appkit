package viz

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	routeDirectiveRe = regexp.MustCompile(`^@route(?:\s+(.*))?$`)
	routeKeyValRe    = regexp.MustCompile(`^([a-zA-Z0-9_-]+)\s*:\s*(.*)$`)
	bracketEnumRe    = regexp.MustCompile(`\[([^\]]+)\]`)
)

type parsedRouteDoc struct {
	HasTag            bool
	Summary           string
	Description       string
	Tag               string
	Deprecated        string
	ReqType           string
	ResStatus         int
	ResType           string
	QueryOverrides    []RouteField
	EnumOverrides     map[string][]string
	UnknownDirectives []string
}

// parseRouteAnnotations parses @route comment directives from contiguous comment lines
// immediately above reg.Mount* and/or on the handler function doc.
func parseRouteAnnotations(lines []string) parsedRouteDoc {
	var doc parsedRouteDoc
	doc.EnumOverrides = map[string][]string{}

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		line = strings.TrimPrefix(line, "//")
		line = strings.TrimSpace(line)
		m := routeDirectiveRe.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		doc.HasTag = true
		rest := strings.TrimSpace(m[1])
		if rest == "" {
			continue
		}

		if kv := routeKeyValRe.FindStringSubmatch(rest); kv != nil {
			key := strings.ToLower(strings.TrimSpace(kv[1]))
			val := strings.TrimSpace(kv[2])
			switch key {
			case "summary":
				if doc.Summary == "" {
					doc.Summary = val
				}
			case "desc", "description":
				if doc.Description == "" {
					doc.Description = val
				} else if val != "" {
					doc.Description += " " + val
				}
			case "tag", "group":
				doc.Tag = val
			case "deprecated":
				if val == "" {
					val = "true"
				}
				doc.Deprecated = val
			case "req", "request":
				doc.ReqType = val
			case "res", "response":
				parts := strings.Fields(val)
				if len(parts) >= 2 {
					if code, err := strconv.Atoi(parts[0]); err == nil && code >= 100 && code <= 599 {
						doc.ResStatus = code
						doc.ResType = strings.Join(parts[1:], " ")
					} else {
						doc.ResType = val
					}
				} else if len(parts) == 1 {
					if code, err := strconv.Atoi(parts[0]); err == nil && code >= 100 && code <= 599 {
						doc.ResStatus = code
					} else {
						doc.ResType = parts[0]
					}
				}
			case "query":
				if qf, ok := parseQueryDirective(val); ok {
					doc.QueryOverrides = append(doc.QueryOverrides, qf)
				}
			case "enum":
				if field, vals, ok := parseEnumDirective(val); ok {
					doc.EnumOverrides[strings.ToLower(field)] = vals
				}
			default:
				doc.UnknownDirectives = append(doc.UnknownDirectives, key)
			}
		} else {
			// Shorthand: // @route 创建托管支付链接
			if doc.Summary == "" {
				doc.Summary = rest
			} else if doc.Description == "" {
				doc.Description = rest
			}
		}
	}
	return doc
}

// parseQueryDirective parses: <name> [type] [required|optional] [v1|v2] <doc...>
func parseQueryDirective(val string) (RouteField, bool) {
	var enums []string
	if m := bracketEnumRe.FindStringSubmatch(val); m != nil {
		for _, part := range strings.Split(m[1], "|") {
			if p := strings.TrimSpace(part); p != "" {
				enums = append(enums, p)
			}
		}
		val = strings.TrimSpace(strings.Replace(val, m[0], "", 1))
	}
	fields := strings.Fields(val)
	if len(fields) == 0 {
		return RouteField{}, false
	}
	rf := RouteField{
		Name:       fields[0],
		Type:       inferParamType(fields[0]),
		Required:   false,
		Optional:   true,
		EnumValues: enums,
	}
	var docParts []string
	for _, tok := range fields[1:] {
		lt := strings.ToLower(tok)
		switch lt {
		case "required", "req":
			rf.Required = true
			rf.Optional = false
		case "optional", "opt":
			rf.Required = false
			rf.Optional = true
		case "string", "int", "int64", "bool", "number", "decimal", "timestamp", "uuid":
			rf.Type = lt
		default:
			docParts = append(docParts, tok)
		}
	}
	rf.Doc = strings.Join(docParts, " ")
	return rf, true
}

// parseEnumDirective parses: <field_name> [v1|v2|v3]  OR  <field_name> v1,v2,v3
func parseEnumDirective(val string) (string, []string, bool) {
	var enums []string
	if m := bracketEnumRe.FindStringSubmatch(val); m != nil {
		for _, part := range strings.Split(m[1], "|") {
			if p := strings.TrimSpace(part); p != "" {
				enums = append(enums, p)
			}
		}
		field := strings.TrimSpace(strings.Replace(val, m[0], "", 1))
		if field != "" && len(enums) > 0 {
			return field, enums, true
		}
	}
	fields := strings.Fields(val)
	if len(fields) >= 2 {
		sep := "|"
		if strings.Contains(fields[1], ",") {
			sep = ","
		}
		for _, part := range strings.Split(fields[1], sep) {
			if p := strings.TrimSpace(part); p != "" {
				enums = append(enums, p)
			}
		}
		if len(enums) > 0 {
			return fields[0], enums, true
		}
	}
	return "", nil, false
}

// readLeadingComments returns contiguous // comment lines immediately preceding 1-based lineNum.
func readLeadingComments(absFile string, lineNum int, fileCache map[string][]string) []string {
	lines, ok := fileCache[absFile]
	if !ok {
		b, err := os.ReadFile(absFile)
		if err != nil {
			fileCache[absFile] = nil
			return nil
		}
		var all []string
		sc := bufio.NewScanner(bytes.NewReader(b))
		for sc.Scan() {
			all = append(all, sc.Text())
		}
		fileCache[absFile] = all
		lines = all
	}
	if lineNum <= 1 || lineNum > len(lines) {
		return nil
	}
	var collected []string
	for i := lineNum - 2; i >= 0; i-- {
		trimmed := strings.TrimSpace(lines[i])
		if strings.HasPrefix(trimmed, "//") {
			collected = append(collected, trimmed)
		} else {
			break
		}
	}
	// Reverse to top-down order
	for i, j := 0, len(collected)-1; i < j; i, j = i+1, j-1 {
		collected[i], collected[j] = collected[j], collected[i]
	}
	return collected
}

func isRouteDocExempt(r *RouteInfo) bool {
	if r.Security == "internal-service" {
		return true
	}
	if strings.HasSuffix(r.Pattern, "/ping") || strings.Contains(r.Handler, "ProbeHandler") || strings.Contains(r.Handler, "NewPingHandler") {
		return true
	}
	return false
}

// applyRouteDocAndLint parses @route annotations for a route, merges overrides into RouteSpec,
// builds an actionable stub if undocumented, and produces route-doc lint findings.
func applyRouteDocAndLint(
	repoDir string,
	r *RouteInfo,
	fd *funcDef,
	idx *httpCodeIndex,
	enums *enumIndex,
	contracts map[string]*ContractSpec,
	fileCache map[string][]string,
) {
	if r.Expose != "" {
		r.DocStatus = "exempt"
		return
	}
	// Collect comments from mount line first, then handler func doc
	var commentLines []string
	if r.declaredDoc != "" {
		for _, line := range strings.Split(r.declaredDoc, "\n") {
			commentLines = append(commentLines, "// @route "+line)
		}
	} else if r.File != "" && r.Line > 0 {
		commentLines = append(commentLines, readLeadingComments(filepath.Join(repoDir, r.File), r.Line, fileCache)...)
	}
	if fd != nil && fd.decl != nil && fd.decl.Doc != nil {
		for _, c := range fd.decl.Doc.List {
			commentLines = append(commentLines, c.Text)
		}
	}

	parsed := parseRouteAnnotations(commentLines)
	if parsed.HasTag {
		r.Summary = parsed.Summary
		r.Description = parsed.Description
		r.Tag = parsed.Tag
		r.Deprecated = parsed.Deprecated

		if r.Spec == nil {
			r.Spec = &RouteSpec{}
		}
	}
	if parsed.HasTag && r.Output == "" && len(r.Spec.Responses) == 0 {
		entityHint := inferEntityHint(extractHandlerFuncName(r.Handler), r.Pattern)

		// Apply explicit @route req: / res: overrides
		if parsed.ReqType != "" {
			if fields, ok := expandAnyTypeFields(parsed.ReqType, idx, enums, contracts, entityHint, true, r.Method == "PATCH", 0); ok {
				r.Spec.RequestType = parsed.ReqType
				r.Spec.RequestBody = fields
			} else {
				r.Spec.RequestType = parsed.ReqType
			}
		}
		if parsed.ResStatus > 0 {
			r.Spec.ResponseStatus = parsed.ResStatus
		}
		if parsed.ResType != "" {
			if fields, ok := expandAnyTypeFields(parsed.ResType, idx, enums, contracts, entityHint, false, false, 0); ok {
				r.Spec.ResponseType = parsed.ResType
				r.Spec.ResponseBody = fields
			} else {
				r.Spec.ResponseType = parsed.ResType
			}
		}
		// Apply explicit @route query: overrides
		for _, qf := range parsed.QueryOverrides {
			merged := false
			for i := range r.Spec.QueryParams {
				if r.Spec.QueryParams[i].Name == qf.Name {
					r.Spec.QueryParams[i].Type = qf.Type
					r.Spec.QueryParams[i].Required = qf.Required
					r.Spec.QueryParams[i].Optional = qf.Optional
					if len(qf.EnumValues) > 0 {
						r.Spec.QueryParams[i].EnumValues = qf.EnumValues
					}
					if qf.Doc != "" {
						r.Spec.QueryParams[i].Doc = qf.Doc
					}
					merged = true
					break
				}
			}
			if !merged {
				r.Spec.QueryParams = append(r.Spec.QueryParams, qf)
			}
		}
		// Apply explicit @route enum: overrides across Query, RequestBody, ResponseBody
		if len(parsed.EnumOverrides) > 0 {
			applyEnumOverrides(r.Spec.QueryParams, parsed.EnumOverrides)
			applyEnumOverrides(r.Spec.RequestBody, parsed.EnumOverrides)
			applyEnumOverrides(r.Spec.ResponseBody, parsed.EnumOverrides)
		}
	}

	// Preserve the path, request and documentation inferred from the existing
	// domain mount. Only the response comes from the verified contract.
	binding := r.declaredBinding
	protocol := binding != nil && binding.VerifiedModule != ""
	if protocol && len(binding.Responses) > 0 {
		if r.Spec == nil {
			r.Spec = &RouteSpec{}
		}
		setResponses(r.Spec, binding)
	}
	// Build a ready-to-paste @route comment stub for developer convenience
	if protocol {
		// The registry is generated. Never suggest pasting a comment into it.
		r.DocStub = ""
	} else {
		r.DocStub = buildRouteDocStub(r)
	}
	if r.Adapter != "" {
		r.DocStub = fmt.Sprintf("@doc %q", strings.TrimPrefix(strings.ReplaceAll(r.DocStub, "\n// @route ", "\n"), "// @route "))
	}

	// Evaluate lint rules
	routeLabel := fmt.Sprintf("%s %s", r.Method, r.Pattern)
	if r.Surface != "" {
		routeLabel = fmt.Sprintf("[%s] %s %s", r.Surface, r.Method, r.Pattern)
	}
	if isRouteDocExempt(r) {
		r.DocStatus = "exempt"
		return
	}

	hasError := false
	for _, bad := range parsed.UnknownDirectives {
		hasError = true
		r.DocIssues = append(r.DocIssues, RouteDocIssue{
			Severity: "error",
			Rule:     "route-doc-unknown-directive",
			File:     r.File,
			Line:     r.Line,
			Route:    routeLabel,
			Repo:     r.Repo,
			Message:  fmt.Sprintf("unknown @route directive %q (supported: summary, desc, tag, req, res, query, enum, deprecated)", bad),
		})
	}

	if !parsed.HasTag {
		message := fmt.Sprintf("route %s is missing a leading // @route <summary> comment above reg.Mount* or handler", routeLabel)
		if r.Adapter != "" {
			message = fmt.Sprintf("route %s is missing @doc in its HTTP declaration", routeLabel)
		}
		hasError = true
		r.DocStatus = "missing"
		r.DocIssues = append(r.DocIssues, RouteDocIssue{
			Severity: "error",
			Rule:     "route-doc-missing",
			File:     r.File,
			Line:     r.Line,
			Route:    routeLabel,
			Repo:     r.Repo,
			Message:  message,
		})
	} else if strings.TrimSpace(parsed.Summary) == "" {
		hasError = true
		r.DocStatus = "invalid"
		r.DocIssues = append(r.DocIssues, RouteDocIssue{
			Severity: "error",
			Rule:     "route-doc-summary-empty",
			File:     r.File,
			Line:     r.Line,
			Route:    routeLabel,
			Repo:     r.Repo,
			Message:  fmt.Sprintf("route %s has @route annotation but summary is empty", routeLabel),
		})
	} else if hasError {
		r.DocStatus = "invalid"
	} else {
		r.DocStatus = "ok"
	}

	// Advisory: non-DELETE / non-204 route has no detectable response type & no @route res:
	if r.Output == "" && (binding == nil || len(binding.Responses) == 0) && r.Method != "DELETE" && (r.Spec == nil || (r.Spec.ResponseStatus != 204 && len(r.Spec.ResponseBody) == 0 && r.Spec.ContractPkg == "")) {
		message := fmt.Sprintf("response schema not statically inferred for %s; consider adding // @route res: 200 <ResponseType>", routeLabel)
		if protocol {
			message = fmt.Sprintf("response schema not inferred for %s, declare returns in @protocol %s if applicable", routeLabel, binding.Group)
		} else if r.Adapter != "" {
			message = fmt.Sprintf("response schema not inferred for %s, declare returns in the HTTP DSL if applicable", routeLabel)
		}
		r.DocIssues = append(r.DocIssues, RouteDocIssue{
			Severity: "advisory",
			Rule:     "route-doc-untyped-response",
			File:     r.File,
			Line:     r.Line,
			Route:    routeLabel,
			Repo:     r.Repo,
			Message:  message,
		})
	}
}

func applyEnumOverrides(fields []RouteField, overrides map[string][]string) {
	for i := range fields {
		if vals, ok := overrides[strings.ToLower(fields[i].Name)]; ok && len(vals) > 0 {
			fields[i].EnumValues = vals
		}
		if len(fields[i].Children) > 0 {
			applyEnumOverrides(fields[i].Children, overrides)
		}
	}
}

func buildRouteDocStub(r *RouteInfo) string {
	var lines []string
	summary := r.Summary
	if summary == "" {
		fn := extractHandlerFuncName(r.Handler)
		fn = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSuffix(fn, "Handler"), "New"), "handle")
		if fn != "" {
			summary = fmt.Sprintf("%s (%s %s)", fn, r.Method, r.Pattern)
		} else {
			summary = fmt.Sprintf("Describe %s %s", r.Method, r.Pattern)
		}
	}
	lines = append(lines, "// @route "+summary)
	if r.Output == "" && r.Spec != nil && len(r.Spec.Responses) == 0 {
		if r.Spec.RequestType != "" && r.Spec.RequestType != "JSON Body" {
			lines = append(lines, "// @route req: "+r.Spec.RequestType)
		}
		if r.Spec.ResponseType != "" && r.Spec.ResponseType != "object" {
			st := r.Spec.ResponseStatus
			if st == 0 {
				st = 200
			}
			lines = append(lines, fmt.Sprintf("// @route res: %d %s", st, r.Spec.ResponseType))
		} else if r.Method != "DELETE" {
			lines = append(lines, "// @route res: 200 <ResponseStruct>")
		}
	}
	return strings.Join(lines, "\n")
}

func buildRouteDocLintReport(repos []RepoInfo) RouteDocLintReport {
	rep := RouteDocLintReport{Status: "not_applicable"}
	for _, repo := range repos {
		unresolved := 0
		if repo.Declarations != nil {
			if repo.Declarations.Error != "" {
				rep.Status = "unverified"
			}
			unresolved = repo.Declarations.UnresolvedSites
		}
		rep.UnresolvedSites += unresolved
		if len(repo.Routes) == 0 && unresolved == 0 {
			continue
		}
		rs := RepoDocLintSummary{
			Repo:   repo.Name,
			Domain: repo.Domain,
			Total:  len(repo.Routes), UnresolvedSites: unresolved,
		}
		for _, rt := range repo.Routes {
			rep.TotalRoutes++
			switch rt.DocStatus {
			case "ok":
				rep.DocumentedRoutes++
				rs.Documented++
			case "exempt":
				rep.ExemptRoutes++
				rs.Exempt++
			case "invalid":
				rep.InvalidRoutes++
				rs.Missing++
			default:
				rep.MissingRoutes++
				rs.Missing++
			}
			for _, iss := range rt.DocIssues {
				if iss.Severity == "error" {
					rs.Errors++
				} else {
					rs.Advisories++
				}
				rep.Issues = append(rep.Issues, iss)
			}
		}
		rep.ByRepo = append(rep.ByRepo, rs)
	}
	if rep.Status != "unverified" {
		switch {
		case rep.UnresolvedSites > 0 && rep.TotalRoutes == 0:
			rep.Status = "unresolved"
		case rep.UnresolvedSites > 0:
			rep.Status = "partial"
		case rep.TotalRoutes > 0:
			rep.Status = "resolved"
		}
	}
	checked := rep.TotalRoutes - rep.ExemptRoutes
	if checked > 0 {
		rep.CoveragePct = (rep.DocumentedRoutes * 100) / checked
	} else if rep.TotalRoutes > 0 && rep.UnresolvedSites == 0 {
		rep.CoveragePct = 100
	}
	return rep
}
