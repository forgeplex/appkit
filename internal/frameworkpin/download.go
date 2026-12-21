package frameworkpin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/sumdb/dirhash"
)

// Download runs in an empty directory, outside the consumer's locks and
// module graph. Never pass subprocess diagnostics (which may contain secrets)
// into a plan or an error message.
func Download(ctx context.Context, version string, paths ...string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "appkit-module-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	args := []string{"mod", "download", "-json"}
	for _, p := range paths {
		args = append(args, p+"@"+version)
	}
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GO111MODULE=on", "GOTOOLCHAIN=local")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("go mod download AppKit %s: %w", version, err)
	}
	return out, nil
}

type Sums struct{ Zip, Mod string }
type Target struct {
	Version, Commit string
	Modules         map[string]Sums
}

var commitPattern = regexp.MustCompile("^[0-9a-f]{40}$")

// Resolve uses Go's configured module trust policy. Recompute the hashes
// from the cached archives too: go mod download may reuse a stale ziphash.
func Resolve(ctx context.Context, version string) (Target, error) {
	if !Release(version) {
		return Target{}, fmt.Errorf("需要正式版本 vX.Y.Z")
	}
	raw, err := Download(ctx, version, Paths(Root)...)
	if err != nil {
		return Target{}, err
	}
	return verifyDownloads(version, raw)
}

type downloadRecord struct {
	Path, Version, Sum, GoModSum, Zip, GoMod, Error string
	Replace                                         json.RawMessage
	Origin                                          struct{ Hash, Ref, URL, VCS string }
}

// WorkflowCommit is the shared origin check for rules sync and historical
// release comparison. Neither path needs checksums for editing go.sum.
func WorkflowCommit(version string, data []byte) (string, error) {
	var m downloadRecord
	if json.Unmarshal(data, &m) != nil || m.Path != Root || !m.validOrigin(version) {
		return "", fmt.Errorf("appkit %s 缺少可信的模块来源 commit", version)
	}
	return m.Origin.Hash, nil
}

func (m downloadRecord) validOrigin(version string) bool {
	o := m.Origin
	// Some Go proxies only provide the commit, without a ref or URL.
	tag := "refs/tags" + strings.TrimPrefix(m.Path, Root) + "/" + version
	return m.Error == "" && m.Replace == nil && m.Version == version && Is(m.Path) && commitPattern.MatchString(o.Hash) &&
		(o.Ref == "" || o.Ref == tag) && (o.URL == "" || strings.TrimSuffix(o.URL, ".git") == "https://"+Root) && (o.VCS == "" || o.VCS == "git")
}

func verifyDownloads(version string, raw []byte) (Target, error) {
	target := Target{Version: version, Modules: map[string]Sums{}}
	dec := json.NewDecoder(bytes.NewReader(raw))
	for {
		var m downloadRecord
		err := dec.Decode(&m)
		if err == io.EOF {
			break
		}
		if err != nil || !m.validOrigin(version) || target.Modules[m.Path].Zip != "" || target.Commit != "" && target.Commit != m.Origin.Hash {
			return Target{}, fmt.Errorf("AppKit %s 模块下载记录重复或来源不一致", version)
		}
		target.Commit = m.Origin.Hash
		zipSum, err := dirhash.HashZip(m.Zip, dirhash.Hash1)
		if err != nil || zipSum != m.Sum {
			return Target{}, fmt.Errorf("%s@%s 归档不可读或校验和不匹配", m.Path, version)
		}
		mod, err := os.ReadFile(m.GoMod)
		if err != nil || modfile.ModulePath(mod) != m.Path {
			return Target{}, fmt.Errorf("%s@%s 模块声明不可读或不匹配", m.Path, version)
		}
		modSum, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(mod)), nil })
		if err != nil || modSum != m.GoModSum {
			return Target{}, fmt.Errorf("%s@%s go.mod 校验和不匹配", m.Path, version)
		}
		target.Modules[m.Path] = Sums{Zip: zipSum, Mod: modSum}
	}
	if len(target.Modules) != len(Paths(Root)) {
		return Target{}, fmt.Errorf("AppKit %s 必须同时解析根、cache/redis 和 lint 模块", version)
	}
	return target, nil
}
