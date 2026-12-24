package appkit

import (
	"fmt"
	"maps"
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

func (r *Registry) selectTasks(sets [][]string, enabled []Module) error {
	if len(sets) == 0 {
		return nil
	}
	if len(sets) != 1 {
		return fmt.Errorf("appkit: multiple application task lists")
	}
	r.applicationTasks = make(map[string]bool, len(sets[0]))
	for _, id := range sets[0] {
		owner, name, found := strings.Cut(id, ".")
		if !found || owner == "" || name == "" || strings.TrimSpace(id) != id {
			return fmt.Errorf("appkit: expected module.task, got %q", id)
		}
		if _, ok := r.applicationTasks[id]; ok {
			return fmt.Errorf("appkit: duplicate application task %q", id)
		}
		if !slices.ContainsFunc(enabled, func(m Module) bool { return m.Name() == owner }) {
			return fmt.Errorf("appkit: task %q requires active module %q", id, owner)
		}
		r.applicationTasks[id] = false
	}
	return nil
}

func (r *Registry) allowTask(name string) bool {
	if r.applicationTasks == nil {
		return true
	}
	id := r.current + "." + name
	registered, ok := r.applicationTasks[id]
	if !ok {
		return false
	}
	if registered {
		panic(fmt.Sprintf("appkit: ambiguous application task %q", id))
	}
	r.applicationTasks[id] = true
	return true
}

// Modules can declare workers in Setup. Resolve the full list before starting
// the first worker, opening a listener or subscribing to the bus.
func (r *Registry) checkTasks() error {
	for _, id := range slices.Sorted(maps.Keys(r.applicationTasks)) {
		if !r.applicationTasks[id] {
			return fmt.Errorf("appkit: unregistered application task %q", id)
		}
	}
	return nil
}
