// appkit-lint-baseline 把 appkit-lint 的 JSON 输出折叠成基线文件。
//
// 典型用法（首次接入某仓库，或偿还完一批存量后收窄基线）：
//
//	go run github.com/forgeplex/appkit/lint/cmd/appkit-lint@VER -json ./... \
//	  | go run github.com/forgeplex/appkit/lint/cmd/appkit-lint-baseline@VER \
//	      -root . -o .appkit-lint-baseline.json
//
// 只登记，不判断：基线的价值在于把「存量」与「新债」分开，收紧与否由人决定。
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/forgeplex/appkit/lint/internal/baseline"
)

// diagnostic 对应 appkit-lint -json 输出里的单条诊断。
type diagnostic struct {
	Posn    string `json:"posn"`
	Message string `json:"message"`
}

func main() {
	root := flag.String("root", ".", "输出里的文件路径相对此目录")
	out := flag.String("o", ".appkit-lint-baseline.json", "输出文件；- 表示标准输出")
	flag.Parse()

	// 结构：{ "<package import path>": { "<analyzer>": [diagnostic...] } }
	var raw map[string]map[string][]diagnostic
	if err := json.NewDecoder(os.Stdin).Decode(&raw); err != nil {
		fmt.Fprintf(os.Stderr, "appkit-lint-baseline: 读取 appkit-lint -json 输出失败: %v\n", err)
		os.Exit(1)
	}

	// 诊断里是绝对路径，root 默认是 "."；不转成绝对路径就求不出相对路径，
	// 基线会把机器相关的绝对路径写进去，换台机器全部失配。
	absRoot, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "appkit-lint-baseline: 解析 root 失败: %v\n", err)
		os.Exit(1)
	}

	// appkit-lint -json 会把同一诊断按「包 + 包的测试变体」重复输出两次，
	// 文本模式自行去重。这里必须按 (analyzer, 位置, 消息) 先去重，否则基线
	// 里的次数会是实际的两倍，棘轮一开始就松了一档。
	seen := make(map[string]bool)
	counts := make(map[baseline.Entry]int)
	for _, byAnalyzer := range raw {
		for analyzer, diags := range byAnalyzer {
			for _, d := range diags {
				dedupe := analyzer + "\x00" + d.Posn + "\x00" + d.Message
				if seen[dedupe] {
					continue
				}
				seen[dedupe] = true
				file := strings.TrimSuffix(d.Posn, filepath.Ext(d.Posn))
				// posn 形如 /abs/path/file.go:12:34；逐段裁掉行、列、以及
				// Windows 盘符之外的冒号尾巴，只留文件名。
				if i := strings.LastIndex(d.Posn, ":"); i > 0 {
					file = d.Posn[:i]
				}
				if i := strings.LastIndex(file, ":"); i > 0 {
					file = file[:i]
				}
				rel, err := filepath.Rel(absRoot, file)
				if err != nil || strings.HasPrefix(rel, "..") {
					rel = file
				}
				counts[baseline.Entry{
					Analyzer: analyzer,
					File:     filepath.ToSlash(rel),
					Message:  d.Message,
				}]++
			}
		}
	}

	entries := make([]baseline.Entry, 0, len(counts))
	for e, n := range counts {
		e.Count = n
		entries = append(entries, e)
	}
	// 稳定输出：否则每次生成都有无意义 diff。
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Analyzer != b.Analyzer {
			return a.Analyzer < b.Analyzer
		}
		return a.Message < b.Message
	})

	body, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		fmt.Fprintf(os.Stderr, "appkit-lint-baseline: 编码失败: %v\n", err)
		os.Exit(1)
	}
	body = append(body, '\n')

	if *out == "-" {
		os.Stdout.Write(body)
		return
	}
	if err := os.WriteFile(*out, body, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "appkit-lint-baseline: 写入 %s 失败: %v\n", *out, err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "已写入 %s：%d 个条目，共 %d 条存量\n", *out, len(entries), total(entries))
}

func total(es []baseline.Entry) int {
	n := 0
	for _, e := range es {
		n += e.Count
	}
	return n
}
