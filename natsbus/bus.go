// Package natsbus provides a durable cross-process EventBus backed by NATS JetStream.
//
// It implements outbox.Bus, appkit.Subscriber, and appkit.ManagedSubscriber so
// split AppKit services can swap DirectBus for NATS JetStream without domain changes.
package natsbus

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/forgeplex/appkit"
	"github.com/forgeplex/appkit/callctx"
	"github.com/forgeplex/appkit/outbox"
)

const (
	DefaultStreamName    = "APPKIT_EVENTS"
	DefaultSubjectPrefix = "appkit.events."

	defaultConcurrency = 16
	defaultBatchSize   = 100
	defaultAckWait     = 30 * time.Second
	defaultMaxDeliver  = 10
	defaultMaxAge      = 72 * time.Hour
	defaultDupWindow   = 10 * time.Minute
	defaultBaseBackoff = 500 * time.Millisecond
	defaultMaxBackoff  = 60 * time.Second
)

// StreamSpec configures a dedicated JetStream stream for topics matching a route prefix.
type StreamSpec struct {
	Name            string
	SubjectPrefix   string
	MaxAge          time.Duration
	WorkQueuePolicy bool
	Retention       jetstream.RetentionPolicy
	Storage         jetstream.StorageType
	DupWindow       time.Duration
}

// DeadLetterRecord describes a message that was permanently rejected or exhausted
// its delivery budget on a NATS JetStream consumer.
type DeadLetterRecord struct {
	ConsumerGroup string
	ConsumerName  string
	Stream        string
	Subject       string
	Event         appkit.Event
	Attempts      int
	Reason        string
	Err           error
}

// Options configures a NATS JetStream-backed EventBus.
type Options struct {
	URL              string
	ConsumerGroup    string
	StreamName       string
	SubjectPrefix    string
	StreamRoutes     map[string]StreamSpec
	Concurrency      int
	BatchSize        int
	AckWait          time.Duration
	MaxDeliver       int
	MaxAge           time.Duration
	DupWindow        time.Duration
	BaseBackoff      time.Duration
	MaxBackoff       time.Duration
	DeadLetterPrefix string
	OnDeadLetter     func(ctx context.Context, rec DeadLetterRecord)
	Log              *slog.Logger
}

type deadLetterEnvelope struct {
	ConsumerGroup string            `json:"consumer_group"`
	ConsumerName  string            `json:"consumer_name,omitempty"`
	Stream        string            `json:"stream,omitempty"`
	Subject       string            `json:"subject,omitempty"`
	EventID       string            `json:"event_id"`
	Topic         string            `json:"topic"`
	Payload       json.RawMessage   `json:"payload"`
	Meta          map[string]string `json:"meta,omitempty"`
	Attempts      int               `json:"attempts"`
	Reason        string            `json:"reason"`
	Error         string            `json:"error,omitempty"`
	DeadLetterAt  time.Time         `json:"dead_letter_at"`
}

type namedConsumerGroup struct {
	name string
	opts appkit.ConsumerOptions
	subs map[string][]appkit.EventHandler
}

type wireEnvelope struct {
	ID      string            `json:"id"`
	Topic   string            `json:"topic"`
	Payload json.RawMessage   `json:"payload"`
	Meta    map[string]string `json:"meta,omitempty"`
}

type resolvedRoute struct {
	topicPrefix   string
	streamName    string
	subjectPrefix string
	spec          StreamSpec
}

// Bus implements outbox.Bus and appkit.ManagedSubscriber over NATS JetStream.
type Bus struct {
	opts          Options
	streamName    string
	subjectPrefix string
	routes        []resolvedRoute
	concurrency   int
	batchSize     int
	ackWait       time.Duration
	maxDeliver    int
	maxAge        time.Duration
	dupWindow     time.Duration
	baseBackoff   time.Duration
	maxBackoff    time.Duration
	log           *slog.Logger

	subsMu    sync.RWMutex
	subs      map[string][]appkit.EventHandler
	namedSubs map[string]*namedConsumerGroup

	stateMu     sync.Mutex
	nc          *nats.Conn
	js          jetstream.JetStream
	consumeCtxs []jetstream.ConsumeContext
	connected   bool
	draining    bool
	closed      bool
	inFlightWG  sync.WaitGroup
}

var (
	_ outbox.Bus               = (*Bus)(nil)
	_ appkit.Subscriber        = (*Bus)(nil)
	_ appkit.NamedSubscriber   = (*Bus)(nil)
	_ appkit.ManagedSubscriber = (*Bus)(nil)
)

// New constructs a NATS JetStream EventBus with the supplied Options.
func New(opts Options) *Bus {
	stream := strings.TrimSpace(opts.StreamName)
	if stream == "" {
		stream = DefaultStreamName
	}
	prefix := strings.TrimSpace(opts.SubjectPrefix)
	if prefix == "" {
		prefix = DefaultSubjectPrefix
	}
	if !strings.HasSuffix(prefix, ".") {
		prefix += "."
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	batchSize := opts.BatchSize
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}
	ackWait := opts.AckWait
	if ackWait <= 0 {
		ackWait = defaultAckWait
	}
	maxDeliver := opts.MaxDeliver
	if maxDeliver <= 0 {
		maxDeliver = defaultMaxDeliver
	}
	maxAge := opts.MaxAge
	if maxAge <= 0 {
		maxAge = defaultMaxAge
	}
	dupWindow := opts.DupWindow
	if dupWindow <= 0 {
		dupWindow = defaultDupWindow
	}
	baseBackoff := opts.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = defaultBaseBackoff
	}
	maxBackoff := opts.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	return &Bus{
		opts:          opts,
		streamName:    stream,
		subjectPrefix: prefix,
		routes:        buildResolvedRoutes(prefix, opts.StreamRoutes),
		concurrency:   concurrency,
		batchSize:     batchSize,
		ackWait:       ackWait,
		maxDeliver:    maxDeliver,
		maxAge:        maxAge,
		dupWindow:     dupWindow,
		baseBackoff:   baseBackoff,
		maxBackoff:    maxBackoff,
		log:           log,
		subs:          make(map[string][]appkit.EventHandler),
		namedSubs:     make(map[string]*namedConsumerGroup),
	}
}

func buildResolvedRoutes(baseSubjectPrefix string, raw map[string]StreamSpec) []resolvedRoute {
	if len(raw) == 0 {
		return nil
	}
	// Strip the trailing dot before appending "_stream." (e.g. "appkit.events_stream.")
	// so routed streams use a distinct second token from "<base>>" ("appkit.events.>")
	// and never overlap or double-deliver in JetStream.
	routedBase := strings.TrimSuffix(baseSubjectPrefix, ".") + "_stream."
	out := make([]resolvedRoute, 0, len(raw))
	for rawPrefix, spec := range raw {
		topicPrefix := strings.TrimSpace(rawPrefix)
		streamName := strings.TrimSpace(spec.Name)
		if topicPrefix == "" || streamName == "" {
			continue
		}
		subPrefix := strings.TrimSpace(spec.SubjectPrefix)
		if subPrefix == "" {
			subPrefix = routedBase + strings.ToLower(sanitizeDurable(streamName)) + "."
		}
		if !strings.HasSuffix(subPrefix, ".") {
			subPrefix += "."
		}
		out = append(out, resolvedRoute{
			topicPrefix:   topicPrefix,
			streamName:    streamName,
			subjectPrefix: subPrefix,
			spec:          spec,
		})
	}
	// Sort longest prefix first so specific prefixes win over broader ones.
	slices.SortFunc(out, func(a, b resolvedRoute) int {
		if len(a.topicPrefix) != len(b.topicPrefix) {
			return len(b.topicPrefix) - len(a.topicPrefix)
		}
		return strings.Compare(a.topicPrefix, b.topicPrefix)
	})
	return out
}

func (b *Bus) routeForTopic(topic string) (streamName, subjectPrefix string) {
	trimmed := strings.TrimSpace(topic)
	for _, r := range b.routes {
		if strings.HasPrefix(trimmed, r.topicPrefix) {
			return r.streamName, r.subjectPrefix
		}
	}
	return b.streamName, b.subjectPrefix
}

func (b *Bus) streamConfigs() []jetstream.StreamConfig {
	configs := make([]jetstream.StreamConfig, 0, 1+len(b.routes))
	configs = append(configs, jetstream.StreamConfig{
		Name:       b.streamName,
		Subjects:   []string{b.subjectPrefix + ">"},
		Retention:  jetstream.LimitsPolicy,
		Storage:    jetstream.FileStorage,
		MaxAge:     b.maxAge,
		Duplicates: b.dupWindow,
	})
	if len(b.routes) == 0 {
		return configs
	}

	byStream := make(map[string]*jetstream.StreamConfig)
	streamOrder := make([]string, 0, len(b.routes))
	for _, r := range b.routes {
		if r.streamName == b.streamName {
			continue
		}
		retention := jetstream.LimitsPolicy
		if r.spec.WorkQueuePolicy {
			retention = jetstream.WorkQueuePolicy
		} else if r.spec.Retention != 0 {
			retention = r.spec.Retention
		}
		storage := r.spec.Storage
		if storage == 0 {
			storage = jetstream.FileStorage
		}
		maxAge := r.spec.MaxAge
		if maxAge <= 0 {
			maxAge = b.maxAge
		}
		dupWin := r.spec.DupWindow
		if dupWin <= 0 {
			dupWin = b.dupWindow
		}
		subj := r.subjectPrefix + ">"
		existing, ok := byStream[r.streamName]
		if !ok {
			byStream[r.streamName] = &jetstream.StreamConfig{
				Name:       r.streamName,
				Subjects:   []string{subj},
				Retention:  retention,
				Storage:    storage,
				MaxAge:     maxAge,
				Duplicates: dupWin,
			}
			streamOrder = append(streamOrder, r.streamName)
			continue
		}
		if !slices.Contains(existing.Subjects, subj) {
			existing.Subjects = append(existing.Subjects, subj)
		}
	}
	slices.Sort(streamOrder)
	for _, name := range streamOrder {
		configs = append(configs, *byStream[name])
	}
	return configs
}

func validateStreamConfigs(configs []jetstream.StreamConfig) error {
	type entry struct {
		stream  string
		pattern string
		prefix  string
	}
	var seen []entry
	for _, cfg := range configs {
		for _, subj := range cfg.Subjects {
			prefix := strings.TrimSuffix(subj, ">")
			for _, prev := range seen {
				if prev.stream == cfg.Name {
					continue
				}
				if prefix == prev.prefix || strings.HasPrefix(prefix, prev.prefix) || strings.HasPrefix(prev.prefix, prefix) {
					return fmt.Errorf("natsbus: stream %s subject %q overlaps stream %s subject %q", cfg.Name, subj, prev.stream, prev.pattern)
				}
			}
			seen = append(seen, entry{stream: cfg.Name, pattern: subj, prefix: prefix})
		}
	}
	return nil
}

// Subscribe registers a local handler for topic within this process's consumer group.
func (b *Bus) Subscribe(topic string, h appkit.EventHandler) {
	if strings.TrimSpace(topic) == "" || h == nil {
		return
	}
	b.subsMu.Lock()
	defer b.subsMu.Unlock()
	b.subs[topic] = append(b.subs[topic], h)
}

// SubscribeNamed registers a handler under an isolated named consumer group.
// Each distinct name gets its own JetStream durable consumer, concurrency pool,
// ack timeout, and max delivery budget so slow or failing channels never block others.
func (b *Bus) SubscribeNamed(name, topic string, h appkit.EventHandler, opts appkit.ConsumerOptions) {
	name = strings.TrimSpace(name)
	topic = strings.TrimSpace(topic)
	if name == "" || topic == "" || h == nil {
		return
	}
	b.subsMu.Lock()
	defer b.subsMu.Unlock()
	grp, ok := b.namedSubs[name]
	if !ok {
		grp = &namedConsumerGroup{
			name: name,
			opts: opts,
			subs: make(map[string][]appkit.EventHandler),
		}
		b.namedSubs[name] = grp
	} else {
		if opts.Concurrency > 0 {
			grp.opts.Concurrency = opts.Concurrency
		}
		if opts.MaxRetries > 0 {
			grp.opts.MaxRetries = opts.MaxRetries
		}
		if opts.AckTimeout > 0 {
			grp.opts.AckTimeout = opts.AckTimeout
		}
	}
	grp.subs[topic] = append(grp.subs[topic], h)
}

func (b *Bus) durableNameFor(consumerName string) string {
	if strings.TrimSpace(consumerName) == "" {
		return sanitizeDurable(b.opts.ConsumerGroup)
	}
	return sanitizeDurable(b.opts.ConsumerGroup + "_" + strings.TrimSpace(consumerName))
}

func (b *Bus) subjectForTopic(topic string) string {
	trimmed := strings.TrimSpace(topic)
	_, prefix := b.routeForTopic(trimmed)
	return prefix + trimmed
}

// Connect opens the NATS connection and ensures the JetStream stream exists.
func (b *Bus) Connect(ctx context.Context) error {
	if strings.TrimSpace(b.opts.URL) == "" {
		return errors.New("natsbus: NATS URL is required")
	}
	if strings.TrimSpace(b.opts.ConsumerGroup) == "" {
		return errors.New("natsbus: ConsumerGroup is required")
	}

	b.stateMu.Lock()
	if b.closed {
		b.stateMu.Unlock()
		return errors.New("natsbus: cannot connect a closed bus")
	}
	b.stateMu.Unlock()

	streamCfgs := b.streamConfigs()
	if err := validateStreamConfigs(streamCfgs); err != nil {
		return err
	}

	nc, err := nats.Connect(
		b.opts.URL,
		nats.Name("appkit-"+b.opts.ConsumerGroup),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(500*time.Millisecond),
	)
	if err != nil {
		return fmt.Errorf("natsbus: connect %s: %w", b.opts.URL, err)
	}
	js, err := jetstream.New(nc)
	if err != nil {
		nc.Close()
		return fmt.Errorf("natsbus: init jetstream: %w", err)
	}

	for _, streamCfg := range streamCfgs {
		if _, err := js.CreateOrUpdateStream(ctx, streamCfg); err != nil {
			nc.Close()
			return fmt.Errorf("natsbus: ensure stream %s: %w", streamCfg.Name, err)
		}
	}

	b.stateMu.Lock()
	if b.closed {
		b.stateMu.Unlock()
		nc.Close()
		return errors.New("natsbus: bus closed during connect")
	}
	b.nc = nc
	b.js = js
	b.connected = true
	b.draining = false
	b.stateMu.Unlock()
	return nil
}

// Publish serializes evt and publishes it durably to JetStream with Nats-Msg-Id dedup.
func (b *Bus) Publish(ctx context.Context, evt appkit.Event) error {
	topic := strings.TrimSpace(evt.Topic)
	if topic == "" {
		return errors.New("natsbus: event topic is required")
	}
	b.stateMu.Lock()
	js := b.js
	connected := b.connected
	closed := b.closed
	b.stateMu.Unlock()
	if closed || !connected || js == nil {
		return errors.New("natsbus: bus not connected")
	}

	eventID := strings.TrimSpace(evt.ID)
	if eventID == "" {
		eventID = uuid.NewString()
	}
	payload := evt.Payload
	if len(payload) == 0 {
		payload = json.RawMessage("null")
	}
	metaMap := callctx.ToMap(callctx.From(ctx), maps.Clone(evt.Meta))
	raw, err := json.Marshal(wireEnvelope{
		ID:      eventID,
		Topic:   topic,
		Payload: payload,
		Meta:    metaMap,
	})
	if err != nil {
		return fmt.Errorf("natsbus: marshal event: %w", err)
	}

	if _, err := js.Publish(ctx, b.subjectForTopic(topic), raw, jetstream.WithMsgID(eventID)); err != nil {
		return fmt.Errorf("natsbus: publish %s (%s): %w", topic, eventID, err)
	}
	return nil
}

type consumerPlan struct {
	consumerName string
	durable      string
	concurrency  int
	maxDeliver   int
	ackWait      time.Duration
	handlers     map[string][]appkit.EventHandler
}

func (b *Bus) buildConsumerPlans() []consumerPlan {
	b.subsMu.RLock()
	defer b.subsMu.RUnlock()

	var plans []consumerPlan
	if len(b.subs) > 0 {
		copied := make(map[string][]appkit.EventHandler, len(b.subs))
		for topic, hs := range b.subs {
			copied[topic] = slices.Clone(hs)
		}
		plans = append(plans, consumerPlan{
			consumerName: "",
			durable:      b.durableNameFor(""),
			concurrency:  b.concurrency,
			maxDeliver:   b.maxDeliver,
			ackWait:      b.ackWait,
			handlers:     copied,
		})
	}

	names := make([]string, 0, len(b.namedSubs))
	for name := range b.namedSubs {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		grp := b.namedSubs[name]
		if grp == nil || len(grp.subs) == 0 {
			continue
		}
		copied := make(map[string][]appkit.EventHandler, len(grp.subs))
		for topic, hs := range grp.subs {
			copied[topic] = slices.Clone(hs)
		}
		plans = append(plans, consumerPlan{
			consumerName: name,
			durable:      b.durableNameFor(name),
			concurrency:  cmp.Or(grp.opts.Concurrency, b.concurrency),
			maxDeliver:   cmp.Or(grp.opts.MaxRetries, b.maxDeliver),
			ackWait:      cmp.Or(grp.opts.AckTimeout, b.ackWait),
			handlers:     copied,
		})
	}
	return plans
}

// Run starts durable JetStream consumption for all locally subscribed topics until ctx is cancelled.
func (b *Bus) Run(ctx context.Context) error {
	plans := b.buildConsumerPlans()
	if len(plans) == 0 {
		<-ctx.Done()
		return nil
	}

	b.stateMu.Lock()
	js := b.js
	b.stateMu.Unlock()
	if js == nil {
		return errors.New("natsbus: bus not connected")
	}

	var ccs []jetstream.ConsumeContext
	stopAll := func() {
		for _, cc := range ccs {
			cc.Stop()
		}
	}

	for _, plan := range plans {
		topics := make([]string, 0, len(plan.handlers))
		for topic := range plan.handlers {
			topics = append(topics, topic)
		}
		slices.Sort(topics)

		streamSubjects := b.groupTopicsByStream(topics)
		streamNames := make([]string, 0, len(streamSubjects))
		for streamName := range streamSubjects {
			streamNames = append(streamNames, streamName)
		}
		slices.Sort(streamNames)

		maxPending := max(plan.concurrency*4, b.batchSize*2)
		sem := make(chan struct{}, plan.concurrency)
		p := plan

		for _, streamName := range streamNames {
			filterSubjects := streamSubjects[streamName]
			sn := streamName
			cons, err := js.CreateOrUpdateConsumer(ctx, sn, jetstream.ConsumerConfig{
				Durable:        p.durable,
				AckPolicy:      jetstream.AckExplicitPolicy,
				AckWait:        p.ackWait,
				MaxDeliver:     p.maxDeliver,
				FilterSubjects: filterSubjects,
				ReplayPolicy:   jetstream.ReplayInstantPolicy,
				MaxAckPending:  maxPending,
			})
			if err != nil {
				stopAll()
				return fmt.Errorf("natsbus: create consumer %s on %s: %w", p.durable, sn, err)
			}

			cc, err := cons.Consume(func(msg jetstream.Msg) {
				if b.isDraining() || ctx.Err() != nil {
					_ = msg.Nak()
					return
				}
				select {
				case sem <- struct{}{}:
				case <-ctx.Done():
					_ = msg.Nak()
					return
				}
				if !b.acquireInFlight() {
					<-sem
					_ = msg.Nak()
					return
				}
				go func(m jetstream.Msg) {
					defer func() {
						<-sem
						b.inFlightWG.Done()
					}()
					b.handleMsgForPlan(ctx, sn, p, m)
				}(msg)
			}, jetstream.PullMaxMessages(maxPending))
			if err != nil {
				stopAll()
				return fmt.Errorf("natsbus: consume %s on %s: %w", p.durable, sn, err)
			}
			ccs = append(ccs, cc)
		}
	}

	b.stateMu.Lock()
	b.consumeCtxs = ccs
	b.stateMu.Unlock()

	<-ctx.Done()
	stopAll()
	return nil
}

func (b *Bus) groupTopicsByStream(topics []string) map[string][]string {
	grouped := make(map[string][]string)
	for _, topic := range topics {
		streamName, _ := b.routeForTopic(topic)
		grouped[streamName] = append(grouped[streamName], b.subjectForTopic(topic))
	}
	return grouped
}

func (b *Bus) topicFromSubject(subject string) string {
	for _, r := range b.routes {
		if strings.HasPrefix(subject, r.subjectPrefix) {
			return strings.TrimPrefix(subject, r.subjectPrefix)
		}
	}
	return strings.TrimPrefix(subject, b.subjectPrefix)
}

func (b *Bus) handleMsgForPlan(ctx context.Context, streamName string, plan consumerPlan, msg jetstream.Msg) {
	var env wireEnvelope
	if err := json.Unmarshal(msg.Data(), &env); err != nil {
		b.log.Error("natsbus: invalid envelope JSON, terminating message", "subject", msg.Subject(), "err", err)
		b.emitDeadLetter(ctx, DeadLetterRecord{
			ConsumerGroup: b.opts.ConsumerGroup,
			ConsumerName:  plan.consumerName,
			Stream:        streamName,
			Subject:       msg.Subject(),
			Attempts:      1,
			Reason:        "invalid_envelope_json",
			Err:           err,
		})
		_ = msg.TermWithReason("invalid envelope JSON")
		return
	}
	topic := strings.TrimSpace(env.Topic)
	if topic == "" {
		topic = b.topicFromSubject(msg.Subject())
	}

	handlers := plan.handlers[topic]
	if len(handlers) == 0 {
		_ = msg.Ack()
		return
	}

	evtCtx := callctx.Merge(ctx, callctx.FromMap(env.Meta))
	evt := appkit.Event{
		ID:      env.ID,
		Topic:   topic,
		Payload: env.Payload,
		Meta:    env.Meta,
	}

	for _, h := range handlers {
		if err := invokeSafe(evtCtx, h, evt); err != nil {
			attempt := 1
			if meta, merr := msg.Metadata(); merr == nil && meta.NumDelivered > 0 {
				attempt = int(meta.NumDelivered)
			}
			if outbox.IsPermanent(err) {
				b.log.Error("natsbus: permanent handler error, terminating message",
					"group", b.opts.ConsumerGroup, "consumer", plan.consumerName,
					"topic", topic, "event_id", evt.ID, "attempt", attempt, "err", err)
				b.emitDeadLetter(evtCtx, DeadLetterRecord{
					ConsumerGroup: b.opts.ConsumerGroup,
					ConsumerName:  plan.consumerName,
					Stream:        streamName,
					Subject:       msg.Subject(),
					Event:         evt,
					Attempts:      attempt,
					Reason:        "permanent_error",
					Err:           err,
				})
				_ = msg.TermWithReason("permanent error: " + err.Error())
				return
			}
			if plan.maxDeliver > 0 && attempt >= plan.maxDeliver {
				b.log.Error("natsbus: max deliveries exhausted, dead-lettering message",
					"group", b.opts.ConsumerGroup, "consumer", plan.consumerName,
					"topic", topic, "event_id", evt.ID, "attempts", attempt, "err", err)
				b.emitDeadLetter(evtCtx, DeadLetterRecord{
					ConsumerGroup: b.opts.ConsumerGroup,
					ConsumerName:  plan.consumerName,
					Stream:        streamName,
					Subject:       msg.Subject(),
					Event:         evt,
					Attempts:      attempt,
					Reason:        "max_deliveries_exhausted",
					Err:           err,
				})
				_ = msg.TermWithReason("max deliveries exhausted")
				return
			}
			delay := computeBackoff(b.baseBackoff, b.maxBackoff, attempt-1)
			b.log.Warn("natsbus: handler error, scheduling retry",
				"group", b.opts.ConsumerGroup, "consumer", plan.consumerName,
				"topic", topic, "event_id", evt.ID,
				"attempt", attempt, "delay", delay, "err", err)
			_ = msg.NakWithDelay(delay)
			return
		}
	}
	if err := msg.Ack(); err != nil {
		b.log.Warn("natsbus: ack failed", "topic", topic, "event_id", evt.ID, "err", err)
	}
}

func (b *Bus) emitDeadLetter(ctx context.Context, rec DeadLetterRecord) {
	if prefix := strings.TrimSpace(b.opts.DeadLetterPrefix); prefix != "" {
		if !strings.HasSuffix(prefix, ".") {
			prefix += "."
		}
		b.stateMu.Lock()
		nc := b.nc
		b.stateMu.Unlock()
		if nc != nil && nc.IsConnected() {
			env := deadLetterEnvelope{
				ConsumerGroup: rec.ConsumerGroup,
				ConsumerName:  rec.ConsumerName,
				Stream:        rec.Stream,
				Subject:       rec.Subject,
				EventID:       rec.Event.ID,
				Topic:         rec.Event.Topic,
				Payload:       rec.Event.Payload,
				Meta:          rec.Event.Meta,
				Attempts:      rec.Attempts,
				Reason:        rec.Reason,
				DeadLetterAt:  time.Now().UTC(),
			}
			if rec.Err != nil {
				env.Error = rec.Err.Error()
			}
			if raw, err := json.Marshal(env); err == nil {
				dlqSubject := prefix + cmp.Or(strings.TrimSpace(rec.Event.Topic), "unknown")
				if pubErr := nc.Publish(dlqSubject, raw); pubErr != nil {
					b.log.Warn("natsbus: publish dead letter failed", "subject", dlqSubject, "err", pubErr)
				}
			}
		}
	}
	if b.opts.OnDeadLetter != nil {
		b.opts.OnDeadLetter(ctx, rec)
	}
}

func invokeSafe(ctx context.Context, h appkit.EventHandler, evt appkit.Event) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("natsbus: handler panic: %v\n%s", r, string(debug.Stack()))
		}
	}()
	return h(ctx, evt)
}

func computeBackoff(base, maxDur time.Duration, attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	d := base
	for i := 0; i < attempt && d < maxDur; i++ {
		d *= 2
	}
	if d > maxDur {
		d = maxDur
	}
	return d
}

// Ready reports whether the NATS connection is established and active.
func (b *Bus) Ready(context.Context) error {
	b.stateMu.Lock()
	nc := b.nc
	connected := b.connected
	draining := b.draining
	closed := b.closed
	b.stateMu.Unlock()

	if closed {
		return errors.New("natsbus: closed")
	}
	if draining {
		return errors.New("natsbus: draining")
	}
	if !connected || nc == nil || !nc.IsConnected() {
		return errors.New("natsbus: not connected")
	}
	return nil
}

// Drain stops receiving new messages and waits for in-flight handlers within ctx.
func (b *Bus) Drain(ctx context.Context) error {
	b.stateMu.Lock()
	b.draining = true
	ccs := slices.Clone(b.consumeCtxs)
	b.stateMu.Unlock()

	for _, cc := range ccs {
		cc.Stop()
	}
	done := make(chan struct{})
	go func() {
		b.inFlightWG.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("natsbus: drain timed out: %w", ctx.Err())
	}
}

// Close releases NATS resources owned by the bus.
func (b *Bus) Close(context.Context) error {
	b.stateMu.Lock()
	if b.closed {
		b.stateMu.Unlock()
		return nil
	}
	b.closed = true
	b.connected = false
	ccs := b.consumeCtxs
	b.consumeCtxs = nil
	nc := b.nc
	b.nc = nil
	b.js = nil
	b.stateMu.Unlock()

	for _, cc := range ccs {
		cc.Stop()
	}
	if nc != nil {
		nc.Close()
	}
	return nil
}

func (b *Bus) isDraining() bool {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	return b.draining || b.closed
}

func (b *Bus) acquireInFlight() bool {
	b.stateMu.Lock()
	defer b.stateMu.Unlock()
	if b.draining || b.closed {
		return false
	}
	b.inFlightWG.Add(1)
	return true
}

func sanitizeDurable(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "appkit-consumer"
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' {
			out.WriteByte(c)
		} else {
			out.WriteByte('_')
		}
	}
	return out.String()
}
