package frameworkpin

import (
	"bytes"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/mod/modfile"
)

// Repin only replaces existing require tokens. Keep comments, spacing,
// indirect markers and all unrelated lines (including historical drift).
func Repin(data []byte, version string) ([]byte, map[string]string, error) {
	f, err := modfile.Parse("go.mod", data, nil)
	if err != nil || f.Module == nil || !Release(version) {
		return nil, nil, fmt.Errorf("无法解析模块或目标发行版本")
	}
	if len(f.Replace) > 0 || len(f.Exclude) > 0 {
		return nil, nil, fmt.Errorf("go.mod 含 replace 或 exclude，请先独立核对实际选版")
	}
	old := map[string]string{}
	out := bytes.Clone(data)
	// Work backwards so offsets still refer to the original file.
	for _, r := range slices.Backward(f.Require) {
		p, v := r.Mod.Path, r.Mod.Version
		if !Is(p) {
			continue
		}
		end := r.Syntax.End.Byte
		if old[p] != "" || !bytes.HasSuffix(data[:end], []byte(v)) {
			return nil, nil, fmt.Errorf("重复或无法精确定位的 require %s", p)
		}
		old[p] = v
		out = slices.Replace(out, end-len(v), end, []byte(version)...)
	}
	if len(old) == 0 {
		return nil, nil, fmt.Errorf("go.mod 未声明 AppKit 依赖")
	}
	return out, old, nil
}

// UpdateSums requires an unambiguous pair of existing checksums. Never
// silently repair a mismatch at the target version or run tidy on a checkout.
func (t Target) UpdateSums(data []byte, old map[string]string) ([]byte, error) {
	lines := strings.Split(string(data), "\n")
	seen := map[string]bool{}
	for i, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 || old[fields[0]] == "" {
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("go.sum 第 %d 行无效", i+1)
		}
		p := fields[0]
		v, isMod := strings.CutSuffix(fields[1], "/go.mod")
		if v != old[p] && v != t.Version {
			continue
		}
		key, sum := p, t.Modules[p].Zip
		suffix := ""
		if isMod {
			suffix = "/go.mod"
			key += suffix
			sum = t.Modules[p].Mod
		}
		if sum == "" || seen[key] || v != old[p] || v == t.Version && fields[2] != sum {
			return nil, fmt.Errorf("%s 目标校验和缺失、重复或冲突", key)
		}
		seen[key] = true
		if v != t.Version {
			lines[i] = p + " " + t.Version + suffix + " " + sum
		}
	}
	if len(seen) != 2*len(old) {
		return nil, fmt.Errorf("go.sum 缺少 AppKit 归档或 go.mod 校验和，请先检查原始依赖")
	}
	return []byte(strings.Join(lines, "\n")), nil
}
