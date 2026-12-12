// Package tenantplan validates the ownership map shared by the generator,
// architecture checks and PostgreSQL catalog verifier.
package tenantplan

import (
	"fmt"
	"regexp"
	"slices"
)

// ChildTable is owned through Column -> Parent.id within the same schema.
// DailyPartitions restricts direct physical partitions to forced, deny-all leaves.
type ChildTable struct {
	Table           string `yaml:"table"`
	Column          string `yaml:"column"`
	Parent          string `yaml:"parent"`
	DailyPartitions bool   `yaml:"dailyPartitions"`
}

// Layout describes the exceptions to direct ownership by a tenant_id column.
// SharedRows are root tables with public, read-only rows with an empty tenant_id.
type Layout struct {
	SharedTables   []string     `yaml:"sharedTables"`
	TenantChildren []ChildTable `yaml:"tenantChildren"`
	SharedRows     []string     `yaml:"sharedRows"`
}

func (l Layout) Declared() bool {
	return len(l.SharedTables)+len(l.TenantChildren)+len(l.SharedRows) > 0
}

var name = regexp.MustCompile(`^[a-z_][a-z_0-9]{0,62}$`)

// Owners returns a unique, acyclic lookup. Roots are verified in the live
// catalog, including their ordinary tenant column, index, and policies.
func (l Layout) Owners() (map[string]ChildTable, error) {
	used := map[string]bool{}
	for _, list := range [][]string{l.SharedTables, l.SharedRows} {
		for _, k := range list {
			if used[k] || !name.MatchString(k) {
				return nil, fmt.Errorf("sharedTables / sharedRows 需逐个声明合法、唯一的表名 %q", k)
			}
			used[k] = true
		}
	}
	owners := map[string]ChildTable{}
	for _, c := range l.TenantChildren {
		if !name.MatchString(c.Table) || !name.MatchString(c.Column) || !name.MatchString(c.Parent) || c.Column == "tenant_id" || used[c.Table] || slices.Contains(l.SharedTables, c.Parent) || c.DailyPartitions && len(c.Table) > 52 {
			return nil, fmt.Errorf("tenantChildren 的 table、column 或 parent 无效或归属冲突 %q", c.Table)
		}
		owners[c.Table] = c
		used[c.Table] = true
	}
	for _, c := range l.TenantChildren {
		for i, k := 0, c.Table; k != ""; i++ {
			if i > len(owners) {
				return nil, fmt.Errorf("tenantChildren 不能循环引用 %q", c.Table)
			}
			k = owners[k].Parent
		}
	}
	return owners, nil
}
