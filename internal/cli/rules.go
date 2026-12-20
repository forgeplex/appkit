package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/forgeplex/appkit/internal/archcheck"
)

func init() {
	register(Command{Name: "rules", Summary: "列出检查机制和覆盖边界或解释一个规则编号", Run: func(args []string) error { return describeRules(args, os.Stdout) }})
}

func describeRules(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	machine := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	selected := archcheck.Rules()
	switch fs.NArg() {
	case 0:
	case 1:
		r, ok := archcheck.Lookup(fs.Arg(0))
		if !ok {
			return fmt.Errorf("未知规则编号 %q", fs.Arg(0))
		}
		selected = []archcheck.Rule{r}
	default:
		return fmt.Errorf("用法: appkit rules [-json] [编号]")
	}
	if *machine {
		return json.NewEncoder(out).Encode(selected)
	}
	for _, r := range selected {
		if _, err := fmt.Fprintf(out, "%s %s [%s] %s\n  %s · %s · %s\n  %s · %s\n", r.ID, r.Title, r.Mechanism, r.ADR, r.Location, r.Fix, r.Example, r.Evidence, r.Limit); err != nil {
			return err
		}
	}
	return nil
}

type diagnostic struct {
	ErrorCode *archcheck.ErrorCodeDiagnostic `json:"errorCode,omitempty"`
	Rule      archcheck.Rule                 `json:"rule"`
	Severity  string                         `json:"severity"`
	File      string                         `json:"file"`
	Line      int                            `json:"line"`
	Reason    string                         `json:"reason"`
}

func reportCheck(out io.Writer, machine bool, blocking, advice []archcheck.Violation) error {
	results := make([]diagnostic, 0, len(blocking)+len(advice))
	for severity, group := range [][]archcheck.Violation{blocking, advice} {
		for _, v := range group {
			rule, ok := archcheck.Lookup(v.RuleID)
			if !ok {
				return fmt.Errorf("未登记的检查编号 %q", v.RuleID)
			}
			level := "error"
			if severity == 1 {
				level = "advice"
			}
			results = append(results, diagnostic{Rule: rule, Severity: level, File: v.File, Line: max(1, v.Line), Reason: v.Msg, ErrorCode: v.ErrorCode})
		}
	}
	if machine {
		if err := json.NewEncoder(out).Encode(results); err != nil {
			return err
		}
	} else {
		for _, d := range results {
			fmt.Fprintf(out, "%s:%d: [%s %s] %s\n  %s · %s · %s · %s\n", d.File, d.Line, d.Rule.ID, d.Severity, d.Reason, d.Rule.ADR, d.Rule.Location, d.Rule.Fix, d.Rule.Example)
		}
		if len(blocking) == 0 {
			fmt.Fprintln(out, "检查通过，无违规")
		}
	}
	if len(blocking) > 0 {
		return fmt.Errorf("共 %d 处违规", len(blocking))
	}
	return nil
}
