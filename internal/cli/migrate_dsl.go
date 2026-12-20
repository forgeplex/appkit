package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/forgeplex/appkit/internal/assembly"
	"github.com/forgeplex/appkit/internal/workspace"
)

func migrateDomain(ctx context.Context, dir, path, digest string, out io.Writer) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	const limit = 8 << 20
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return fmt.Errorf("expected a regular candidate file up to 8 MiB")
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return err
	}
	m, err := assembly.PlanDomainMigration(ctx, dir, b)
	if err != nil {
		return err
	}
	return applyMigration(ctx, dir, m, digest, out)
}
func applyMigration(ctx context.Context, dir string, m assembly.Migration, digest string, out io.Writer) error {
	if digest != "" && !m.AlreadyApplied {
		if digest != m.Digest {
			return fmt.Errorf("migration plan changed, preview again before applying")
		}
		if _, err := workspace.Apply(ctx, dir, m.Plan); err != nil {
			return err
		}
	}
	return json.NewEncoder(out).Encode(m)
}
