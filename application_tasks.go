package appkit

import (
	"fmt"
	"slices"
	"strings"
)

// ApplicationTasks supplies the generated allowlist of module.task references.
// It selects existing Worker and NamedConsumer registrations. An unnamed
// Consumer is identified by its topic. General lifecycle hooks and the
// framework's delivery loop are independent of this list.
//
// Omitting the option preserves the selected modules' normal lifecycle.
// An explicit empty list starts none of their workers or consumers.
func ApplicationTasks(tasks ...string) Option {
	names := slices.Clone(tasks)
	return func(c *appConfig) { c.taskSets = append(c.taskSets, names) }
}

// Keep the owner separate: topic names and runtime module names can
// contain dots. Only the first dot in a declaration separates the fields.
type applicationTask struct{ owner, name string }

func (r *Registry) selectTasks(sets [][]string, enabled []Module) error {
	if len(sets) == 0 {
		return nil
	}
	if len(sets) != 1 {
		return fmt.Errorf("appkit: multiple application task lists")
	}
	r.applicationTasks = make(map[applicationTask]bool, len(sets[0]))
	for _, id := range sets[0] {
		owner, name, found := strings.Cut(id, ".")
		if !found || owner == "" || name == "" || strings.TrimSpace(id) != id {
			return fmt.Errorf("appkit: expected module.task, got %q", id)
		}
		key := applicationTask{owner, name}
		if _, ok := r.applicationTasks[key]; ok {
			return fmt.Errorf("appkit: duplicate application task %q", id)
		}
		if !slices.ContainsFunc(enabled, func(m Module) bool { return m.Name() == owner }) {
			return fmt.Errorf("appkit: task %q requires active module %q", id, owner)
		}
		r.applicationTasks[key] = false
	}
	return nil
}

func (r *Registry) allowTask(name string) bool {
	if r.applicationTasks == nil {
		return true
	}
	key := applicationTask{r.current, name}
	registered, ok := r.applicationTasks[key]
	if !ok {
		return false
	}
	if registered {
		panic(fmt.Sprintf("appkit: ambiguous application task %q", key.owner+"."+key.name))
	}
	r.applicationTasks[key] = true
	return true
}

// Modules can declare workers in Setup. Resolve the full list before starting
// the first worker, opening a listener or subscribing to the bus.
func (r *Registry) checkTasks() error {
	var missing []string
	for key, found := range r.applicationTasks {
		if !found {
			missing = append(missing, key.owner+"."+key.name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("appkit: unregistered application task %q", slices.Min(missing))
	}
	return nil
}
