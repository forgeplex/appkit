package viz

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var (
	validNewNameRe = regexp.MustCompile(`^[a-z][a-z0-9-]{1,32}$`)
	validSchemaRe  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	validGitRefRe  = regexp.MustCompile(`^[a-zA-Z0-9._/~^-]{1,120}$`)
)

func findGitRepoRoot(filePath string) (string, string, error) {
	dir := filepath.Dir(filePath)
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", "", fmt.Errorf("not inside a git repository: %s", strings.TrimSpace(string(out)))
	}
	top := strings.TrimSpace(string(out))
	rel, err := filepath.Rel(top, filePath)
	if err != nil {
		return "", "", err
	}
	return top, filepath.ToSlash(rel), nil
}

func ListContractGitRefs(workspaceRoot, relPath string) ContractRefsResponse {
	resp := ContractRefsResponse{RelPath: relPath}
	absPath, err := safeWorkspacePath(workspaceRoot, relPath)
	if err != nil {
		return resp
	}
	top, gitRel, err := findGitRepoRoot(absPath)
	if err != nil {
		return resp
	}
	resp.RepoDir = filepath.Base(top)

	seen := map[string]bool{}
	addRef := func(r string) {
		r = strings.TrimSpace(r)
		if r != "" && !seen[r] {
			seen[r] = true
			resp.Refs = append(resp.Refs, r)
		}
	}

	addRef("HEAD")
	// Recent tags
	if out, err := exec.Command("git", "-C", top, "tag", "--sort=-creatordate").Output(); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			if len(resp.Refs) >= 9 {
				break
			}
			addRef(line)
		}
	}
	// Recent commits touching this contract.yaml
	if out, err := exec.Command("git", "-C", top, "log", "-n", "6", "--format=%h", "--", gitRel).Output(); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
			addRef(line)
		}
	}
	return resp
}

func RunContractCompatCheck(ctx context.Context, workspaceRoot string, req ContractCheckRequest) ContractCheckResponse {
	resp := ContractCheckResponse{
		RelPath: req.RelPath,
		BaseRef: strings.TrimSpace(req.BaseRef),
	}
	if resp.BaseRef == "" {
		resp.BaseRef = "HEAD"
	}
	if !validGitRefRe.MatchString(resp.BaseRef) {
		resp.Error = "invalid git ref format"
		return resp
	}

	absPath, err := safeWorkspacePath(workspaceRoot, req.RelPath)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	top, gitRel, err := findGitRepoRoot(absPath)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}

	// Extract base YAML from git ref
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	gitCmd := exec.CommandContext(tctx, "git", "-C", top, "show", resp.BaseRef+":"+gitRel)
	baseBytes, gerr := gitCmd.CombinedOutput()
	if gerr != nil {
		resp.Error = fmt.Sprintf("file did not exist at %s (%s)", resp.BaseRef, strings.TrimSpace(string(baseBytes)))
		return resp
	}

	candBytes, rerr := os.ReadFile(absPath)
	if rerr != nil {
		resp.Error = fmt.Sprintf("read candidate contract: %v", rerr)
		return resp
	}

	// Compute unified diff between baseRef and current file
	diffLines, added, removed := computeUnifiedDiff(string(baseBytes), string(candBytes), 3)
	resp.DiffLines = diffLines
	resp.AddedLines = added
	resp.RemovedLines = removed

	// Write base YAML to temp file for `appkit contract-check`
	tmpDir, err := os.MkdirTemp("", "appkit-viz-cc-*")
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	defer os.RemoveAll(tmpDir)
	baseFile := filepath.Join(tmpDir, "base-contract.yaml")
	if err := os.WriteFile(baseFile, baseBytes, 0o600); err != nil {
		resp.Error = err.Error()
		return resp
	}

	ccCmd := exec.CommandContext(tctx, appkitBin(), "contract-check", "-base", baseFile, "-candidate", absPath)
	out, ccErr := ccCmd.CombinedOutput()
	resp.RawOutput = strings.TrimSpace(string(out))
	resp.ExitCode = exitCodeFromErr(ccErr)

	// Parse appkit contract-check JSON output
	rawJSON := resp.RawOutput
	if idx := strings.Index(rawJSON, "{"); idx >= 0 {
		rawJSON = rawJSON[idx:]
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err == nil {
		if okVal, ok := parsed["ok"].(bool); ok {
			resp.OK = okVal
		}
		// Extract issues from result/issues/breaking/error fields conservatively
		extractContractIssues(parsed, &resp.Issues)
	} else {
		resp.OK = (ccErr == nil)
	}

	if resp.OK {
		if added == 0 && removed == 0 {
			resp.Summary = "No changes vs " + resp.BaseRef
		} else {
			resp.Summary = fmt.Sprintf("Backward-compatible vs %s (+%d / -%d lines)", resp.BaseRef, added, removed)
		}
	} else {
		resp.Summary = fmt.Sprintf("Incompatible changes detected vs %s (%d issues)", resp.BaseRef, max(1, len(resp.Issues)))
	}
	return resp
}

func extractContractIssues(obj map[string]any, out *[]ContractIssue) {
	if errObj, ok := obj["error"].(map[string]any); ok {
		msg, _ := errObj["message"].(string)
		code, _ := errObj["code"].(string)
		if msg != "" {
			*out = append(*out, ContractIssue{Code: code, Message: msg})
		}
	}
	for _, key := range []string{"issues", "breaking", "incompatibilities", "changes"} {
		if arr, ok := obj[key].([]any); ok {
			for _, it := range arr {
				switch v := it.(type) {
				case string:
					*out = append(*out, ContractIssue{Message: v})
				case map[string]any:
					code, _ := v["code"].(string)
					if code == "" {
						code, _ = v["rule"].(string)
					}
					path, _ := v["path"].(string)
					if path == "" {
						path, _ = v["target"].(string)
					}
					msg, _ := v["message"].(string)
					if msg == "" {
						msg, _ = v["reason"].(string)
					}
					if msg == "" {
						b, _ := json.Marshal(v)
						msg = string(b)
					}
					*out = append(*out, ContractIssue{Code: code, Path: path, Message: msg})
				}
			}
		}
	}
	if resObj, ok := obj["result"].(map[string]any); ok {
		extractContractIssues(resObj, out)
	}
}

func RunPlanApply(ctx context.Context, repo RepoInfo, req PlanApplyRequest) PlanApplyResponse {
	resp := PlanApplyResponse{Repo: repo.Name}
	if strings.TrimSpace(req.PlanDigest) == "" || strings.TrimSpace(req.RawPlan) == "" {
		resp.Error = "missing planDigest or rawPlan"
		resp.Status = "failed"
		return resp
	}

	tmpDir, err := os.MkdirTemp("", "appkit-viz-apply-*")
	if err != nil {
		resp.Error = err.Error()
		resp.Status = "failed"
		return resp
	}
	defer os.RemoveAll(tmpDir)

	planFile := filepath.Join(tmpDir, "plan.json")
	if err := os.WriteFile(planFile, []byte(req.RawPlan), 0o600); err != nil {
		resp.Error = err.Error()
		resp.Status = "failed"
		return resp
	}

	tctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, appkitBin(), "apply", "-dir", repo.AbsPath, "-plan", planFile, "-digest", req.PlanDigest)
	out, err := cmd.CombinedOutput()
	resp.Output = strings.TrimSpace(string(out))
	resp.ExitCode = exitCodeFromErr(err)
	resp.OK = (err == nil)
	if err != nil {
		resp.Status = "failed"
		resp.Error = resp.Output
		return resp
	}
	if strings.Contains(strings.ToLower(resp.Output), "replayed") {
		resp.Status = "replayed"
	} else {
		resp.Status = "applied"
	}
	return resp
}

func RunPlanNewPreview(ctx context.Context, req PlanNewRequest) PlanNewResponse {
	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	if kind != "domain" && kind != "system" {
		kind = "domain"
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	resp := PlanNewResponse{Kind: kind, Name: name, Tenant: req.Tenant}
	if !validNewNameRe.MatchString(name) {
		resp.Error = "name must match ^[a-z][a-z0-9-]{1,32}$ (e.g. billing, loyalty)"
		return resp
	}

	tmpDir, err := os.MkdirTemp("", "appkit-viz-new-*")
	if err != nil {
		resp.Error = err.Error()
		return resp
	}
	defer os.RemoveAll(tmpDir)

	args := []string{"plan", "new", kind, name, "-dir", tmpDir, "-target", name}
	if kind == "domain" && req.Tenant {
		args = append(args, "-tenant")
	}
	resp.Command = "appkit " + strings.Join(args, " ")

	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, appkitBin(), args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		resp.Error = fmt.Sprintf("appkit plan new failed: %v\n%s", err, strings.TrimSpace(string(out)))
		return resp
	}

	raw := string(out)
	if idx := strings.Index(raw, "{"); idx > 0 {
		raw = raw[idx:]
	}
	var plan rawWorkspacePlan
	if err := json.Unmarshal([]byte(raw), &plan); err != nil {
		resp.Error = fmt.Sprintf("parse plan JSON: %v", err)
		return resp
	}
	resp.PlanDigest = plan.PlanDigest
	for _, ch := range plan.Changes {
		b, _ := base64.StdEncoding.DecodeString(ch.ContentBase64)
		resp.Files = append(resp.Files, ScaffoldedFile{
			Path:    ch.Path,
			Mode:    ch.Mode,
			Size:    len(b),
			Content: string(b),
		})
	}
	return resp
}

// RunRuntimeProbe safely probes a local or private-network AppKit instance's health/readiness & optional topology snapshot.
func RunRuntimeProbe(ctx context.Context, req RuntimeProbeRequest) RuntimeProbeResponse {
	base := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	resp := RuntimeProbeResponse{
		BaseURL:  base,
		ProbedAt: time.Now().UTC(),
	}
	if err := validatePrivateHTTPURL(base); err != nil {
		resp.Error = err.Error()
		return resp
	}

	client := &http.Client{Timeout: 5 * time.Second}
	resp.Liveness = probeEndpoint(ctx, client, base+"/healthz")
	resp.Readiness = probeEndpoint(ctx, client, base+"/readyz")

	topoPath := strings.TrimSpace(req.TopologyPath)
	if topoPath == "" {
		topoPath = "/_appkit/topology.json"
	}
	if !strings.HasPrefix(topoPath, "/") {
		topoPath = "/" + topoPath
	}
	topoRes := probeEndpoint(ctx, client, base+topoPath)
	if topoRes.OK && topoRes.Body != "" {
		var topo RuntimeTopology
		if err := json.Unmarshal([]byte(topoRes.Body), &topo); err == nil && (topo.Service != "" || len(topo.Modules) > 0) {
			resp.TopologyFound = true
			resp.Topology = &topo
		}
	}
	return resp
}

func validatePrivateHTTPURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid http(s) URL")
	}
	host := u.Hostname()
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("for SSRF safety, probe only accepts localhost, *.local, *.internal, or private/loopback IP addresses")
	}
	if ip.IsLoopback() || ip.IsPrivate() {
		return nil
	}
	return fmt.Errorf("refused non-private target IP %s (loopback/private network only)", ip.String())
}

func probeEndpoint(ctx context.Context, client *http.Client, targetURL string) ProbeEndpointRes {
	start := time.Now()
	res := ProbeEndpointRes{URL: targetURL}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	httpResp, err := client.Do(req)
	res.LatencyMs = time.Since(start).Milliseconds()
	if err != nil {
		res.Error = err.Error()
		return res
	}
	defer httpResp.Body.Close()

	res.StatusCode = httpResp.StatusCode
	res.OK = httpResp.StatusCode >= 200 && httpResp.StatusCode < 300
	bodyBytes, _ := io.ReadAll(io.LimitReader(httpResp.Body, 256*1024))
	res.Body = strings.TrimSpace(string(bodyBytes))
	var parsed map[string]any
	if json.Unmarshal(bodyBytes, &parsed) == nil {
		res.Checks = parsed
	}
	return res
}

func RunOutboxList(ctx context.Context, req OutboxListRequest) OutboxListResponse {
	schema := strings.TrimSpace(req.Schema)
	resp := OutboxListResponse{Schema: schema}
	if !validSchemaRe.MatchString(schema) {
		resp.Error = "invalid schema name"
		return resp
	}
	limit := req.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	args := []string{"outbox", "-schema", schema, "-limit", fmt.Sprintf("%d", limit)}
	if dsn := strings.TrimSpace(req.DSN); dsn != "" {
		args = append(args, "-dsn", dsn)
	}

	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, appkitBin(), args...)
	out, err := cmd.CombinedOutput()
	resp.Raw = strings.TrimSpace(string(out))
	resp.ExitCode = exitCodeFromErr(err)
	resp.OK = (err == nil)
	if err != nil {
		resp.Error = resp.Raw
		return resp
	}

	resp.Items = parseOutboxListOutput(resp.Raw)
	return resp
}

var outboxEventUUIDRe = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// parseOutboxListOutput parses the tabular output of `appkit outbox`, skipping the
// EVENT_ID header, empty/separator lines, warning banners, and trailing summary footer.
func parseOutboxListOutput(raw string) []OutboxDeadLetter {
	var items []OutboxDeadLetter
	for _, rawLine := range strings.Split(raw, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 3 || !outboxEventUUIDRe.MatchString(fields[0]) {
			continue
		}
		item := OutboxDeadLetter{
			ID:       fields[0],
			Topic:    fields[1],
			Attempts: fields[2],
			RawLine:  line,
		}
		// `appkit outbox` formats FailedAt with time.DateTime ("2006-01-02 15:04:05") -> 2 whitespace tokens.
		if len(fields) >= 5 && len(fields[3]) == 10 && strings.Count(fields[3], "-") == 2 && strings.Contains(fields[4], ":") {
			item.CreatedAt = fields[3] + " " + fields[4]
			if len(fields) >= 6 {
				item.LastError = strings.Join(fields[5:], " ")
			}
		} else if len(fields) >= 4 {
			item.LastError = strings.Join(fields[3:], " ")
		}
		items = append(items, item)
	}
	return items
}

func RunOutboxReplay(ctx context.Context, req OutboxReplayRequest) OutboxReplayResponse {
	schema := strings.TrimSpace(req.Schema)
	resp := OutboxReplayResponse{Schema: schema}
	if !validSchemaRe.MatchString(schema) {
		resp.Error = "invalid schema name"
		return resp
	}
	if !req.All && len(req.IDs) == 0 {
		resp.Error = "specify at least one event ID or set all=true"
		return resp
	}

	args := []string{"outbox", "-schema", schema}
	if dsn := strings.TrimSpace(req.DSN); dsn != "" {
		args = append(args, "-dsn", dsn)
	}
	if req.All {
		args = append(args, "-all")
	} else {
		for _, id := range req.IDs {
			id = strings.TrimSpace(id)
			if id != "" {
				args = append(args, id)
			}
		}
	}

	tctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, appkitBin(), args...)
	out, err := cmd.CombinedOutput()
	resp.Output = strings.TrimSpace(string(out))
	resp.ExitCode = exitCodeFromErr(err)
	resp.OK = (err == nil)
	if err != nil {
		resp.Error = resp.Output
	}
	return resp
}

func safeWorkspacePath(root, relPath string) (string, error) {
	cleaned := filepath.Clean(relPath)
	if filepath.IsAbs(cleaned) || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("path escapes workspace")
	}
	abs := filepath.Join(root, cleaned)
	absRoot, _ := filepath.Abs(root)
	if !strings.HasPrefix(abs, absRoot+string(filepath.Separator)) && abs != absRoot {
		return "", fmt.Errorf("path escapes workspace")
	}
	return abs, nil
}
