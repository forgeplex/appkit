package audit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
)

const (
	defaultArchiveSchema        = "audit_archive"
	defaultArchiveTable         = "audit_archive_events"
	defaultArchiveDaysAhead     = 14
	defaultArchiveBatchSize     = 200
	defaultArchiveFlushInterval = time.Second
	defaultArchiveFlushTimeout  = 10 * time.Second
)

// ArchiveRecord represents a normalized audit event ready for batch archival.
type ArchiveRecord struct {
	ID         string          `json:"id"`
	Topic      string          `json:"topic"`
	TenantID   string          `json:"tenant_id,omitempty"`
	Actor      string          `json:"actor,omitempty"`
	Action     string          `json:"action,omitempty"`
	Entity     string          `json:"entity,omitempty"`
	EntityID   string          `json:"entity_id,omitempty"`
	Payload    json.RawMessage `json:"payload"`
	OccurredAt time.Time       `json:"occurred_at"`
	ArchivedAt time.Time       `json:"archived_at"`
}

// ArchiveSink persists micro-batches of normalized ArchiveRecord entries.
type ArchiveSink interface {
	WriteBatch(ctx context.Context, records []ArchiveRecord) error
	Close() error
}

// ArchiveMigrationSQL returns idempotent DDL for the daily RANGE-partitioned
// archive table `<schema>.audit_archive_events`.
func ArchiveMigrationSQL(schema string) string {
	if !validSchema.MatchString(schema) {
		panic(fmt.Sprintf("audit: 非法 schema 名 %q", schema))
	}
	qSchema := `"` + schema + `"`
	return fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS %s.%s (
    id          text        NOT NULL,
    topic       text        NOT NULL,
    tenant_id   text        NOT NULL DEFAULT '',
    actor       text        NOT NULL DEFAULT '',
    action      text        NOT NULL DEFAULT '',
    entity      text        NOT NULL DEFAULT '',
    entity_id   text        NOT NULL DEFAULT '',
    payload     jsonb       NOT NULL,
    occurred_at timestamptz NOT NULL,
    archived_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);
CREATE INDEX IF NOT EXISTS audit_archive_events_tenant_idx
    ON %s.%s (tenant_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS audit_archive_events_entity_idx
    ON %s.%s (entity, entity_id, occurred_at DESC);
COMMENT ON TABLE %s.%s IS '异步审计归档：按日 RANGE 分区存储来自事件总线的审计流水。';
`, qSchema, defaultArchiveTable, qSchema, defaultArchiveTable, qSchema, defaultArchiveTable, qSchema, defaultArchiveTable)
}

// PGArchiveSinkOptions configures PGArchiveSink.
type PGArchiveSinkOptions struct {
	Pool      *pgxpool.Pool
	Schema    string // defaults to "audit_archive"
	DaysAhead int    // defaults to 14
	Now       func() time.Time
}

// PGArchiveSink archives audit records in daily RANGE partitions under
// `<Schema>.audit_archive_events` using UNNEST micro-batch inserts.
type PGArchiveSink struct {
	pool      *pgxpool.Pool
	schema    string
	daysAhead int
	now       func() time.Time

	mu            sync.RWMutex
	schemaEnsured bool
	ensuredDays   map[string]struct{}
}

var _ ArchiveSink = (*PGArchiveSink)(nil)

// NewPGArchiveSink constructs a PGArchiveSink.
func NewPGArchiveSink(opts PGArchiveSinkOptions) (*PGArchiveSink, error) {
	if opts.Pool == nil {
		return nil, errors.New("audit: PGArchiveSink 需要非空 Pool")
	}
	schema := strings.TrimSpace(opts.Schema)
	if schema == "" {
		schema = defaultArchiveSchema
	}
	if !validSchema.MatchString(schema) {
		return nil, fmt.Errorf("audit: 非法 archive schema 名 %q", schema)
	}
	daysAhead := opts.DaysAhead
	if daysAhead <= 0 {
		daysAhead = defaultArchiveDaysAhead
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &PGArchiveSink{
		pool:        opts.Pool,
		schema:      schema,
		daysAhead:   daysAhead,
		now:         now,
		ensuredDays: make(map[string]struct{}),
	}, nil
}

// EnsureSchema ensures the archive schema, parent partitioned table, and daily
// partitions from today-2 through today+DaysAhead exist.
func (s *PGArchiveSink) EnsureSchema(ctx context.Context) error {
	if s == nil || s.pool == nil {
		return errors.New("audit: PGArchiveSink 未初始化")
	}
	var schemaExists bool
	if err := s.pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM pg_namespace WHERE nspname = $1)`, s.schema).Scan(&schemaExists); err != nil {
		return fmt.Errorf("audit: 检查 archive schema: %w", err)
	}
	if !schemaExists {
		if _, err := s.pool.Exec(ctx, fmt.Sprintf(`CREATE SCHEMA IF NOT EXISTS "%s"`, s.schema)); err != nil {
			return fmt.Errorf("audit: 创建 archive schema: %w", err)
		}
	}
	var relkind string
	err := s.pool.QueryRow(ctx, `
		SELECT c.relkind::text
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2
	`, s.schema, defaultArchiveTable).Scan(&relkind)
	if err == nil && relkind != "p" {
		return fmt.Errorf("audit: %s.%s 必须是分区表（relkind='p'，实际 %q）", s.schema, defaultArchiveTable, relkind)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		if _, execErr := s.pool.Exec(ctx, ArchiveMigrationSQL(s.schema)); execErr != nil {
			return fmt.Errorf("audit: 创建 archive 分区父表: %w", execErr)
		}
	} else if err != nil {
		return fmt.Errorf("audit: 检查 archive 父表: %w", err)
	}

	u := s.now().UTC()
	today := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	days := make([]time.Time, 0, s.daysAhead+3)
	for offset := -2; offset <= s.daysAhead; offset++ {
		days = append(days, today.AddDate(0, 0, offset))
	}
	if err := s.ensurePartitions(ctx, days); err != nil {
		return err
	}
	s.mu.Lock()
	s.schemaEnsured = true
	s.mu.Unlock()
	return nil
}

// WriteBatch ensures partitions for each record's occurred_at date and inserts
// the batch idempotently with ON CONFLICT (id, occurred_at) DO NOTHING.
func (s *PGArchiveSink) WriteBatch(ctx context.Context, records []ArchiveRecord) error {
	if len(records) == 0 {
		return nil
	}
	if s == nil || s.pool == nil {
		return errors.New("audit: PGArchiveSink 未初始化")
	}
	s.mu.RLock()
	ensured := s.schemaEnsured
	s.mu.RUnlock()
	if !ensured {
		if err := s.EnsureSchema(ctx); err != nil {
			return err
		}
	}

	now := s.now().UTC()
	neededDays := make([]time.Time, 0, 4)
	seen := make(map[string]struct{}, 4)
	ids := make([]string, len(records))
	topics := make([]string, len(records))
	tenants := make([]string, len(records))
	actors := make([]string, len(records))
	actions := make([]string, len(records))
	entities := make([]string, len(records))
	entityIDs := make([]string, len(records))
	payloads := make([]string, len(records))
	occurredAts := make([]time.Time, len(records))
	archivedAts := make([]time.Time, len(records))

	for i, r := range records {
		occ := r.OccurredAt.UTC()
		if occ.IsZero() {
			occ = now
		}
		arch := r.ArchivedAt.UTC()
		if arch.IsZero() {
			arch = now
		}
		day := time.Date(occ.Year(), occ.Month(), occ.Day(), 0, 0, 0, 0, time.UTC)
		dk := day.Format("20060102")
		if _, ok := seen[dk]; !ok {
			seen[dk] = struct{}{}
			neededDays = append(neededDays, day)
		}
		id := strings.TrimSpace(r.ID)
		if id == "" {
			id = uuid.NewString()
		}
		ids[i] = id
		topics[i] = r.Topic
		tenants[i] = r.TenantID
		actors[i] = r.Actor
		actions[i] = r.Action
		entities[i] = r.Entity
		entityIDs[i] = r.EntityID
		payloads[i] = string(normalizeJSONPayload(r.Payload))
		occurredAts[i] = occ
		archivedAts[i] = arch
	}
	if err := s.ensurePartitions(ctx, neededDays); err != nil {
		return err
	}

	insertSQL := fmt.Sprintf(`
INSERT INTO "%s".%s (id, topic, tenant_id, actor, action, entity, entity_id, payload, occurred_at, archived_at)
SELECT t.id, t.topic, t.tenant_id, t.actor, t.action, t.entity, t.entity_id, t.payload::jsonb, t.occurred_at, t.archived_at
FROM UNNEST(
	$1::text[], $2::text[], $3::text[],
	$4::text[], $5::text[], $6::text[], $7::text[],
	$8::text[], $9::timestamptz[], $10::timestamptz[]
) AS t(id, topic, tenant_id, actor, action, entity, entity_id, payload, occurred_at, archived_at)
ON CONFLICT (id, occurred_at) DO NOTHING`, s.schema, defaultArchiveTable)

	if _, err := s.pool.Exec(ctx, insertSQL,
		ids, topics, tenants, actors, actions, entities, entityIDs, payloads, occurredAts, archivedAts); err != nil {
		return fmt.Errorf("audit: archive write batch: %w", err)
	}
	return nil
}

// Close satisfies ArchiveSink (the caller owns Pool lifecycle).
func (s *PGArchiveSink) Close() error { return nil }

func (s *PGArchiveSink) ensurePartitions(ctx context.Context, days []time.Time) error {
	var missing []time.Time
	seen := make(map[string]struct{}, len(days))
	s.mu.RLock()
	for _, day := range days {
		u := day.UTC()
		k := u.Format("20060102")
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		if _, ok := s.ensuredDays[k]; !ok {
			missing = append(missing, time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC))
		}
	}
	s.mu.RUnlock()
	if len(missing) == 0 {
		return nil
	}
	slices.SortFunc(missing, func(a, b time.Time) int { return a.Compare(b) })
	for _, day := range missing {
		dk := day.Format("20060102")
		partName := defaultArchiveTable + "_p" + dk
		nextDay := day.AddDate(0, 0, 1)
		ddl := fmt.Sprintf(
			`CREATE TABLE IF NOT EXISTS "%s"."%s" PARTITION OF "%s".%s FOR VALUES FROM ('%s') TO ('%s')`,
			s.schema, partName, s.schema, defaultArchiveTable,
			day.Format(time.RFC3339), nextDay.Format(time.RFC3339),
		)
		if _, err := s.pool.Exec(ctx, ddl); err != nil {
			return fmt.Errorf("audit: 创建 archive 日分区 %s.%s: %w", s.schema, partName, err)
		}
		s.mu.Lock()
		s.ensuredDays[dk] = struct{}{}
		s.mu.Unlock()
	}
	return nil
}

// FileArchiveSink writes ArchiveRecord lines as daily NDJSON files named
// `audit-YYYY-MM-DD.ndjson`.
type FileArchiveSink struct {
	dir string

	mu    sync.Mutex
	files map[string]*os.File
}

var _ ArchiveSink = (*FileArchiveSink)(nil)

// NewFileArchiveSink creates dir if absent and returns a FileArchiveSink.
func NewFileArchiveSink(dir string) (*FileArchiveSink, error) {
	cleanDir := strings.TrimSpace(dir)
	if cleanDir == "" {
		return nil, errors.New("audit: FileArchiveSink 目录不能为空")
	}
	if err := os.MkdirAll(cleanDir, 0o755); err != nil {
		return nil, fmt.Errorf("audit: 创建归档目录 %s: %w", cleanDir, err)
	}
	return &FileArchiveSink{
		dir:   cleanDir,
		files: make(map[string]*os.File),
	}, nil
}

// WriteBatch appends records as NDJSON lines to their UTC daily files.
func (s *FileArchiveSink) WriteBatch(ctx context.Context, records []ArchiveRecord) error {
	if len(records) == 0 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now().UTC()
	byDay := make(map[string]*bytes.Buffer, 2)
	order := make([]string, 0, 2)
	for _, rec := range records {
		occ := rec.OccurredAt.UTC()
		if occ.IsZero() {
			occ = now
			rec.OccurredAt = occ
		}
		if rec.ArchivedAt.IsZero() {
			rec.ArchivedAt = now
		}
		rec.Payload = normalizeJSONPayload(rec.Payload)
		dayKey := occ.Format("2006-01-02")
		buf, ok := byDay[dayKey]
		if !ok {
			buf = &bytes.Buffer{}
			byDay[dayKey] = buf
			order = append(order, dayKey)
		}
		line, err := json.Marshal(rec)
		if err != nil {
			return fmt.Errorf("audit: 序列化归档记录 %s: %w", rec.ID, err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for _, dayKey := range order {
		f, err := s.openDayLocked(dayKey)
		if err != nil {
			return err
		}
		if _, err := f.Write(byDay[dayKey].Bytes()); err != nil {
			return fmt.Errorf("audit: 写入归档文件 %s: %w", dayKey, err)
		}
	}
	return nil
}

// Close closes all open daily archive files.
func (s *FileArchiveSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	for dayKey, f := range s.files {
		if err := f.Close(); err != nil {
			errs = append(errs, fmt.Errorf("audit: 关闭归档文件 %s: %w", dayKey, err))
		}
		delete(s.files, dayKey)
	}
	return errors.Join(errs...)
}

func (s *FileArchiveSink) openDayLocked(dayKey string) (*os.File, error) {
	if f, ok := s.files[dayKey]; ok {
		return f, nil
	}
	name := "audit-" + dayKey + ".ndjson"
	f, err := os.OpenFile(filepath.Join(s.dir, name), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, fmt.Errorf("audit: 打开归档文件 %s: %w", name, err)
	}
	s.files[dayKey] = f
	return f, nil
}

// Batcher buffers ArchiveRecord entries and flushes micro-batches to ArchiveSink
// when BatchSize is reached or FlushInterval elapses.
type Batcher struct {
	sink          ArchiveSink
	batchSize     int
	flushInterval time.Duration
	log           *slog.Logger

	mu  sync.Mutex
	buf []ArchiveRecord
	ch  chan ArchiveRecord
}

// NewBatcher constructs a Batcher with sensible defaults when parameters are <= 0.
func NewBatcher(sink ArchiveSink, batchSize int, flushInterval time.Duration, log *slog.Logger) *Batcher {
	if sink == nil {
		panic("audit: NewBatcher 的 sink 不能为 nil")
	}
	if batchSize <= 0 {
		batchSize = defaultArchiveBatchSize
	}
	if flushInterval <= 0 {
		flushInterval = defaultArchiveFlushInterval
	}
	if log == nil {
		log = slog.Default()
	}
	return &Batcher{
		sink:          sink,
		batchSize:     batchSize,
		flushInterval: flushInterval,
		log:           log,
		buf:           make([]ArchiveRecord, 0, batchSize),
		ch:            make(chan ArchiveRecord, batchSize*4),
	}
}

// Enqueue submits rec for micro-batch archival. Blocks until queued or ctx is done.
func (b *Batcher) Enqueue(ctx context.Context, rec ArchiveRecord) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case b.ch <- rec:
		return nil
	}
}

// Flush immediately drains queued records and writes them to the ArchiveSink.
func (b *Batcher) Flush(ctx context.Context) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for {
		select {
		case rec := <-b.ch:
			b.buf = append(b.buf, rec)
		default:
			if len(b.buf) == 0 {
				return nil
			}
			batch := slices.Clone(b.buf)
			clear(b.buf)
			b.buf = b.buf[:0]
			if err := b.sink.WriteBatch(ctx, batch); err != nil {
				// Do not drop the batch: re-buffer it (at-least-once). The
				// sink must be idempotent for retries to be safe.
				b.buf = append(batch, b.buf...)
				return err
			}
			return nil
		}
	}
}

// Run runs the micro-batch flush loop until ctx is canceled, flushing any
// buffered records before returning.
func (b *Batcher) Run(ctx context.Context) error {
	timer := time.NewTimer(b.flushInterval)
	defer timer.Stop()

	flush := func() {
		b.mu.Lock()
		if len(b.buf) == 0 {
			b.mu.Unlock()
			return
		}
		batch := slices.Clone(b.buf)
		clear(b.buf)
		b.buf = b.buf[:0]
		b.mu.Unlock()

		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultArchiveFlushTimeout)
		defer cancel()
		if err := b.sink.WriteBatch(wctx, batch); err != nil {
			b.log.Warn("audit: 批量归档写入失败", "count", len(batch), "err", err)
			// Do not drop the batch on a failed periodic flush: re-buffer it
			// ahead of anything queued since, and let the next flush retry.
			b.mu.Lock()
			b.buf = append(batch, b.buf...)
			b.mu.Unlock()
		}
	}

	for {
		select {
		case <-ctx.Done():
			fctx, cancel := context.WithTimeout(context.Background(), defaultArchiveFlushTimeout)
			defer cancel()
			if err := b.Flush(fctx); err != nil {
				b.log.Warn("audit: 关停排空归档失败", "err", err)
			}
			return nil
		case rec := <-b.ch:
			b.mu.Lock()
			b.buf = append(b.buf, rec)
			shouldFlush := len(b.buf) >= b.batchSize
			b.mu.Unlock()
			if shouldFlush {
				flush()
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timer.Reset(b.flushInterval)
			}
		case <-timer.C:
			flush()
			timer.Reset(b.flushInterval)
		}
	}
}

// NewArchiveHandler adapts a Batcher into an appkit.EventHandler suitable for
// reg.Consumer(...) on any appkit EventBus.
func NewArchiveHandler(batcher *Batcher, now func() time.Time) appkit.EventHandler {
	if batcher == nil {
		panic("audit: NewArchiveHandler 的 batcher 不能为 nil")
	}
	if now == nil {
		now = time.Now
	}
	return func(ctx context.Context, evt appkit.Event) error {
		ts := now().UTC()
		callMeta := callctx.FromMap(evt.Meta)
		var decoded busEventPayload
		if len(evt.Payload) > 0 && json.Unmarshal(evt.Payload, &decoded) == nil {
			if !decoded.At.IsZero() {
				ts = decoded.At.UTC()
			}
			if callMeta.TenantID == "" {
				callMeta.TenantID = decoded.TenantID
			}
		}
		id := strings.TrimSpace(evt.ID)
		if id == "" {
			id = uuid.NewString()
		}
		rec := ArchiveRecord{
			ID:         id,
			Topic:      evt.Topic,
			TenantID:   callMeta.TenantID,
			Actor:      decoded.Actor,
			Action:     decoded.Action,
			Entity:     decoded.Entity,
			EntityID:   decoded.EntityID,
			Payload:    normalizeJSONPayload(evt.Payload),
			OccurredAt: ts,
			ArchivedAt: now().UTC(),
		}
		return batcher.Enqueue(ctx, rec)
	}
}

func normalizeJSONPayload(raw []byte) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		b, _ := json.Marshal(string(raw))
		return b
	}
	return slices.Clone(trimmed)
}
