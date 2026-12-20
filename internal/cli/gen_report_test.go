package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/scaffold"
)

func TestGenerationReport(t *testing.T) {
	dir := t.TempDir()
	if err := scaffold.Domain(scaffold.Options{Name: "catalog", Dir: dir, WorkflowRef: agentWorkflowRef, NoDatabase: true}, nil); err != nil {
		t.Fatal(err)
	}
	run := func(format string, clean bool) string {
		t.Helper()
		var buf bytes.Buffer
		err := reportGeneration(t.Context(), dir, format, &buf)
		if (err == nil) != clean {
			t.Fatalf("unexpected status for %s: %v %s", format, err, buf.String())
		}
		return buf.String()
	}
	if got := run("json", true); got != "{\"complete\":true,\"issues\":[]}\n" {
		t.Fatal(got)
	}
	for _, file := range []string{"internal/module/module.go", "internal/http/handler.go"} {
		if err := os.Remove(filepath.Join(dir, file)); err != nil {
			t.Fatal(err)
		}
	}
	before := expandedCLIContents(t, dir)
	first := run("json", false)
	var report assembly.DriftReport
	if err := json.Unmarshal([]byte(first), &report); err != nil || !report.Complete || len(report.Issues) != 2 {
		t.Fatalf("bad JSON %v: %s", err, first)
	}
	var want strings.Builder
	for _, d := range report.Issues {
		fmt.Fprintf(&want, "%s:%d [%s] %s（来源 %s）\n  %s\n", d.Path, d.Line, d.Kind, d.Message, d.Source, d.Next)
	}
	want.WriteString("检查完成，共 2 项差异\n")
	if got := run("text", false); got != want.String() || first != run("json", false) || got != run("text", false) {
		t.Fatalf("reports diverged: %s / %s", first, got)
	}
	args := []string{"app", "-dir", dir}
	if err := runGen(append(args, "-check")); err == nil || !strings.Contains(err.Error(), "缺失") || strings.Contains(err.Error(), "2 项") {
		t.Fatalf("default changed: %v", err)
	}
	for _, suffix := range [][]string{
		{"-report", "json"}, {"-report", ""}, {"-check", "-report", "other"}, {"-check", "-report", "json", "-fmt"}, {"-check", "-report", "text", "-migrate", "candidate"}, {"-check", "-report", "json", "-apply", "digest"}, {"-report", "text", "-check=false"},
	} {
		if err := runGen(append(args, suffix...)); err == nil {
			t.Fatalf("accepted %v", suffix)
		}
	}
	if code := Main([]string{"gen", "app", "-dir", dir, "-check", "-report", "json"}); code != 1 {
		t.Fatalf("drift exit %d", code)
	}
	if !maps.Equal(before, expandedCLIContents(t, dir)) {
		t.Fatal("check changed the workspace")
	}
	if err := runGen(args); err != nil {
		t.Fatal(err)
	}
	if code := Main([]string{"gen", "app", "-dir", dir, "-check", "-report", "text"}); code != 0 {
		t.Fatalf("clean exit %d", code)
	}
	if err := runGen(append(args, "-check")); err != nil {
		t.Fatal(err)
	}
}

func TestGenerationReportPrivacy(t *testing.T) {
	dir := t.TempDir()
	if err := scaffold.Domain(scaffold.Options{Name: "catalog", Dir: dir, WorkflowRef: agentWorkflowRef, NoDatabase: true}, nil); err != nil {
		t.Fatal(err)
	}
	check := func(root string, complete bool) {
		t.Helper()
		for _, format := range []string{"text", "json"} {
			var buf bytes.Buffer
			err := reportGeneration(t.Context(), root, format, &buf)
			if err == nil {
				t.Fatalf("expected failure: %s", buf.String())
			}
			for _, secret := range []string{dir, "private.invalid", "VALUE_SECRET"} {
				if strings.Contains(buf.String()+err.Error(), secret) {
					t.Fatalf("unredacted %s output", format)
				}
			}
			if format == "json" {
				var r assembly.DriftReport
				if err := json.Unmarshal(buf.Bytes(), &r); err != nil || r.Complete != complete || (!complete && r.Error == "") {
					t.Fatalf("invalid diagnostic: %v %s", err, buf.String())
				}
			} else if !complete && !strings.Contains(buf.String(), "检查未完成") {
				t.Fatal(buf.String())
			}
		}
	}
	if err := runGen([]string{"app", "-dir", dir, "-check", "-report=" + dir}); err == nil || strings.Contains(err.Error(), dir) {
		t.Fatalf("invalid format echoed or accepted: %v", err)
	}
	check(filepath.Join(dir, "VALUE_SECRET"), false)
	source := filepath.Join(dir, "internal/catalog/extra.go")
	for _, code := range []string{"package catalog\nimport . \"private.invalid/app\"\n", "//line " + dir + "/VALUE_SECRET:1\npackage catalog\nfunc broken(\n"} {
		if err := os.WriteFile(source, []byte(code), 0644); err != nil {
			t.Fatal(err)
		}
		check(dir, true)
	}
	if err := os.WriteFile(filepath.Join(dir, ".appkit.yml"), []byte("version: VALUE_SECRET\n"), 0644); err != nil {
		t.Fatal(err)
	}
	check(dir, false)
}
