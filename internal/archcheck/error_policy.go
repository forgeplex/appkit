package archcheck

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/workspace"
)

// ErrorBaselineFile is protected by the independent boundary comparison.
const ErrorBaselineFile = ".appkit-errors.json"

// Freeze a multiset, as for the lint baseline. Moving a line or translating a
// message must not change identity. A different declared HTTP status must.
type errorKey struct {
	File, Kind, Code string
	Status, Declared int
}

// A recorded zero is distinct from a missing or null status.
type errorEntry struct {
	File     string `json:"file"`
	Kind     string `json:"kind"`
	Code     string `json:"code"`
	Status   *int   `json:"status"`
	Declared int    `json:"declaredStatus,omitempty"`
	Count    int    `json:"count"`
}
type errorBaseline struct {
	Version int          `json:"version"`
	Entries []errorEntry `json:"entries"`
}

func confirmed(v Violation) (errorKey, bool) {
	d := v.ErrorCode
	if d == nil || d.Kind != "undeclared" && d.Kind != "status_mismatch" {
		return errorKey{}, false
	}
	return errorKey{v.File, d.Kind, d.Code, d.Status, d.DeclaredStatus}, true
}

// PreviewErrorBaseline requires an unfiltered strict run. It only renders
// a proposal. Neither the preview nor a normal check writes a baseline.
func PreviewErrorBaseline(out io.Writer, blocking []Violation) error {
	result := errorBaseline{Version: 1, Entries: []errorEntry{}}
	indices := map[errorKey]int{}
	for _, v := range blocking {
		key, ok := confirmed(v)
		if !ok || v.RuleID != ErrorCodes {
			return fmt.Errorf("无法生成错误码基线，请先修复 [%s] %s", v.RuleID, v.String())
		}
		if i, exists := indices[key]; exists {
			result.Entries[i].Count++
			continue
		}
		indices[key] = len(result.Entries)
		result.Entries = append(result.Entries, errorEntry{
			File: key.File, Kind: key.Kind, Code: key.Code,
			Status: &key.Status, Declared: key.Declared, Count: 1,
		})
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(result)
}

func readErrorBaseline(dir, domain string) (map[errorKey]int, error) {
	data, f, err := workspace.ReadFile(dir, ErrorBaselineFile, 4<<20)
	if err != nil || !f.Exists {
		return nil, fmt.Errorf("错误码基线缺失或不可读，请核对受审文件")
	}
	var base errorBaseline
	// v2 requires exact field names and rejects duplicate keys and invalid UTF-8.
	if jsonv2.Unmarshal(data, &base, jsonv2.RejectUnknownMembers(true)) != nil || base.Version != 1 || base.Entries == nil {
		return nil, fmt.Errorf("错误码基线格式或版本无效，请重新预览并审阅")
	}
	counts := map[errorKey]int{}
	for i, e := range base.Entries {
		if e.Status == nil {
			return nil, fmt.Errorf("错误码基线第 %d 项缺失 status", i+1)
		}
		key := errorKey{e.File, e.Kind, e.Code, *e.Status, e.Declared}
		validKind := e.Kind == "undeclared" && e.Declared == 0 || e.Kind == "status_mismatch" && e.Declared >= 400 && e.Declared < 600 && key.Status != e.Declared
		if !validKind || !fs.ValidPath(e.File) || !underDir(e.File, "internal/"+domain) || !strings.HasSuffix(e.File, ".go") ||
			!gen.ValidErrorCode(e.Code) || len(e.Code) > 128 || e.Count < 1 || counts[key] != 0 {
			return nil, fmt.Errorf("错误码基线第 %d 项无效或重复", i+1)
		}
		counts[key] = e.Count
	}
	return counts, nil
}

func (b *businessSources) applyErrorPolicy(dir string, p *manifest.Project, codes []Violation, hasCatalog bool) (blocking, advice []Violation) {
	if p.ErrorCodes == "" {
		return nil, codes
	}
	issue := func(file, kind, msg string) Violation {
		return Violation{File: file, Line: 1, Msg: msg, ErrorCode: &ErrorCodeDiagnostic{Kind: kind}}
	}
	var counts map[errorKey]int
	if p.ErrorCodes == "baseline" {
		var err error
		counts, err = readErrorBaseline(dir, p.Domain)
		if err != nil {
			blocking = append(blocking, issue(ErrorBaselineFile, "baseline_invalid", err.Error()))
		}
	}
	for _, file := range b.unreadable {
		blocking = append(blocking, issue(file, "scan_failed", "无法读取或解析业务源码，错误码检查未完成"))
	}
	if !hasCatalog && !slices.ContainsFunc(codes, func(v Violation) bool {
		return v.ErrorCode != nil && v.ErrorCode.Kind == "no_catalog"
	}) {
		advice = append(advice, issue("contract", "no_catalog", "未核验：本域没有可用的 errors 目录"))
	}
	for _, v := range codes {
		if key, ok := confirmed(v); ok {
			if counts[key] == 0 {
				blocking = append(blocking, v)
				continue
			}
			counts[key]--
			v.ErrorCode.Baselined = true
			v.Msg = "已登记存量：" + v.Msg
		}
		advice = append(advice, v)
	}
	return blocking, advice
}
