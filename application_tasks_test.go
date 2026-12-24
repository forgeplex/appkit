package appkit_test

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
)

func TestApplicationTasksLifecycle(t *testing.T) {
	const topic = "catalog.item.created.v1"
	const notify = "order.approved.v1"
	for _, tc := range []struct {
		name         string
		tasks        []string
		workers      []string
		plain, named bool
	}{
		{"omitted", nil, []string{"billing", "shipping"}, true, true},
		{"none", []string{}, nil, false, false},
		{"dotted topic", []string{"billing." + topic}, nil, true, false},
		{"named consumer in setup", []string{"billing.Notify"}, nil, false, true},
		{"worker only", []string{"shipping.recheck-items"}, []string{"shipping"}, false, false},
		{"same worker name", []string{"shipping.recheck-items", "billing.recheck-items", "billing.Notify"}, []string{"billing", "shipping"}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := &spyNamedBus{}
			options := []appkit.Option{appkit.Security(appkit.SecurityDisabled), appkit.Headless(), appkit.Bus(bus)}
			if tc.tasks != nil {
				names := slices.Clone(tc.tasks)
				options = append(options, appkit.ApplicationTasks(names...))
				clear(names) // The generator's input slice need not outlive the option.
			}
			started, stopped := make(chan string, 2), make(chan string, 2)
			worker := func(owner string) func(context.Context) error {
				return func(ctx context.Context) error {
					started <- owner
					<-ctx.Done()
					stopped <- owner
					return ctx.Err()
				}
			}
			var startHooks, stopHooks atomic.Int32
			handle := func(context.Context, appkit.Event) error { return nil }
			billing := appkit.ModuleFunc("billing", func(reg *appkit.Registry) error {
				reg.OnStart(appkit.StageInfra, func(context.Context) error { startHooks.Add(1); return nil })
				reg.OnStop(func(context.Context) error { stopHooks.Add(1); return nil })
				reg.Worker("recheck-items", worker("billing"))
				reg.Consumer(topic, handle)
				reg.Setup(func(context.Context) error {
					reg.NamedConsumer("Notify", notify, handle, appkit.ConsumerOptions{Concurrency: 3})
					return nil
				})
				return nil
			})
			shipping := appkit.ModuleFunc("shipping", func(reg *appkit.Registry) error {
				reg.Setup(func(context.Context) error {
					reg.Worker("recheck-items", worker("shipping"))
					return nil
				})
				return nil
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			instance, err := appkit.New([]appkit.Module{billing, shipping}, options...).Start(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for range tc.workers {
				select {
				case name := <-started:
					got = append(got, name)
				case <-ctx.Done():
					t.Fatal("selected worker did not start")
				}
			}
			if err := instance.Shutdown(ctx); err != nil {
				t.Fatal(err)
			}
			var done []string
			for len(stopped) > 0 {
				done = append(done, <-stopped)
			}
			slices.Sort(got)
			slices.Sort(done)
			if len(started) != 0 || !slices.Equal(got, tc.workers) || !slices.Equal(done, tc.workers) || startHooks.Load() != 1 || stopHooks.Load() != 1 {
				t.Fatalf("workers started=%v stopped=%v hooks=%d/%d", got, done, startHooks.Load(), stopHooks.Load())
			}
			if tc.plain && !slices.Equal(bus.plain, []string{topic}) || !tc.plain && len(bus.plain) != 0 {
				t.Fatalf("plain subscriptions: %v", bus.plain)
			}
			if tc.named {
				if len(bus.named) != 1 || bus.named[0].name != "Notify" || bus.named[0].topic != notify || bus.named[0].opts.Concurrency != 3 {
					t.Fatalf("named subscriptions: %+v", bus.named)
				}
			} else if len(bus.named) != 0 {
				t.Fatalf("unexpected named subscriptions: %+v", bus.named)
			}
		})
	}
}

func TestApplicationTasksRejectIncompleteSelectionBeforeStartup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options []appkit.Option
		want    string
	}{
		{"not qualified", []appkit.Option{appkit.ApplicationTasks("Consumer")}, "module.task"},
		{"dotted module cannot stand in for the selected owner", []appkit.Option{appkit.ApplicationTasks("billing.mail.sync")}, "unregistered application task"},
		{"missing owner", []appkit.Option{appkit.ApplicationTasks(".Consumer")}, "module.task"},
		{"missing task", []appkit.Option{appkit.ApplicationTasks("billing.")}, "module.task"},
		{"duplicate", []appkit.Option{appkit.ApplicationTasks("billing.Consumer", "billing.Consumer")}, "duplicate"},
		{"multiple lists", []appkit.Option{appkit.ApplicationTasks(), appkit.ApplicationTasks("billing.Consumer")}, "multiple"},
		{"inactive module", []appkit.Option{appkit.Target("billing"), appkit.ApplicationTasks("shipping.Consumer")}, "active module"},
		{"unknown module", []appkit.Option{appkit.ApplicationTasks("other.Consumer")}, "active module"},
		{"partial match", []appkit.Option{appkit.ApplicationTasks("billing.Consumer", "billing.work", "billing.not.registered.v1")}, "unregistered"},
		{"collision in setup", []appkit.Option{appkit.ApplicationTasks("billing.work", "billing.Consumer", "billing.conflict")}, "ambiguous application task"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := &spyNamedBus{}
			var starts atomic.Int32
			module := appkit.ModuleFunc("billing", func(reg *appkit.Registry) error {
				work := func(ctx context.Context) error {
					starts.Add(1)
					<-ctx.Done()
					return ctx.Err()
				}
				handler := func(context.Context, appkit.Event) error { return nil }
				reg.Worker("work", work)
				reg.NamedConsumer("Consumer", "invoice.created.v1", handler)
				reg.Consumer("conflict", handler)
				reg.Setup(func(context.Context) error {
					reg.Worker("conflict", work)
					return nil
				})
				return nil
			})
			sibling := appkit.ModuleFunc("billing.mail", func(reg *appkit.Registry) error {
				reg.Consumer("sync", func(context.Context, appkit.Event) error { return nil })
				return nil
			})
			modules := []appkit.Module{module, sibling, appkit.ModuleFunc("shipping", func(*appkit.Registry) error { return nil })}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			options := append([]appkit.Option{appkit.Security(appkit.SecurityDisabled), appkit.Headless(), appkit.Bus(bus)}, tc.options...)
			instance, err := appkit.New(modules, options...).Start(ctx)
			if err == nil {
				if e := instance.Shutdown(ctx); e != nil {
					t.Fatal(e)
				}
				t.Fatal("incomplete selection accepted")
			}
			if !strings.Contains(err.Error(), tc.want) || len(bus.plain) != 0 || len(bus.named) != 0 || starts.Load() != 0 {
				t.Fatalf("error=%v starts=%d subscriptions=%v/%v", err, starts.Load(), bus.plain, bus.named)
			}
		})
	}
}
