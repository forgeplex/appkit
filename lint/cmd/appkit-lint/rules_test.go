package main

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestReadmeMatchesRegistry(t *testing.T) {
	data, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile("^\\| `([a-z][a-z0-9]*)` \\|")
	names := make(map[string]bool)
	for line := range strings.SplitSeq(string(data), "\n") {
		m := table.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		if names[m[1]] {
			t.Errorf("README 重复记录 %s", m[1])
		}
		names[m[1]] = true
	}
	for _, a := range analyzers {
		if !names[a.Name] {
			t.Errorf("README 缺少已注册检查器 %s", a.Name)
		}
		delete(names, a.Name)
	}
	for name := range names {
		t.Errorf("README 引用了未注册的检查器 %s", name)
	}
}

// Only the checked README owns the rule table. In framework docs, cite a
// particular analyzer as `appkit-lint:<name>` instead of copying the rule list.
// This extra check only applies in a checkout with the framework module present.
func TestFrameworkRuleReferences(t *testing.T) {
	if _, err := os.Stat("../../../AGENTS.md"); os.IsNotExist(err) {
		t.Skip("standalone lint module")
	} else if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool)
	for _, a := range analyzers {
		names[a.Name] = true
	}
	for _, path := range []string{"../../../docs/DESIGN.md", "../../../internal/scaffold/templates/domain/AGENTS.md.tmpl"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		refs := regexp.MustCompile("`appkit-lint:([^`]+)`")
		for _, ref := range refs.FindAllStringSubmatch(string(data), -1) {
			if !names[ref[1]] {
				t.Errorf("%s 引用了未注册的检查器 %s", path, ref[1])
			}
		}
	}
}
