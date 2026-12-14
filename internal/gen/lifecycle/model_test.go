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
