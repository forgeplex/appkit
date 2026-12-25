package viz

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

var findingLineRe = regexp.MustCompile(`^([^:\s]+):(\d+):\s*(?:\[([^\]]+)\]\s*)?(.+)$`)

func RunDoctor(ctx context.Context, root string) DoctorResponse {
	start := time.Now()
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	cmd := exec.CommandContext(tctx, appkitBin(), "doctor")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	exitCode := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return DoctorResponse{
		RanAt:      time.Now().UTC(),
		ExitCode:   exitCode,
		Output:     strings.TrimSpace(string(out)),
		DurationMs: time.Since(start).Milliseconds(),
	}
}

func RunWorkspaceChecks(ctx context.Context, repos []RepoInfo, filterRepo string) CheckReport {
	start := time.Now()
	var targets []RepoInfo
	for _, r := range repos {
		if filterRepo == "" || r.Name == filterRepo {
			targets = append(targets, r)
		}
	}

	results := make([]RepoCheckResult, len(targets))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup

	for i, r := range targets {
		wg.Add(1)
		go func(idx int, repo RepoInfo) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			results[idx] = runRepoCheck(ctx, repo)
		}(i, r)
	}
	wg.Wait()

	return CheckReport{
		RanAt:      time.Now().UTC(),
		DurationMs: time.Since(start).Milliseconds(),
		Results:    results,
	}
}

func runRepoCheck(ctx context.Context, repo RepoInfo) RepoCheckResult {
	start := time.Now()
	res := RepoCheckResult{
		Repo:   repo.Name,
		Domain: repo.Domain,
		Kind:   repo.Kind,
	}

	// Run appkit check
	cctx, cancel1 := context.WithTimeout(ctx, 30*time.Second)
	defer cancel1()
	checkCmd := exec.CommandContext(cctx, "appkit", "check")
	checkCmd.Dir = repo.AbsPath
	checkOut, checkErr := checkCmd.CombinedOutput()
	res.RawCheck = strings.TrimSpace(string(checkOut))
	res.CheckExitCode = exitCodeFromErr(checkErr)

	// Run appkit sync --check (only applies to domain repos; system repos do not materialize domain rulesets)
	if repo.Kind == "domain" {
		sctx, cancel2 := context.WithTimeout(ctx, 20*time.Second)
		defer cancel2()
		syncCmd := exec.CommandContext(sctx, "appkit", "sync", "--check")
		syncCmd.Dir = repo.AbsPath
		syncOut, syncErr := syncCmd.CombinedOutput()
		res.RawSync = strings.TrimSpace(string(syncOut))
		res.SyncExitCode = exitCodeFromErr(syncErr)
	}

	// Parse drift files from sync output
	driftSet := map[string]bool{}
	for _, rawLine := range strings.Split(res.RawSync, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if strings.HasPrefix(rawLine, "  ") && trimmed != "" {
			driftSet[trimmed] = true
			res.DriftFiles = append(res.DriftFiles, trimmed)
			res.Findings = append(res.Findings, CheckFinding{
				Severity: "drift",
				Rule:     "ruleset-drift",
				File:     strings.Split(trimmed, "（")[0],
				Message:  trimmed,
			})
		}
	}

	// Parse check findings
	hasBlockingError := false
	inDriftBlock := false
	for _, rawLine := range strings.Split(res.RawCheck, "\n") {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" {
			continue
		}
		if strings.Contains(trimmed, "规则集漂移") {
			inDriftBlock = true
			continue
		}
		if inDriftBlock && strings.HasPrefix(rawLine, "  ") {
			if !driftSet[trimmed] {
				driftSet[trimmed] = true
				res.DriftFiles = append(res.DriftFiles, trimmed)
				res.Findings = append(res.Findings, CheckFinding{
					Severity: "drift",
					Rule:     "ruleset-drift",
					File:     strings.Split(trimmed, "（")[0],
					Message:  trimmed,
				})
			}
			continue
		}
		inDriftBlock = false

		if m := findingLineRe.FindStringSubmatch(trimmed); len(m) == 5 {
			lineNum, _ := strconv.Atoi(m[2])
			rule := m[3]
			msg := m[4]
			sev := "error"
			if strings.Contains(msg, "建议，不阻断") || strings.Contains(msg, "advisory") {
				sev = "advisory"
			} else {
				hasBlockingError = true
			}
			if rule == "" {
				rule = "archcheck"
			}
			res.Findings = append(res.Findings, CheckFinding{
				Severity: sev,
				Rule:     rule,
				File:     m[1],
				Line:     lineNum,
				Message:  msg,
			})
			continue
		}

		// Other error lines from appkit check
		if strings.HasPrefix(trimmed, "appkit check:") || res.CheckExitCode != 0 {
			hasBlockingError = true
			res.Findings = append(res.Findings, CheckFinding{
				Severity: "error",
				Rule:     "appkit-check",
				Message:  trimmed,
			})
		}
	}

	// Determine status
	switch {
	case hasBlockingError || (res.CheckExitCode != 0 && len(res.DriftFiles) == 0):
		res.Status = "error"
	case len(res.DriftFiles) > 0 || res.SyncExitCode != 0:
		res.Status = "drift"
	case len(res.Findings) > 0:
		res.Status = "advisory"
	default:
		res.Status = "healthy"
	}

	res.DurationMs = time.Since(start).Milliseconds()
	return res
}

func exitCodeFromErr(err error) int {
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

type rawWorkspacePlan struct {
	APIVersion     string          `json:"apiVersion"`
	Kind           string          `json:"kind"`
	PlanDigest     string          `json:"planDigest"`
	SnapshotDigest string          `json:"snapshotDigest"`
	FinalDigest    string          `json:"finalDigest"`
	Changes        []rawPlanChange `json:"changes"`
}

type rawPlanChange struct {
	Path          string `json:"path"`
	Operation     string `json:"operation"`
	ContentDigest string `json:"contentDigest"`
	ContentBase64 string `json:"contentBase64"`
	Mode          string `json:"mode"`
	Before        *struct {
		Exists bool   `json:"exists"`
		Digest string `json:"digest"`
		Mode   string `json:"mode"`
	} `json:"before"`
}

func RunPlanSyncPreview(ctx context.Context, repo RepoInfo) PlanPreviewResponse {
	resp := PlanPreviewResponse{
		Repo:      repo.Name,
		RelPath:   repo.RelPath,
		Command:   fmt.Sprintf("appkit sync -dir %s -check", repo.AbsPath),
		ApplyHint: fmt.Sprintf("appkit sync -dir %s", repo.RelPath),
	}

	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(tctx, appkitBin(), "sync", "-dir", repo.AbsPath, "-check")
	out, err := cmd.CombinedOutput()
	if err == nil {
		return resp
	}
	msg := strings.TrimSpace(string(out))
	resp.PlanDigest = "sync"
	resp.RawPlan = msg
	resp.Changes = []PlanFileChange{{
		Path:      repo.RelPath,
		Operation: "update",
		DiffLines: []DiffLine{{Kind: "add", NewNum: 1, Text: msg}},
	}}
	return resp
}

// computeUnifiedDiff builds a clean line-level LCS diff with context lines.
func computeUnifiedDiff(oldText, newText string, contextLines int) ([]DiffLine, int, int) {
	oldLines := splitLines(oldText)
	newLines := splitLines(newText)

	// Guard against huge files for LCS DP memory
	if len(oldLines)*len(newLines) > 4_000_000 {
		var out []DiffLine
		for i, l := range oldLines {
			out = append(out, DiffLine{Kind: "del", OldNum: i + 1, Text: l})
		}
		for i, l := range newLines {
			out = append(out, DiffLine{Kind: "add", NewNum: i + 1, Text: l})
		}
		return out, len(newLines), len(oldLines)
	}

	m, n := len(oldLines), len(newLines)
	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if oldLines[i] == newLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	var all []DiffLine
	added, removed := 0, 0
	i, j := 0, 0
	for i < m || j < n {
		if i < m && j < n && oldLines[i] == newLines[j] {
			all = append(all, DiffLine{Kind: "ctx", OldNum: i + 1, NewNum: j + 1, Text: oldLines[i]})
			i++
			j++
		} else if j < n && (i == m || dp[i][j+1] >= dp[i+1][j]) {
			all = append(all, DiffLine{Kind: "add", NewNum: j + 1, Text: newLines[j]})
			added++
			j++
		} else {
			all = append(all, DiffLine{Kind: "del", OldNum: i + 1, Text: oldLines[i]})
			removed++
			i++
		}
	}

	// Keep only changed lines and contextLines around them.
	keep := make([]bool, len(all))
	for idx, dl := range all {
		if dl.Kind != "ctx" {
			lo := max(0, idx-contextLines)
			hi := min(len(all)-1, idx+contextLines)
			for k := lo; k <= hi; k++ {
				keep[k] = true
			}
		}
	}

	var out []DiffLine
	inGap := false
	for idx, dl := range all {
		if keep[idx] {
			if inGap {
				out = append(out, DiffLine{Kind: "hunk", Text: fmt.Sprintf("@@ -%d +%d @@", dl.OldNum, dl.NewNum)})
				inGap = false
			}
			out = append(out, dl)
		} else {
			if len(out) > 0 {
				inGap = true
			}
		}
	}
	return out, added, removed
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
