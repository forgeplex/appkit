package audit_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/apperr"
	"github.com/forgeplex/appkit/audit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/internal/dbtest"
)

type capturePublisher struct {
	mu     sync.Mutex
	events []appkit.Event
}

func (p *capturePublisher) Publish(_ context.Context, evt appkit.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, evt)
	return nil
}

func TestNoopAndBusSink(t *testing.T) {
	if err := audit.NoopSink().Record(context.Background(), audit.Entry{}); err != nil {
		t.Fatalf("NoopSink error: %v", err)
	}

	pub := &capturePublisher{}
	fixed := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	sink := audit.NewBusSink(pub, audit.WithTopic("custom.audit.v1"), audit.WithNow(func() time.Time { return fixed }))

	if err := sink.Record(context.Background(), audit.Entry{Actor: "a"}); !apperr.Is(err, apperr.CodeInvalidArgument) {
		t.Fatalf("missing fields err = %v, want InvalidArgument", err)
	}

	ctx := callctx.With(context.Background(), callctx.Meta{Partition: "br", TenantID: "t1", RequestID: "req-1"})
	if err := sink.Record(ctx, audit.Entry{
		Actor:    "svc",
		Action:   "risk.check",
		Entity:   "intent",
		EntityID: "i-1",
		After:    map[string]string{"decision": "allow"},
	}); err != nil {
		t.Fatal(err)
	}
	if len(pub.events) != 1 {
		t.Fatalf("events = %d, want 1", len(pub.events))
	}
	evt := pub.events[0]
	if evt.Topic != "custom.audit.v1" || evt.ID == "" {
		t.Fatalf("unexpected event: %+v", evt)
	}
	if meta := callctx.FromMap(evt.Meta); meta.Partition != "br" || meta.TenantID != "t1" || meta.RequestID != "req-1" {
		t.Fatalf("unexpected callctx meta: %+v", meta)
	}
}

func TestFileArchiveSinkAndBatcherHandler(t *testing.T) {
	dir := t.TempDir()
	sink, err := audit.NewFileArchiveSink(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sink.Close() }()

	fixed := time.Date(2026, 11, 29, 12, 30, 0, 0, time.UTC)
	batcher := audit.NewBatcher(sink, 2, 20*time.Millisecond, nil)
	handler := audit.NewArchiveHandler(batcher, func() time.Time { return fixed })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- batcher.Run(ctx) }()

	pub := &capturePublisher{}
	busSink := audit.NewBusSink(pub, audit.WithNow(func() time.Time { return fixed }))
	callCtx := callctx.With(context.Background(), callctx.Meta{Partition: "demo", TenantID: "m1"})
	for i := range 3 {
		if err := busSink.Record(callCtx, audit.Entry{
			Actor: "u1", Action: "act", Entity: "ent", EntityID: fmt.Sprintf("e-%d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, evt := range pub.events {
		if err := handler(context.Background(), evt); err != nil {
			t.Fatal(err)
		}
	}
	// Trigger shutdown flush for the 3rd buffered record.
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(filepath.Join(dir, "audit-2026-11-29.ndjson"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 3 {
		t.Fatalf("ndjson lines = %d, want 3:\n%s", len(lines), string(raw))
	}
	var rec audit.ArchiveRecord
	if err := json.Unmarshal([]byte(lines[0]), &rec); err != nil {
		t.Fatal(err)
	}
	if rec.Partition != "demo" || rec.TenantID != "m1" || rec.Actor != "u1" || rec.EntityID != "e-0" {
		t.Fatalf("unexpected decoded archive record: %+v", rec)
	}
}

func TestPGArchiveSinkIntegration(t *testing.T) {
	pool := dbtest.Pool(t)
	ctx := context.Background()
	schema := fmt.Sprintf("audit_arch_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), fmt.Sprintf(`DROP SCHEMA IF EXISTS "%s" CASCADE`, schema))
	})

	fixed := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	sink, err := audit.NewPGArchiveSink(audit.PGArchiveSinkOptions{
		Pool:      pool,
		Schema:    schema,
		DaysAhead: 2,
		Now:       func() time.Time { return fixed },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sink.Close() }()

	records := []audit.ArchiveRecord{
		{
			ID: "r1", Topic: "audit.event.v1", Partition: "br", TenantID: "t1",
			Actor: "u1", Action: "pay", Entity: "intent", EntityID: "i1",
			Payload: []byte(`{"ok":true}`), OccurredAt: fixed, ArchivedAt: fixed,
		},
		{
			ID: "r1", Topic: "audit.event.v1", Partition: "br", TenantID: "t1",
			Actor: "u1", Action: "pay", Entity: "intent", EntityID: "i1",
			Payload: []byte(`{"ok":true}`), OccurredAt: fixed, ArchivedAt: fixed,
		},
		{
			ID: "r2", Topic: "audit.event.v1", Partition: "id", TenantID: "t2",
			Actor: "u2", Action: "refund", Entity: "refund", EntityID: "rf1",
			Payload: []byte(`{"ok":false}`), OccurredAt: fixed.Add(48 * time.Hour), ArchivedAt: fixed,
		},
	}
	if err := sink.WriteBatch(ctx, records); err != nil {
		t.Fatal(err)
	}
	var cnt int
	if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM "%s".audit_archive_events`, schema)).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 2 {
		t.Fatalf("archived count = %d, want 2 (idempotent dedup)", cnt)
	}
}
