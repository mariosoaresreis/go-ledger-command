// Package outbox provides the transactional outbox relay.
//
// The relay bridges the outbox_events table (written atomically with business
// data) and Kafka (the external event broker).
//
// Flow:
//   1. Relay polls the DB every PollInterval.
//   2. FetchAndClaim atomically marks a batch of pending events as "in-progress"
//      using FOR UPDATE SKIP LOCKED — safe for multi-instance deployments.
//   3. Each event is published to Kafka individually; failures are logged and
//      retried on the next poll cycle (at-least-once delivery).
//   4. Successfully published events are marked with published_at = NOW().
//   5. Events claimed >5 min ago (crashed relay) are automatically re-claimed.
package outbox

import (
	"context"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/ports"
)

const (
	defaultPollInterval = 500 * time.Millisecond
	defaultBatchSize    = 100
)

// Relay polls the outbox table and forwards pending events to Kafka.
type Relay struct {
	outbox       ports.OutboxRepository
	pub          ports.EventPublisher
	log          *zap.Logger
	pollInterval time.Duration
	batchSize    int
}

// NewRelay creates a Relay with sensible defaults.
// pollInterval: how often to check for new events (default 500ms).
// batchSize:    max events per poll cycle (default 100).
func NewRelay(
	outbox ports.OutboxRepository,
	pub ports.EventPublisher,
	log *zap.Logger,
	pollInterval time.Duration,
	batchSize int,
) *Relay {
	if pollInterval <= 0 {
		pollInterval = defaultPollInterval
	}
	if batchSize <= 0 {
		batchSize = defaultBatchSize
	}
	return &Relay{
		outbox:       outbox,
		pub:          pub,
		log:          log,
		pollInterval: pollInterval,
		batchSize:    batchSize,
	}
}

// Run starts the relay loop. It blocks until ctx is cancelled (e.g. on shutdown).
// Intended to be launched as a goroutine: go relay.Run(ctx).
func (r *Relay) Run(ctx context.Context) {
	r.log.Info("outbox relay started",
		zap.Duration("poll_interval", r.pollInterval),
		zap.Int("batch_size", r.batchSize),
	)

	ticker := time.NewTicker(r.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			r.log.Info("outbox relay stopped")
			return
		case <-ticker.C:
			r.tick(ctx)
		}
	}
}

// tick performs one poll-and-publish cycle.
func (r *Relay) tick(ctx context.Context) {
	events, err := r.outbox.FetchAndClaim(ctx, r.batchSize)
	if err != nil {
		r.log.Error("outbox: failed to fetch pending events", zap.Error(err))
		return
	}
	if len(events) == 0 {
		return
	}

	r.log.Debug("outbox: publishing batch", zap.Int("count", len(events)))

	var published []uuid.UUID

	for _, evt := range events {
		if err := r.pub.Publish(ctx, evt); err != nil {
			// Log and skip — the event stays unclaimed; next tick will retry.
			r.log.Error("outbox: kafka publish failed — will retry",
				zap.String("event_id", evt.ID.String()),
				zap.String("event_type", string(evt.Type)),
				zap.Error(err),
			)
			continue
		}
		published = append(published, evt.ID)
	}

	if len(published) == 0 {
		return
	}

	if err := r.outbox.MarkPublished(ctx, published); err != nil {
		// The events were delivered to Kafka but we couldn't mark them in the DB.
		// On the next poll they will be re-published (duplicate delivery to Kafka).
		// Consumers MUST deduplicate using event.id — this is the at-least-once
		// contract of the outbox pattern.
		r.log.Error("outbox: failed to mark events as published — duplicates possible",
			zap.Int("count", len(published)),
			zap.Error(err),
		)
		return
	}

	r.log.Info("outbox: batch published",
		zap.Int("published", len(published)),
		zap.Int("failed", len(events)-len(published)),
	)
}

// noopOutboxRelay is returned by NopRelay for testing/local dev without a real
// outbox table (e.g. when running without the 002_outbox migration).
type noopPublisher struct{}

func (noopPublisher) Publish(_ context.Context, _ domain.Event) error { return nil }

