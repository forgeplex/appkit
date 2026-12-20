package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/forgeplex/appkit/internal/assembly"
)

func reportGeneration(ctx context.Context, dir, format string, out io.Writer) error {
	report, err := assembly.CheckDrift(ctx, dir)
	if format == "json" {
		if writeErr := json.NewEncoder(out).Encode(report); writeErr != nil {
			return writeErr
		}
	} else {
		for _, d := range report.Issues {
			if _, writeErr := fmt.Fprintf(out, "%s:%d [%s] %s（来源 %s）\n  %s\n", d.Path, d.Line, d.Kind, d.Message, d.Source, d.Next); writeErr != nil {
				return writeErr
			}
		}
		if err != nil {
			if _, writeErr := fmt.Fprintf(out, "检查未完成，%s\n", report.Error); writeErr != nil {
				return writeErr
			}
		} else if _, writeErr := fmt.Fprintf(out, "检查完成，共 %d 项差异\n", len(report.Issues)); writeErr != nil {
			return writeErr
		}
	}
	if err != nil {
		return fmt.Errorf("检查未完成，%s", report.Error)
	}
	if len(report.Issues) > 0 {
		return fmt.Errorf("共 %d 项差异", len(report.Issues))
	}
	return nil
}
