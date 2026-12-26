package cli

import (
	"errors"
	"flag"

	"os"
	"regexp"
	"strings"
	"testing"
)

func readGuideFixture(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile("../../" + path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// This is a safe, static reference check, not execution of shell examples (they
// can write Git config, start services or require secrets). Keep covered
// commands as plain appkit/make invocations in fenced shell blocks.
func TestGuideCommandReferences(t *testing.T) {
	for _, doc := range []string{"docs/GUIDE.md", "docs/APPLICATIONS.md", "docs/agent/APPLICATIONS.md", "docs/agent/WORKFLOW.md", "skills/appkit/SKILL.md"} {
		t.Run(doc, func(t *testing.T) { checkGuide(t, doc) })
	}
}

func checkGuide(t *testing.T, doc string) {
	makeTargets := map[string]bool{}
	target := regexp.MustCompile(`(?m)^([a-z][a-z0-9-]*):(?:\s|$)`)
	for _, kind := range []string{"domain", "system"} {
		for _, m := range target.FindAllStringSubmatch(readGuideFixture(t, "internal/scaffold/templates/"+kind+"/Makefile.tmpl"), -1) {
			makeTargets[m[1]] = true
		}
	}
	// CLI subcommands with a second word. The top-level command is checked
	// against its actual registry; for these branches run only -h against real
	// handlers so misspellings cannot accidentally start a real operation.
	subcmds := map[string]bool{"gen": true, "new": true, "db-access": true}
	invocation := regexp.MustCompile(`^(?:[A-Za-z_][A-Za-z_0-9]*=\S+\s+)*(appkit|make)\s+([a-z][a-z0-9-]*)(?:\s+([a-z][a-z0-9-]*))?`)
	fence := regexp.MustCompile("^(`{3,})([a-z]*)$")
	fenceWidth, shell, checked := 0, false, 0
	for i, line := range strings.Split(readGuideFixture(t, doc), "\n") {
		line = strings.TrimSpace(line)
		if m := fence.FindStringSubmatch(line); m != nil {
			if fenceWidth == 0 {
				fenceWidth = len(m[1])
				shell = m[2] == "sh" || m[2] == "bash"
			} else if len(m[1]) >= fenceWidth && m[2] == "" {
				fenceWidth, shell = 0, false
			}
			continue
		}
		if !shell {
			continue
		}
		line, _, _ = strings.Cut(line, " #")
		for part := range strings.SplitSeq(line, "&&") {
			m := invocation.FindStringSubmatch(strings.TrimSpace(part))
			if m == nil {
				continue
			}
			checked++
			if m[1] == "make" {
				if !makeTargets[m[2]] {
					t.Errorf("%s:%d: 不存在的脚手架 make 目标 %s", doc, i+1, m[2])
				}
				continue
			}
			if _, ok := commands[m[2]]; !ok && m[2] != "version" && m[2] != "help" {
				t.Errorf("%s:%d: 未注册的 appkit 命令 %s", doc, i+1, m[2])
				continue
			}
			if subcmds[m[2]] && !guideSubcommand(m[2], m[3]) {
				t.Errorf("%s:%d: 未知子命令 appkit %s %s", doc, i+1, m[2], m[3])
			}
		}
	}
	if checked == 0 {
		t.Fatal("没有识别到 GUIDE 的命令，检查守卫失效")
	}
}

func guideSubcommand(command, sub string) bool {
	args := []string{sub, "-h"}
	if command == "new" {
		// runNew parses flags before switching on the scaffold kind. Check the
		// dispatch branch without invoking scaffolding by using the declared set.
		return sub == "domain" || sub == "system"
	}
	return errors.Is(commands[command].Run(args), flag.ErrHelp)
}
