package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
)

type goEnvironment struct {
	Cache string `json:"GOMODCACHE"`
	Work  string `json:"GOWORK"`
}

type listedModule struct {
	Path, Version, GoMod string
	Main                 bool
	Replace              *listedModule
}

type moduleGraph struct {
	mode         string
	modules      map[string]*listedModule
	workReplaces []*modfile.Replace
	problem, fix string
}

// Respect the user's configured workspace and cache, but never auto-install a
// toolchain or inherit flags that run helpers or substitute another go.mod.
func moduleEnv(dir string) goEnvironment {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "env", "-json", "GOMODCACHE", "GOWORK")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOFLAGS=", "GOPROXY=off", "GOSUMDB=off", "GONOPROXY=none", "GOVCS=*:off")
	var env goEnvironment
	data, err := cmd.Output()
	if err != nil || json.Unmarshal(data, &env) != nil {
		return goEnvironment{}
	}
	return env
}

func resolveModules(dir string, mod *modfile.File, cache, workspace string) moduleGraph {
	graph := moduleGraph{mode: "standalone"}
	if workspace != "" {
		graph.mode = "workspace"
	}
	if !filepath.IsAbs(cache) {
		graph.problem, graph.fix = "本机 Go 环境不可用", "核对 go version 和 go env GOMODCACHE GOWORK"
		return graph
	}
	tmp, err := os.MkdirTemp("", "appkit-doctor-")
	if err != nil {
		graph.problem, graph.fix = "无法建立隔离目录", "检查临时目录的空间和访问权限"
		return graph
	}
	defer os.RemoveAll(tmp)
	runDir := filepath.Join(tmp, "root")
	work, mode := "off", "mod"
	if workspace == "" {
		err = copyModule(dir, runDir, mod)
	} else {
		work, mode = filepath.Join(tmp, "go.work"), "readonly"
		runDir, graph.workReplaces, err = copyWorkspace(dir, workspace, work)
	}
	if err != nil {
		graph.problem, graph.fix = "无法准备模块副本", "核对 go.mod、go.sum 及其本地替换路径"
		if workspace != "" {
			graph.problem, graph.fix = "go.work 不可解析或未包含此模块", "用 go work edit -json 核对 use、replace 和成员的 go.mod"
		}
		return graph
	}

	// Resolve on disposable metadata only. -mod=mod lets Go compute MVS for
	// a stale standalone require line without ever touching the real files.
	// A file-only proxy reads the local download cache; even Go's lock files
	// and checksums are confined to the disposable cache.
	proxy := url.URL{Scheme: "file", Path: filepath.ToSlash(filepath.Join(cache, "cache", "download"))}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-json", "-mod="+mode, "all")
	cmd.Dir = runDir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + tmp, "GOPATH=" + filepath.Join(tmp, "gopath"),
		"GOENV=off", "GOTOOLCHAIN=local", "GOWORK=" + work, "GOSUMDB=off", "GOVCS=*:off",
		"GOPROXY=" + strings.ReplaceAll(proxy.String(), ",", "%2C"),
		"GOMAXPROCS=" + os.Getenv("GOMAXPROCS"),
	}
	data, err := cmd.Output()
	if err != nil {
		graph.problem, graph.fix = resolutionFailure(err)
		return graph
	}
	graph.modules = make(map[string]*listedModule)
	dec := json.NewDecoder(bytes.NewReader(data))
	for dec.More() {
		var m listedModule
		if err := dec.Decode(&m); err != nil {
			graph.problem, graph.fix = "无法解析 Go 输出", "核对 go version 与 go list -m -json all"
			return graph
		}
		graph.modules[m.Path] = &m
	}
	if len(graph.modules) == 0 {
		graph.problem, graph.fix = "Go 没有返回模块图", "核对 go version 与 go list -m -json all"
	}
	return graph
}

// Go diagnostics may contain absolute paths, private module names and URLs.
// Use stderr only to pick a fixed explanation, never as report content.
func resolutionFailure(err error) (string, string) {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		message := string(exit.Stderr)
		switch {
		case strings.Contains(message, "requires go >="):
			return "本机 Go 版本不满足要求", "用 go version 核对本地工具链与 go.mod、go.work 要求，离线检查不会自动下载工具链"
		case strings.Contains(message, "(replaced by ") && strings.Contains(filepath.ToSlash(message), "/go.mod:"):
			// Go reports a missing relative directory and a missing go.mod
			// inside an existing directory as the same failed metadata read.
			return "本地替换目录或其 go.mod 不可用", "核对 go.mod 和 go.work 的 replace 路径、目录及模块文件"
		case strings.Contains(message, "replacement directory") || strings.Contains(message, "replacement module"):
			return "替换模块不可用", "核对 go.mod 和 go.work 的 replace 目标及对应 go.mod"
		case strings.Contains(message, "checksum mismatch") || strings.Contains(message, "missing go.sum entry"):
			return "模块校验和不一致或缺失", "核对 go.sum、go.work.sum 与可信模块缓存的一致性"
		case strings.Contains(message, "file://") && strings.Contains(message, "no such file or directory"):
			return "离线模块缓存缺少所需元数据", "用 go env GOMODCACHE 确认缓存位置，在获准的联网环境预填所需版本后重试"
		}
	}
	return "离线解析失败，无法核验实际选择", "核对本机 Go 版本、模块声明和缓存，在可信环境用 go list -m -json all 复查"
}

func absolute(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

func rebase(dir string, replacements []*modfile.Replace) {
	for _, r := range replacements {
		if r.New.Version == "" {
			tokens := r.Syntax.Token
			tokens[len(tokens)-1] = modfile.AutoQuote(absolute(dir, r.New.Path))
		}
	}
}

func copySum(from, to string) error {
	data, err := os.ReadFile(from)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0600)
}

func copyModule(dir, dest string, m *modfile.File) error {
	base, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	rebase(base, m.Replace)
	if err := os.Mkdir(dest, 0700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dest, "go.mod"), modfile.Format(m.Syntax), 0600); err != nil {
		return err
	}
	return copySum(filepath.Join(base, "go.sum"), filepath.Join(dest, "go.sum"))
}

// Copy every workspace member's module metadata. Rebase relative replacements
// against their original files. Never let Go update the user's go.work.sum.
func copyWorkspace(dir, file, dest string) (string, []*modfile.Replace, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return "", nil, err
	}
	work, err := modfile.ParseWork("go.work", data, nil)
	if err != nil {
		return "", nil, err
	}
	root, err := os.Stat(dir)
	if err != nil {
		return "", nil, err
	}
	base := filepath.Dir(file)
	rebase(base, work.Replace)
	var member string
	for i, use := range work.Use {
		original := absolute(base, use.Path)
		b, err := os.ReadFile(filepath.Join(original, "go.mod"))
		if err != nil {
			return "", nil, err
		}
		m, err := modfile.Parse("go.mod", b, nil)
		if err != nil {
			return "", nil, err
		}
		tmp := filepath.Join(filepath.Dir(dest), fmt.Sprintf("member%d", i))
		if err := copyModule(original, tmp, m); err != nil {
			return "", nil, err
		}
		if info, err := os.Stat(original); err == nil && os.SameFile(info, root) {
			member = tmp
		}
		tokens := use.Syntax.Token
		tokens[len(tokens)-1] = modfile.AutoQuote(tmp)
	}
	if member == "" {
		return "", nil, fmt.Errorf("missing workspace member")
	}
	if err := os.WriteFile(dest, modfile.Format(work.Syntax), 0600); err != nil {
		return "", nil, err
	}
	return member, work.Replace, copySum(file+".sum", dest+".sum")
}

// SelectedModule distinguishes a listed version from a module whose
// requirements the Go tool actually needed in the isolated build.
type SelectedModule struct {
	Version string
	Loaded  bool
}

// StandaloneModules resolves the build list on disposable metadata with
// the same offline Go tool and file proxy as doctor. A strict release check
// cannot attest local sources or substitute module identities.
func StandaloneModules(dir string, mod *modfile.File, cache string) (map[string]SelectedModule, error) {
	if len(mod.Replace) != 0 || len(mod.Exclude) != 0 {
		return nil, fmt.Errorf("严格检查不接受 replace 或 exclude，请使用发布版本")
	}
	graph := resolveModules(dir, mod, cache, "")
	if graph.problem != "" {
		return nil, fmt.Errorf("%s，%s", graph.problem, graph.fix)
	}
	selected := make(map[string]SelectedModule, len(graph.modules))
	for path, m := range graph.modules {
		if m.Main != (path == mod.Module.Mod.Path) || m.Replace != nil || !m.Main && m.Version == "" {
			return nil, fmt.Errorf("无法核验 %s 的选中版本", path)
		}
		selected[path] = SelectedModule{Version: m.Version, Loaded: m.GoMod != ""}
	}
	return selected, nil
}
