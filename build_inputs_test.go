package appkit_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestBuildEntryPointsReferenceExistingDirs 守住「Makefile / CI 里的 cd <dir>
// 必须指向真实存在的目录」。
//
// 删掉一个嵌套 module（如已迁出的 natsbus/）时，最容易漏的不是代码，而是
// Makefile 与 workflow 里那句 `cd <dir> && go mod tidy`：代码编译全绿，
// 只有 CI 在 `cd: no such file or directory` 处红，且会跳过其后的扫描步骤。
// 这类残留无法被 go vet / gofmt 发现，只能靠扫文本。
func TestBuildEntryPointsReferenceExistingDirs(t *testing.T) {
	// 只认「cd 到仓库内相对路径」；$(VAR)、绝对路径、&& 链外的都跳过。
	cdPattern := regexp.MustCompile(`(?:^|[\s(&|])cd\s+([A-Za-z0-9_./-]+)`)

	for _, rel := range []string{"Makefile", ".github/workflows/ci.yml", ".github/workflows/domain-ci.yml"} {
		data, err := os.ReadFile(rel)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "#") {
				continue
			}
			for _, m := range cdPattern.FindAllStringSubmatch(line, -1) {
				dir := m[1]
				// . 与 .. 由各步骤自己的语义决定，且 Makefile 里常以子目录为 cwd。
				if dir == "." || dir == ".." || strings.HasPrefix(dir, "/") {
					continue
				}
				if _, statErr := os.Stat(filepath.FromSlash(dir)); statErr != nil {
					t.Errorf("%s:%d 引用不存在的目录 %q：%s\n（删除嵌套 module 后要同步清理这里的 cd；否则 CI 只会在该步骤红，并跳过后续扫描）",
						rel, i+1, dir, trimmed)
				}
			}
		}
	}
}
