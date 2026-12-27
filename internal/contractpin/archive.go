// Package contractpin reads pinned contract sources as data. In particular,
// boundary comparisons may run with neither a Go tool nor network access.
package contractpin

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/forgeplex/appkit/internal/workspace"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
)

type Archive struct {
	Version, Sum string
	Files        map[string][]byte // paths relative to the module root
}

// Load uses the root go.mod and go.sum supplied by the same source snapshot.
// The cache root is selected by the environment of the protected job. Ignore
// checkout-local configuration, workspace overrides and user Go helper scripts.
func Load(mod, sums []byte, path string) (*Archive, error) {
	f, err := modfile.Parse("go.mod", mod, nil)
	if err != nil || f.Module == nil {
		return nil, errors.New("go.mod 无法解析")
	}
	var version string
	for _, r := range f.Require {
		if r.Mod.Path == path {
			if version != "" {
				return nil, fmt.Errorf("go.mod 对 %s 有重复的 require", path)
			}
			version = r.Mod.Version
		}
	}
	if version == "" || module.Check(path, version) != nil {
		return nil, fmt.Errorf("go.mod 未固定 %s", path)
	}
	for _, r := range f.Replace {
		if r.Old.Path == path {
			return nil, fmt.Errorf("go.mod 含 %s 的 replace，无法核验发布版本", path)
		}
	}
	for _, x := range f.Exclude {
		if x.Mod.Path == path && x.Mod.Version == version {
			return nil, fmt.Errorf("go.mod 已排除 %s@%s", path, version)
		}
	}
	return LoadVersion(sums, path, version)
}

// LoadVersion verifies the selected version supplied by an independent Go
// build list, which may differ from the minimum recorded in go.mod.
func LoadVersion(sums []byte, path, version string) (*Archive, error) {
	if module.Check(path, version) != nil {
		return nil, fmt.Errorf("无效模块 %s@%s", path, version)
	}
	sum, err := pinnedSum(sums, path, version)
	if err != nil {
		return nil, err
	}
	escaped, err := module.EscapePath(path)
	if err != nil {
		return nil, err
	}
	v, err := module.EscapeVersion(version)
	if err != nil {
		return nil, err
	}
	const limit = 64 << 20
	root := CacheRoot()
	if !filepath.IsAbs(root) {
		return nil, errors.New("需要绝对路径的本地契约缓存")
	}
	src, state, err := workspace.ReadFile(root, "cache/download/"+escaped+"/@v/"+v+".zip", limit)
	if err != nil || !state.Exists {
		return nil, fmt.Errorf("请在受信环境预填 %s@%s 的离线模块缓存", path, version)
	}
	prefix := path + "@" + version + "/"
	files, err := unpack(src, prefix, limit)
	if err != nil {
		return nil, fmt.Errorf("%s@%s 无法读取契约归档", path, version)
	}
	names := slices.Collect(maps.Keys(files))
	actual, err := dirhash.Hash1(names, func(name string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(files[name])), nil })
	if err != nil || actual != sum {
		return nil, fmt.Errorf("%s@%s 归档与 go.sum 不一致", path, version)
	}
	if modfile.ModulePath(files[prefix+"go.mod"]) != path {
		return nil, fmt.Errorf("%s@%s 归档的模块声明不匹配", path, version)
	}
	a := &Archive{Version: version, Sum: sum, Files: make(map[string][]byte, len(files))}
	for name, b := range files {
		a.Files[strings.TrimPrefix(name, prefix)] = b
	}
	return a, nil
}

func pinnedSum(sums []byte, path, version string) (string, error) {
	var sum string
	for line := range strings.Lines(string(sums)) {
		fields := strings.Fields(line)
		if len(fields) == 3 && fields[0] == path && fields[1] == version {
			if sum != "" && sum != fields[2] {
				return "", fmt.Errorf("go.sum 中 %s@%s 的摘要冲突", path, version)
			}
			sum = fields[2]
		}
	}
	if sum == "" {
		return "", fmt.Errorf("go.sum 缺少 %s@%s 的模块摘要", path, version)
	}
	return sum, nil
}

// VerifyGoMod checks the original project's metadata pin. Offline MVS may
// fill in missing sums on its disposable copy, unlike a readonly CI build.
func VerifyGoMod(sums []byte, path, version string, mod []byte) error {
	sum, err := pinnedSum(sums, path, version+"/go.mod")
	if err != nil {
		return err
	}
	actual, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(mod)), nil
	})
	if err != nil || actual != sum {
		return fmt.Errorf("%s@%s 的 go.mod 与 go.sum 不一致", path, version)
	}
	return nil
}

// CacheRoot locates the offline module cache used by all pin checks.
func CacheRoot() string {
	for _, env := range []string{"APPKIT_CONTRACT_CACHE", "GOMODCACHE"} {
		if dir := os.Getenv(env); dir != "" {
			return dir
		}
	}
	if dirs := filepath.SplitList(os.Getenv("GOPATH")); len(dirs) > 0 {
		return filepath.Join(dirs[0], "pkg", "mod")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "go", "pkg", "mod")
}

func unpack(src []byte, prefix string, remaining int64) (map[string][]byte, error) {
	r, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte)
	for _, entry := range r.File {
		rel, ok := strings.CutPrefix(entry.Name, prefix)
		if !ok || !fs.ValidPath(rel) || rel == "." || !entry.Mode().IsRegular() || entry.UncompressedSize64 > uint64(remaining) {
			return nil, fs.ErrInvalid
		}
		if _, ok := files[entry.Name]; ok {
			return nil, fs.ErrInvalid
		}
		rd, err := entry.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rd, remaining+1))
		rd.Close()
		remaining -= int64(len(data))
		if err != nil || remaining < 0 {
			return nil, fs.ErrInvalid
		}
		files[entry.Name] = data
	}
	return files, nil
}
