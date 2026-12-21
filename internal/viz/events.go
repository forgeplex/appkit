package viz

import "github.com/forgeplex/appkit/internal/gen"

// EventInventory describes only the supplied checkouts and host targets.
// Missing source or dynamic wiring must stay visible as a coverage gap.
type EventInventory struct {
	Host    string       `json:"host"`
	Targets []string     `json:"targets"`
	Domains []string     `json:"domains"`
	Entries []EventEntry `json:"entries"`
	Unknown []string     `json:"unknown"`
}

// EventEntry separates declarations, call sites, Inbox bindings and
// unverified registrations. A known empty schema is [], an unknown one null.
// Version identifies this row's owner, not the other end of the delivery.
type EventEntry struct {
	Target        string           `json:"target"`
	Domain        string           `json:"domain"`
	Topic         string           `json:"topic"`
	Kind          string           `json:"kind"` // schema, publish, inbox, dynamic
	Operation     string           `json:"operation,omitempty"`
	Source        string           `json:"source"`
	Contract      string           `json:"contract,omitempty"`
	Declaration   string           `json:"declaration,omitempty"`
	Format        int              `json:"format,omitempty"`
	Version       string           `json:"version"`
	VersionSource string           `json:"versionSource"`
	Subscriber    string           `json:"subscriber,omitempty"`
	InboxID       string           `json:"inboxId,omitempty"`
	Workers       string           `json:"workers"` // enabled, disabled, unmounted, unknown
	Registration  string           `json:"registration"`
	Consumed      string           `json:"consumed"`
	Group         string           `json:"group"`
	Fields        []gen.EventField `json:"fields"`
}
