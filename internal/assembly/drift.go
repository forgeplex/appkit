package assembly

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/gen"
	"github.com/forgeplex/appkit/internal/manifest"
	"github.com/forgeplex/appkit/internal/retention"
	"github.com/forgeplex/appkit/internal/workspace"
)

// DriftReport contains only diagnostics, never input or rendered file contents.
// Complete distinguishes a clean check from a failure to evaluate the project.
type DriftReport struct {
	Complete bool         `json:"complete"`
	Issues   []DriftIssue `json:"issues"`
	Error    string       `json:"error,omitempty"`
}

type DriftIssue struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Source  string `json:"source"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Next    string `json:"next"`
}

// driftReads is enabled only for the complete report. Failure to read an
// output or enumerate a directory of retired files leaves independent checks
// useful. Keep the original error and expose only a relative location.
type driftReads struct {
	name string
	err  error
}

func (r *driftReads) record(name string, err error) {
	if r.err == nil {
		r.name, r.err = name, err
	}
}

func (r *driftReads) outputDir(dir, name string) ([]os.DirEntry, error) {
	entries, err := os.ReadDir(filepath.Join(dir, name))
	if err == nil || os.IsNotExist(err) {
		return entries, nil
	}
	if r == nil {
		return nil, err
	}
	r.record(name, err)
	return entries, nil
}

// CheckDrift uses the same read lock, declarations, rendering and ownership
// checks as gen app -check. It does not prepare or apply a workspace patch.
func CheckDrift(ctx context.Context, dir string) (DriftReport, error) {
	r := DriftReport{Issues: []DriftIssue{}}
	source := declaration
	err := withProject(ctx, dir, func(p *manifest.Project, _ workspace.File) error {
		source = "受管项目"
		_, err := inspect(dir, p, &r)
		return err
	})
	r.Complete = err == nil
	if err != nil && r.Error == "" {
		r.Error = driftFailure(source, err)
	}
	slices.SortFunc(r.Issues, func(a, b DriftIssue) int {
		return cmp.Or(cmp.Compare(a.Path, b.Path), cmp.Compare(a.Line, b.Line), cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Message, b.Message))
	})
	return r, err
}

// Preserve the original error for the caller. Portable output may contain a
// declaration location and a cause, but never arbitrary parser text, absolute
// filesystem paths or the values of invalid configuration fields.
var driftLocation = regexp.MustCompile(`^(?:\.appkit\.yml|contract/(?:[a-zA-Z0-9_-]+/)?contract\.yaml|(?:contract|http)/[a-zA-Z0-9_-]+\.appkit|db/access\.yaml|internal/[a-z0-9]+/aggregate/[a-z0-9_]+/state\.yaml)(?::[0-9]+)?[: ]`)
var driftLine = regexp.MustCompile(`(?:yaml: |\n  )line ([0-9]+):`)

func driftFailure(source string, err error) string {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, fs.ErrNotExist, fs.ErrPermission, workspace.ErrRecovery, workspace.ErrSymlink, workspace.ErrInvalidPath, workspace.ErrChanged, workspace.ErrFileTooLarge, workspace.ErrLockUnsupported} {
		if errors.Is(err, cause) {
			return cause.Error()
		}
	}
	raw := err.Error()
	if loc := driftLocation.FindString(raw); loc != "" {
		source = strings.TrimRight(loc, ": ")
	}
	if line := driftLine.FindStringSubmatch(raw); len(line) > 0 {
		return source + ":" + line[1] + ": YAML 解析失败"
	}
	for _, reason := range []string{"缺少声明文件", "不能为空", "受管项目不支持符号链接", "missing state.yaml", "missing aggregate.go", "unexpected lifecycle adapter"} {
		if strings.HasSuffix(raw, reason) {
			return source + ": " + reason
		}
	}
	return source + ": 无法解析声明或核对生成归属，请在本机运行 appkit gen app -check 查看原始错误"
}

func (r *DriftReport) add(m model, name string, want, got []byte, exists bool) {
	d := DriftIssue{Path: name, Line: 1, Source: m.outputSource(name)}
	const regen = "核对声明后执行 appkit gen app"
	const review = "先备份并比对差异，确认归属后再处理，不要直接覆盖或删除"
	switch {
	case !exists:
		d.Kind, d.Message, d.Next = "missing", "缺少受管文件", regen
	case strings.HasSuffix(name, retention.MigrationSuffix):
		d.Kind, d.Message, d.Next = "different", "保留策略迁移内容不一致", "核对已应用的历史迁移，不要覆盖"
	case verifiedOutput(name, got):
		if want == nil {
			d.Kind, d.Message, d.Next = "retired", "当前声明已不再生成此文件", regen
		} else {
			d.Kind, d.Message, d.Next = "outdated", "生成摘要有效，内容与当前声明不一致", regen
		}
	case matchesRenderedStamp(name, want, got):
		d.Kind, d.Message, d.Next = "modified", "保留了当前生成摘要，正文已变动", review
	case bytes.Contains(firstLine(got), []byte("Code generated")):
		d.Kind, d.Message, d.Next = "different", "生成标记或摘要无法核验，变动原因未知", review
	default:
		d.Kind, d.Message, d.Next = "conflict", "受管路径已有文件，无法确认生成归属", review
	}
	r.Issues = append(r.Issues, d)
}

// GeneratedBody strips only an intact ownership stamp, using the same
// path rules as drift inspection. It does not establish generator freshness.
func GeneratedBody(name string, data []byte) []byte {
	if !verifiedOutput(name, data) {
		return data
	}
	_, tail, _ := bytes.Cut(data, []byte("\n"))
	_, body, _ := bytes.Cut(tail, []byte("\n"))
	return body
}

func verifiedOutput(name string, data []byte) bool {
	if key, ok := strings.CutPrefix(name, "contract/api/"); ok {
		return gen.IntactSDK(key, data)
	}
	return intact(name, data)
}

func firstLine(data []byte) []byte {
	line, _, _ := bytes.Cut(data, []byte("\n"))
	return line
}

// A generation comment alone is not evidence of an edit. Only attribute a
// body change to a known render when both header lines still match exactly.
func matchesRenderedStamp(name string, want, got []byte) bool {
	if want == nil || !verifiedOutput(name, want) {
		return false
	}
	_, tail, _ := bytes.Cut(want, []byte("\n"))
	_, body, _ := bytes.Cut(tail, []byte("\n"))
	return bytes.HasPrefix(got, want[:len(want)-len(body)])
}

func (m model) outputSource(name string) string {
	dir, base := path.Split(name)
	if strings.HasPrefix(name, "cmd/") {
		return declaration
	}
	if strings.HasPrefix(dir, "contract/") && dir != "contract/api/" && dir != "contract/catalog/" {
		return dir + "contract.yaml"
	}
	if strings.HasPrefix(base, "lifecycle.gen") {
		return dir + "state.yaml"
	}
	if strings.HasPrefix(name, "internal/postgres/lifecycle_") {
		aggregate := strings.TrimSuffix(strings.TrimPrefix(base, "lifecycle_"), ".gen.go")
		return "internal/" + m.Domain + "/aggregate/" + aggregate + "/state.yaml"
	}
	if dir == "gen/model/" || dir == "gen/infra/" {
		return "db/migrations"
	}
	merged := base == "ops.gen.go" || base == "dto.gen.go"
	if merged || operationFile.MatchString(base) || strings.HasPrefix(name, "contract/") || name == "api/http.gen.md" {
		for _, op := range m.Operations {
			if op.Declaration != nil && (dir != "gen/inbox/" || op.Inbox != "") && (merged || base == "op_"+strings.ToLower(op.Name)+".gen.go") {
				return op.Declaration.Location
			}
		}
		return m.contractSource()
	}
	return declaration
}

func (m model) contractSource() string {
	if len(m.packages.domain) == 0 {
		return APIFile
	}
	if m.localService {
		for source := range m.packages.domain {
			if path.Dir(source) == "contract" {
				return source
			}
		}
	}
	return strings.Join(slices.Sorted(maps.Keys(m.packages.domain)), ", ")
}
