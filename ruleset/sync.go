package ruleset

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/forgeplex/appkit/internal/manifest"
)

// appConfigName 是各仓库的框架配置文件名。
const appConfigName = ".appkit.yml"

// AppConfig 是 .appkit.yml 中域规则的基本信息，完整声明交给 RenderApp。
type AppConfig struct {
	Version         int      `yaml:"version"`
	Kind            string   `yaml:"kind"` // domain
	Domain          string   `yaml:"domain"`
	Module          string   `yaml:"module"`
	Contracts       string   `yaml:"contracts"`
	AllowRequires   []string `yaml:"allowRequires"`
	BuiltinPackages bool     `yaml:"builtinPackages,omitempty"`
}

// LoadAppConfig 读取并校验 dir 下的 .appkit.yml。
func LoadAppConfig(dir string) (AppConfig, error) {
	path := filepath.Join(dir, appConfigName)
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return AppConfig{}, fmt.Errorf("%s 不存在（appkit sync 需在域仓库根目录运行）", path)
		}
		return AppConfig{}, fmt.Errorf("读取 %s: %w", path, err)
	}
	defer f.Close()

	return parseAppConfig(f, path)
}

// ParseAppConfig 解析并校验已经读入内存的 .appkit.yml，规则与 LoadAppConfig
// 相同。它不读取文件，供需要将校验结果绑定到同一份配置快照的调用方使用。
// 错误中的来源名为 .appkit.yml；文件路径信息由调用方补充。
func ParseAppConfig(data []byte) (AppConfig, error) {
	return parseAppConfig(bytes.NewReader(data), appConfigName)
}

func parseAppConfig(r io.Reader, path string) (AppConfig, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return AppConfig{}, err
	}
	p, err := manifest.ParseV2(data)
	if err != nil {
		return AppConfig{}, fmt.Errorf("%s: %w", path, err)
	}
	if p.Kind != "domain" {
		return AppConfig{}, fmt.Errorf("%s: 规则集物化仅适用于域仓库", path)
	}
	return AppConfig{Version: 2, Kind: p.Kind, Domain: p.Domain, Module: p.Module, BuiltinPackages: p.BuiltinPackages, Contracts: p.Contracts, AllowRequires: p.AllowRequires}, nil
}

// Sync 按 .appkit.yml 渲染规则集并写入 dir，返回写入的相对路径（有序）。
func Sync(dir, version string) ([]string, error) {
	workflowRef, err := ResolveWorkflowRef(version)
	if err != nil {
		return nil, err
	}
	return SyncPinned(dir, version, workflowRef)
}

// SyncPinned 与 Sync 相同，但使用调用者已解析并校验的完整 workflow commit。
// 它供脚手架在一次运行中复用解析结果，也让离线测试无需访问模块代理。
func SyncPinned(dir, version, workflowRef string) ([]string, error) {
	files, err := renderFor(dir, version, workflowRef)
	if err != nil {
		return nil, err
	}
	paths := sortedKeys(files)
	for _, rel := range paths {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			return nil, fmt.Errorf("创建目录 %s: %w", filepath.Dir(abs), err)
		}
		if err := os.WriteFile(abs, files[rel], 0o644); err != nil {
			return nil, fmt.Errorf("写入 %s: %w", abs, err)
		}
	}
	return paths, nil
}

// Check 比对渲染结果与磁盘内容，漂移则报错并列出文件。
func Check(dir, version string) error {
	workflowRef, err := ResolveWorkflowRef(version)
	if err != nil {
		return err
	}
	return CheckPinned(dir, version, workflowRef)
}

// CheckPinned 使用指定完整 commit 比对规则集。
func CheckPinned(dir, version, workflowRef string) error {
	files, err := renderFor(dir, version, workflowRef)
	if err != nil {
		return err
	}
	var drift []string
	for _, rel := range sortedKeys(files) {
		abs := filepath.Join(dir, filepath.FromSlash(rel))
		got, err := os.ReadFile(abs)
		switch {
		case errors.Is(err, os.ErrNotExist):
			drift = append(drift, rel+"（缺失）")
		case err != nil:
			return fmt.Errorf("读取 %s: %w", abs, err)
		case !bytes.Equal(got, files[rel]):
			drift = append(drift, rel+"（内容漂移）")
		}
	}
	if len(drift) > 0 {
		return fmt.Errorf("规则集漂移，请运行 appkit sync 刷新:\n  %s", strings.Join(drift, "\n  "))
	}
	return nil
}

func renderFor(dir, version, workflowRef string) (map[string][]byte, error) {
	data, err := os.ReadFile(filepath.Join(dir, appConfigName))
	if err != nil {
		return nil, err
	}
	return RenderApp(data, version, workflowRef)
}

// RenderApp applies the same parsed v2 package policy as appkit check.
func RenderApp(data []byte, version, workflowRef string) (map[string][]byte, error) {
	p, err := manifest.ParseV2(data)
	if err != nil {
		return nil, err
	}
	if p.Kind != "domain" {
		return nil, fmt.Errorf("规则集物化仅适用于域仓库")
	}
	return render(Config{Domain: p.Domain, Module: p.Module, BuiltinPackages: p.BuiltinPackages, Contracts: p.Contracts, Version: version, WorkflowRef: workflowRef}, p.LintAllow(), p.HasRemotes(), p)
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
