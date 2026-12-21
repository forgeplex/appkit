package viz

import (
	"strings"
	"testing"
	"time"
)

func TestEventGateSourceSelection(t *testing.T) {
	for _, name := range []string{"_local.go", ".local.go", "publish_windows.go", "publish_arm64.go"} {
		t.Run(name, func(t *testing.T) {
			host, producer, consumer := eventFixture(t)
			const file = "internal/catalog/usecase_createitem.go"
			body := eventRead(t, producer, file)
			// The regular source doesn't publish. A second source must not
			// establish a site when Go ignores it or its platform is unknown.
			eventFile(t, producer, file, "package catalog\n")
			eventFile(t, producer, "internal/catalog/"+name, body)
			inv := mustInventory(t, host, producer, consumer)
			want := "producer_unknown"
			if name[0] == '.' || name[0] == '_' {
				want = "producer_missing"
			}
			requireEventFailure(t, inv, want)
		})
	}
}

func TestEventGateWriterIdentity(t *testing.T) {
	for _, mutation := range []string{
		"w = CommandScope{}",
		"w.Writes = nil",
		"_, w.Writes = 0, nil",
		"_ = &w",
		"inspect(&(w).Writes)",
		"for _, w = range scopes {}",
		"func(){w.Writes = nil}()",
	} {
		t.Run(mutation, func(t *testing.T) {
			host, producer, consumer := eventFixture(t)
			const file = "internal/catalog/usecase_createitem.go"
			body := eventRead(t, producer, file)
			eventFile(t, producer, file, strings.Replace(body, "event, err :=", mutation+"\n    event, err :=", 1))
			requireEventFailure(t, mustInventory(t, host, producer, consumer), "producer_unknown")
		})
	}
	t.Run("unrelated variables", func(t *testing.T) {
		host, producer, consumer := eventFixture(t)
		const file = "internal/catalog/usecase_createitem.go"
		body := eventRead(t, producer, file)
		eventFile(t, producer, file, strings.Replace(body, "event, err :=", "{ w := CommandScope{}; w.Writes = nil; _ = &w }; _ = &w.Inputs; event, err :=", 1))
		inv := mustInventory(t, host, producer, consumer)
		if fs, err := CheckEventPolicy(inv, []byte(policyLocal), time.Now()); err != nil || len(fs) != 0 {
			t.Fatal(fs, err, inv.Text())
		}
	})
}

func requireEventFailure(t *testing.T, inv EventInventory, kind string) {
	t.Helper()
	fs, err := CheckEventPolicy(inv, []byte(policyLocal), time.Now())
	if err != nil || len(fs) != 1 || fs[0].Kind != kind {
		t.Fatal(kind, fs, err, inv.Text())
	}
}
