package baseline

import (
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// 基线放行登记过的诊断，未登记的新债照旧报出——棘轮的核心。
func TestSuppressedOnlyKnownEntries(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "bl.json", `[
	  {"analyzer":"moneyfloat","file":"internal/pay/a.go","message":"struct 字段使用 float64","count":2}
	]`)
	bl, err := Load(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	pos := token.Position{Filename: filepath.Join(dir, "internal/pay/a.go")}

	for i := 0; i < 2; i++ {
		if !bl.Suppressed("moneyfloat", pos, "struct 字段使用 float64") {
			t.Fatalf("第 %d 条存量应被放行", i+1)
		}
	}
	if bl.Suppressed("moneyfloat", pos, "struct 字段使用 float64") {
		t.Fatal("超出登记次数后必须报出，否则基线与放行无上限等价")
	}
	if bl.Suppressed("moneyfloat", pos, "另一种消息") {
		t.Fatal("未登记的消息不得放行")
	}
	if bl.Suppressed("decjson", pos, "struct 字段使用 float64") {
		t.Fatal("未登记的检查器不得放行")
	}
}

// 行号不入键：同一诊断换了行号仍应命中，否则基线会被无关改动打穿。
func TestSuppressedIgnoresLineNumbers(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "bl.json", `[
	  {"analyzer":"timenow","file":"internal/x/b.go","message":"禁止直接调用 time.Now()","count":1}
	]`)
	bl, err := Load(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []int{10, 999, 4242} {
		fresh, err := Load(p, dir)
		if err != nil {
			t.Fatal(err)
		}
		pos := token.Position{Filename: filepath.Join(dir, "internal/x/b.go"), Line: line}
		if !fresh.Suppressed("timenow", pos, "禁止直接调用 time.Now()") {
			t.Fatalf("行号 %d 时仍应命中基线", line)
		}
	}
	_ = bl
}

// 基线文件缺失时表现为空基线，而不是启动失败。
func TestMissingFileIsEmptyBaseline(t *testing.T) {
	dir := t.TempDir()
	bl, err := Load(filepath.Join(dir, "nope.json"), dir)
	if err != nil {
		t.Fatalf("缺失基线不应报错: %v", err)
	}
	if bl.Suppressed("moneyfloat", token.Position{Filename: "a.go"}, "x") {
		t.Fatal("空基线不得放行任何诊断")
	}
	if bl.Total() != 0 {
		t.Fatalf("空基线条目数应为 0，得到 %d", bl.Total())
	}
}

// 目录外的绝对路径不应被错误相对化。
func TestRelativePathFallback(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "bl.json", `[]`)
	bl, err := Load(p, dir)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(string(filepath.Separator), "other", "place", "c.go")
	got := bl.rel(outside)
	if strings.HasPrefix(got, "..") {
		t.Fatalf("目录外路径不应被相对化成 %q", got)
	}
}

func TestMalformedBaselineFailsLoudly(t *testing.T) {
	dir := t.TempDir()
	p := writeFile(t, dir, "bl.json", `{not json`)
	if _, err := Load(p, dir); err == nil {
		t.Fatal("基线格式错误必须报错，否则会静默变成空基线而放开全部检查")
	}
}
