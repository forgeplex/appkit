package contractpin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/contracttest"
)

func TestOfflineArchive(t *testing.T) {
	const path = "example.org/Stock/contract"
	const mod = "module example.org/app\n"
	const pin = mod + "require " + path + " v1.0.0\n"
	const src = "package stock\n"
	dir := t.TempDir()
	cache := contracttest.New(t)
	cache.Pin(t, dir, path, "v1.0.0", map[string]string{"stock/api.go": src})
	sum, err := os.ReadFile(filepath.Join(dir, "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOMODCACHE", string(cache))
	t.Setenv("APPKIT_CONTRACT_CACHE", "")
	a, err := Load([]byte(pin), sum, path)
	if err != nil || a.Version != "v1.0.0" || string(a.Files["stock/api.go"]) != src || a.Sum != strings.Fields(string(sum))[2] {
		t.Fatal(a, err)
	}
	for _, tc := range []struct{ mod, sum, want string }{
		{mod, string(sum), "未固定"},
		{pin + "require " + path + " v1.0.0\n", string(sum), "重复"},
		{pin + "replace " + path + " => ./untrusted\n", string(sum), "replace"},
		{pin + "exclude " + path + " v1.0.0\n", string(sum), "排除"},
		{pin, path + " v1.0.0/go.mod h1:module-only\n", "缺少"},
		{pin, string(sum) + path + " v1.0.0 h1:other\n", "冲突"},
		{pin, path + " v1.0.0 h1:other\n", "不一致"},
	} {
		if a, err := Load([]byte(tc.mod), []byte(tc.sum), path); err == nil || a != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q; got %v, %v", tc.want, a, err)
		}
	}
	for _, tc := range []struct{ file, content, want string }{
		{"go.mod", "module example.org/other\n", "模块声明不匹配"},
		{"../escaped", src, "无法读取契约归档"},
	} {
		d := t.TempDir()
		contracttest.Pin(t, d, path, "v1.0.0", map[string]string{tc.file: tc.content})
		s, err := os.ReadFile(filepath.Join(d, "go.sum"))
		if err != nil {
			t.Fatal(err)
		}
		if a, err := Load([]byte(pin), s, path); err == nil || a != nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q; got %v, %v", tc.want, a, err)
		}
	}
	t.Setenv("APPKIT_CONTRACT_CACHE", "./candidate")
	if _, err := Load([]byte(pin), sum, path); err == nil || !strings.Contains(err.Error(), "绝对路径") {
		t.Fatal(err)
	}
	untrusted := t.TempDir()
	t.Setenv("APPKIT_CONTRACT_CACHE", untrusted)
	if err := os.Symlink(filepath.Join(string(cache), "cache"), filepath.Join(untrusted, "cache")); err != nil {
		t.Fatal(err)
	}
	if a, err := Load([]byte(pin), sum, path); err == nil || a != nil || !strings.Contains(err.Error(), "离线模块缓存") {
		t.Fatal(a, err)
	}
}
