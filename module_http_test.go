package appkit

import (
	"context"
	"net/http"
	"slices"
	"testing"
)

// A late constructor must not move its routes after an unrelated domain.
// Registration and startup use the same module order even with a custom target.
func TestBindModuleHTTPOrder(t *testing.T) {
	for _, tc := range []struct {
		target string
		want   []string
	}{
		{"all", []string{"before", "first", "second", "middle", "third", "after", "setup"}},
		{"last,middle,front", []string{"third", "middle", "first", "second"}},
	} {
		t.Run(tc.target, func(t *testing.T) {
			register := func(name string) Module {
				return ModuleFunc(name, func(r *Registry) error {
					if name != "front" && name != "last" {
						r.MountPublic("GET /"+name, http.NotFoundHandler())
					}
					if name == "before" {
						r.Setup(func(context.Context) error { r.MountPublic("GET /setup", http.NotFoundHandler()); return nil })
					}
					return nil
				})
			}
			modules := []Module{register("before"), register("front"), register("middle"), register("last"), register("after")}
			bind := func(names ...string) func(*Registry) {
				return func(r *Registry) {
					for _, name := range names {
						r.Setup(func(context.Context) error {
							r.MountPublic("GET /"+name, http.NotFoundHandler())
							return nil
						})
					}
				}
			}
			handlers := map[string]func(*Registry){"front": bind("first", "second"), "last": bind("third")}
			selected := BindModuleHTTP(modules, handlers)
			clear(handlers)
			app := New(selected, Target(tc.target), Security(SecurityMixed))
			if err := app.BuildHandlers(t.Context()); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, r := range app.Routes() {
				got = append(got, r.Pattern[len("GET /"):])
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("routes %v want %v", got, tc.want)
			}
			// Binding the same list to multiple targets cannot mutate the original.
			app = New(modules, Target("front,last"), Security(SecurityMixed))
			if err := app.BuildHandlers(t.Context()); err != nil || len(app.Routes()) != 0 {
				t.Fatal(err, app.Routes())
			}
		})
	}
}
