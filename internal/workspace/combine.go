package workspace

import "fmt"

// Combine preserves every file precondition. Only matching read assertions
// may overlap. A shared input cannot also be an output of another plan.
func Combine(root string, plans ...Plan) (Plan, error) {
	states := map[string]File{}
	seen := map[string]Operation{}
	var changes []Change
	for _, plan := range plans {
		if err := plan.Validate(); err != nil {
			return Plan{}, err
		}
		if len(plan.guards) != 0 {
			return Plan{}, fmt.Errorf("%w: cannot combine directory guards", ErrInvalidChange)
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
	merged, err := BuildPlan(root, changes)
	if err != nil {
		return Plan{}, err
	}
	for _, f := range merged.before.files {
		if states[f.Path] != f {
			return Plan{}, fmt.Errorf("%w: %s", ErrChanged, f.Path)
		}
	}
	return merged, nil
}
