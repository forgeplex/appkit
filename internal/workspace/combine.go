package workspace

import "fmt"

// Combine preserves file preconditions and exact directory membership. Only matching read assertions
// may overlap. A shared input cannot also be an output of another plan.
func Combine(root string, plans ...Plan) (Plan, error) {
	states := map[string]File{}
	seen := map[string]Operation{}
	var changes []Change
	var guards []DirectorySnapshot
	expected := map[string]DirectorySnapshot{}
	for _, plan := range plans {
		if err := plan.Validate(); err != nil {
			return Plan{}, err
		}
		for _, g := range plan.guards {
			guards = append(guards, g.Before)
			expected[g.Before.Path] = g.After
		}
		for _, f := range plan.before.files {
			if old, ok := states[f.Path]; ok && old != f {
				return Plan{}, fmt.Errorf("%w: %s", ErrChanged, f.Path)
			}
			states[f.Path] = f
		}
		for _, c := range plan.changes {
			p := c.public
			if prev, ok := seen[p.Path]; ok {
				if prev != OperationAssert || p.Operation != OperationAssert {
					return Plan{}, fmt.Errorf("%w: overlapping changes to %s", ErrInvalidChange, p.Path)
				}
				continue
			}
			seen[p.Path] = p.Operation
			changes = append(changes, Change{Path: p.Path, Operation: p.Operation, Mode: p.Mode, Content: c.content})
		}
	}
	merged, err := BuildPlanWithGuards(root, changes, guards)
	if err != nil {
		return Plan{}, err
	}
	// Do not silently expand a guarded plan's final tree with another
	// plan's creates or deletes. Overlapping guards are rejected by Validate.
	for _, g := range merged.guards {
		if !equalDirectory(g.After, expected[g.Before.Path]) {
			return Plan{}, fmt.Errorf("%w: conflicting directory changes in %s", ErrInvalidChange, g.Before.Path)
		}
	}
	for _, f := range merged.before.files {
		if states[f.Path] != f {
			return Plan{}, fmt.Errorf("%w: %s", ErrChanged, f.Path)
		}
	}
	return merged, nil
}
