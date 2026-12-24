package frameworkpin

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/mod/sumdb/dirhash"
)

func TestRepinPreservesUnrelatedBytes(t *testing.T) {
	const before = "module example.com/client\n\nrequire (\n\t" + Root + " v0.1.0 // v0.1.0\n\t" + Root + "/cache/redis v0.1.0 // indirect\n\tother.test/example v0.1.0\n)\n"
	const v = "v0.10.11"
	got, old, err := Repin([]byte(before), v)
	want := strings.Replace(strings.Replace(before, Root+" v0.1.0", Root+" "+v, 1), "/redis v0.1.0", "/redis "+v, 1)
	if err != nil || string(got) != want || len(old) != 2 || old[Root] != "v0.1.0" {
		t.Fatalf("pin %s %v %v", got, old, err)
	}
	for _, input := range []string{before + "replace " + Root + " => ../local\n", before + "exclude " + Root + " v0.2.0\n", before + "require " + Root + " v0.1.0\n", "module example.com/client\n"} {
		if _, _, err := Repin([]byte(input), v); err == nil {
			t.Fatalf("accepted %q", input)
		}
	}
	for _, v := range []string{"", "v0.1", "v0.1.0-rc.1", "v0.1.0+meta"} {
		if Release(v) {
			t.Fatal(v)
		}
	}
}

func TestSumsRefuseAmbiguousOrInconsistentPairs(t *testing.T) {
	target := Target{Version: "v0.2.0", Modules: map[string]Sums{Root: {"h1:new", "h1:mod"}}}
	old := map[string]string{Root: "v0.1.0"}
	const history = Root + " v0.0.3/go.mod h1:historical\n"
	const archive = Root + " v0.1.0 h1:old\n"
	const mod = Root + " v0.1.0/go.mod h1:oldmod\n"
	const next = Root + " v0.2.0 h1:new\n"
	got, err := target.UpdateSums([]byte(history+archive+mod), old)
	if err != nil || string(got) != history+next+Root+" v0.2.0/go.mod h1:mod\n" {
		t.Fatalf("%q %v", got, err)
	}
	for _, input := range []string{archive, mod, archive + archive + mod, archive + mod + next, next + mod} {
		if _, err := target.UpdateSums([]byte(input), old); err == nil {
			t.Fatal(input)
		}
	}
	old[Root] = target.Version
	if again, err := target.UpdateSums(got, old); err != nil || !bytes.Equal(again, got) {
		t.Fatal(err)
	}
	if _, err := target.UpdateSums(bytes.Replace(got, []byte("h1:new"), []byte("h1:different"), 1), old); err == nil {
		t.Fatal("repaired conflicting checksum")
	}
}

func TestDownloadProof(t *testing.T) {
	const version = "v0.1.0"
	const hash = "0123456789012345678901234567890123456789"
	var records [][]byte
	for _, p := range Paths(Root) {
		dir := t.TempDir()
		file, mod := filepath.Join(dir, "release.zip"), filepath.Join(dir, "go.mod")
		b := []byte("module " + p + "\n")
		if err := os.WriteFile(mod, b, 0600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		z := zip.NewWriter(&buf)
		w, err := z.Create(p + "@" + version + "/go.mod")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(b); err != nil {
			t.Fatal(err)
		}
		if err = z.Close(); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(file, buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		sum, err := dirhash.HashZip(file, dirhash.Hash1)
		if err != nil {
			t.Fatal(err)
		}
		modSum, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) { return os.Open(mod) })
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"Path": p, "Version": version, "Zip": file, "GoMod": mod, "Sum": sum, "GoModSum": modSum, "Origin": map[string]string{"Hash": hash, "Ref": "refs/tags" + strings.TrimPrefix(p, Root) + "/" + version, "URL": "https://" + Root}})
		if err != nil {
			t.Fatal(err)
		}
		records = append(records, raw)
	}
	all := bytes.Join(records, []byte("\n"))
	target, err := verifyDownloads(version, all)
	if err != nil || target.Commit != hash || len(target.Modules) != 3 {
		t.Fatal(target, err)
	}
	for _, raw := range [][]byte{records[0], append(bytes.Clone(all), records[0]...), bytes.Replace(all, []byte(hash), bytes.Repeat([]byte("f"), 40), 1), bytes.Replace(all, []byte("refs/tags/"), []byte("refs/heads/"), 1), bytes.Replace(all, []byte("h1:"), []byte("h1:x"), 1), bytes.Replace(all, []byte(`"Sum":"`), []byte(`"Sum":"x`), 1)} {
		if _, err := verifyDownloads(version, raw); err == nil {
			t.Fatalf("invalid proof accepted")
		}
	}
}
