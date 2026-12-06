// Package baseline 冻结已有 lint 存量，使新债立刻变红。
//
// 为什么需要它：一个仓库第一次接入 appkit-lint 时通常带着上百条历史发现，
// 「全绿才能合并」等于逼团队在一次性大改和为规则开后门之间二选一。基线把
// 存量按条目登记下来，只放行登记过的诊断；新出现的诊断照旧失败。规则于是
// 对所有仓库立即生效，存量按正常节奏偿还。
//
// 条目键是 analyzer + 相对文件路径 + 消息 + 次数，**不含行号**：行号会被
// 无关改动整体推移，基线随之频繁失效，团队很快就会养成批量刷新的习惯，
// 棘轮形同虚设。同一条消息在一个文件里出现多次时按次数放行，超出的部分
// 仍然报错。
package baseline

import (
	"encoding/json"
	"fmt"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Entry 是一条被冻结的存量诊断。
type Entry struct {
	Analyzer string `json:"analyzer"`
	File     string `json:"file"`
	Message  string `json:"message"`
	Count    int    `json:"count"`
}

// key 是匹配键，刻意不含 Count：次数是额度而不是身份，
// 若把 Count 并进键，登记过的条目将永远匹配不上。
type key struct {
	Analyzer string
	File     string
	Message  string
}

// Baseline 是已加载的基线；零值表示空基线（一条也不放行）。
type Baseline struct {
	// root 用于把诊断的绝对路径转成相对路径，保证基线可跨机器使用。
	root     string
	entries  map[key]int
	consumed int
}

// Load 读取基线文件。文件不存在时返回空基线而不是错误：尚未生成基线的
// 仓库应当表现为「全部报告」，而不是让工具启动失败。
func Load(path, root string) (*Baseline, error) {
	// 诊断里是绝对路径。root 若保持相对形式（默认 "."），filepath.Rel 会
	// 直接报错，基线里的条目一条也匹配不上——表现为「基线形同虚设」。
	absRoot := root
	if root != "" {
		if a, err := filepath.Abs(root); err == nil {
			absRoot = a
		}
	}
	bl := &Baseline{root: absRoot, entries: make(map[key]int)}
	if path == "" {
		return bl, nil
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return bl, nil
		}
		return nil, err
	}
	defer f.Close()
	return bl, bl.loadFrom(f)
}

func (b *Baseline) loadFrom(r io.Reader) error {
	var entries []Entry
	if err := json.NewDecoder(r).Decode(&entries); err != nil {
		return fmt.Errorf("appkit-lint 基线解析失败: %w", err)
	}
	for _, e := range entries {
		if e.Count <= 0 {
			e.Count = 1
		}
		b.entries[key{Analyzer: e.Analyzer, File: e.File, Message: e.Message}] += e.Count
	}
	return nil
}

// Suppressed 报告一次诊断是否已被基线覆盖。命中时消耗一次额度，因此同一
// 文件里重复出现的同一消息只放行登记的条数。
func (b *Baseline) Suppressed(analyzer string, pos token.Position, message string) bool {
	if b == nil || len(b.entries) == 0 {
		return false
	}
	k := key{Analyzer: analyzer, File: b.rel(pos.Filename), Message: message}
	if left := b.entries[k]; left > 0 {
		b.entries[k] = left - 1
		b.consumed++
		return true
	}
	return false
}

// Consumed 返回已放行的诊断条数，供调用方提示还剩多少存量。
func (b *Baseline) Consumed() int {
	if b == nil {
		return 0
	}
	return b.consumed
}

// Total 返回基线登记的条目总条数。
func (b *Baseline) Total() int {
	if b == nil {
		return 0
	}
	n := 0
	for _, c := range b.entries {
		n += c
	}
	return n
}

// rel 把诊断文件名转成相对 root 的斜杠路径；转不了就原样返回。
func (b *Baseline) rel(filename string) string {
	if b.root == "" || filename == "" {
		return filepath.ToSlash(filename)
	}
	r, err := filepath.Rel(b.root, filename)
	if err != nil || strings.HasPrefix(r, "..") {
		return filepath.ToSlash(filename)
	}
	return filepath.ToSlash(r)
}
