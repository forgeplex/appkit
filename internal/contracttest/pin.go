// Package contracttest materializes small offline module fixtures for assembly
// and independent checkout tests. It never writes the user's Go cache.
package contracttest

import (
	"archive/zip"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
)

// Pin creates a temporary offline cache and pins one module to dir/go.sum.
// Use the returned URL as GOPROXY to compile a consumer independently.
func Pin(t testing.TB, dir, path, version string, files map[string]string) string {
	t.Helper()
	return New(t).Pin(t, dir, path, version, files)
}

type Cache string

// New shares a cache across the two checkouts of a boundary test.
func New(t testing.TB) Cache {
	t.Helper()
	root := t.TempDir()
	t.Setenv("APPKIT_CONTRACT_CACHE", root)
	return Cache(root)
}

func (c Cache) Pin(t testing.TB, dir, path, version string, files map[string]string) string {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	escaped, err := module.EscapePath(path)
	check(err)
	v, err := module.EscapeVersion(version)
	check(err)
	root := filepath.Join(string(c), "cache", "download")
	file := filepath.Join(root, escaped, "@v", v)
	check(os.MkdirAll(filepath.Dir(file), 0700))
	src := maps.Clone(files)
	if _, ok := src["go.mod"]; !ok {
		src["go.mod"] = "module " + path + "\n\ngo 1.27.4\n"
	}
	check(os.WriteFile(file+".mod", []byte(src["go.mod"]), 0600))
	check(os.WriteFile(file+".info", []byte(fmt.Sprintf(`{"Version":%q,"Time":"2026-01-01T00:00:00Z"}`, version)), 0600))
	f, err := os.Create(file + ".zip")
	check(err)
	w := zip.NewWriter(f)
	for _, name := range slices.Sorted(maps.Keys(src)) {
		out, err := w.Create(path + "@" + version + "/" + name)
		check(err)
		_, err = out.Write([]byte(src[name]))
		check(err)
	}
	check(w.Close())
	check(f.Close())
	sum, err := dirhash.HashZip(file+".zip", dirhash.Hash1)
	check(err)
	modSum, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		return os.Open(file + ".mod")
	})
	check(err)
	lock, err := os.OpenFile(filepath.Join(dir, "go.sum"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	check(err)
	_, err = fmt.Fprintf(lock, "%s %s %s\n%s %s/go.mod %s\n", path, version, sum, path, version, modSum)
	check(err)
	check(lock.Close())
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(root)}).String()
}
