package lifecycle

import (
	"strings"
	"testing"
)

const example = `axes:
 - {name: Order, initial: Open, codes: [Open, Done], terminal: [Done]}
 - {name: Shipment, initial: Held, codes: [Held, Sent], terminal: [Sent]}
steps:
 - {action: Finish, guard: Paid, from: [Open, Held], to: [Done, Sent]}
`

func TestLifecycle(t *testing.T) {
	if _, e := Parse([]byte(example)); e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{
		strings.Replace(example, "Open, Done", "Open, Done, Done", 1),
		strings.Replace(example, "Open, Done", "Open, Done, Lost", 1),
		strings.Replace(example, "guard: Paid,", "", 1),
		strings.Replace(example, "guard:", "gourd:", 1),
		example + " - {action: Finish, guard: Paid, from: [Open, Held], to: [Open, Sent]}",
		example + " - {action: Reopen, guard: Paid, from: [Done, Sent], to: [Open, Sent]}",
		example + " - {action: Finalize, guard: Paid, from: [Open, Sent], to: [Done, Sent]}",
		example + "---\n{}",
	} {
		if _, e := Parse([]byte(bad)); e == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
func TestPureGuards(t *testing.T) {
	m, e := Parse([]byte(example))
	if e != nil {
		t.Fatal(e)
	}
	const prefix = "package item;func guardPaid(f guardFacts)bool{"
	for _, body := range []string{"return f.paid && f.total > 0", "return check(f)", "return f.paid && enabled", "publish();return f.paid", "return f.check()", "return true", "return <-f.ready"} {
		if err := m.CheckGuards([]byte(prefix + body + "}")); (err == nil) != (body == "return f.paid && f.total > 0") {
			t.Errorf("%s: %v", body, err)
		}
	}
	if m.CheckGuards([]byte("package item")) == nil {
		t.Fatal("missing guard")
	}
}

func TestSnapshotAxisOrder(t *testing.T) {
	m, e := Parse([]byte(example))
	if e != nil {
		t.Fatal(e)
	}
	original := m.key(m.Steps[0].To)
	m.Axes[0], m.Axes[1] = m.Axes[1], m.Axes[0]
	if m.key([]string{"Sent", "Done"}) != original {
		t.Fatal("axis order changed stored identity")
	}
}
