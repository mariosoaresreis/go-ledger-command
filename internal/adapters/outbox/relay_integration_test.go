//go:build integration
// +build integration

package outbox

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.uber.org/zap"

	pgadapter "github.com/mariosoaresreis/go-ledger-command/internal/adapters/postgres"
	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/ports"
)

var relayTestPool *pgxpool.Pool

func TestMain(m *testing.M) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://ledger:ledger@localhost:5432/ledger_command_test"
	}

	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		panic(err)
	}
	cfg.MaxConns = 5

	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		panic(err)
	}
	defer pool.Close()

	relayTestPool = pool

	if err := ensureOutboxSchema(context.Background(), pool); err != nil {
		panic(err)
	}

	code := m.Run()
	os.Exit(code)
}

func ensureOutboxSchema(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS outbox_events (
			id             UUID        PRIMARY KEY,
			event_type     TEXT        NOT NULL,
			aggregate_id   UUID        NOT NULL,
			aggregate_type TEXT        NOT NULL,
			payload        JSONB       NOT NULL,
			occurred_at    TIMESTAMPTZ NOT NULL,
			created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			processing_at  TIMESTAMPTZ,
			published_at   TIMESTAMPTZ
		);
		CREATE INDEX IF NOT EXISTS idx_outbox_pending
			ON outbox_events (created_at ASC)
			WHERE published_at IS NULL;
	`)
	return err
}

func truncateOutbox(t *testing.T) {
	t.Helper()
	_, err := relayTestPool.Exec(context.Background(), `TRUNCATE outbox_events`)
	if err != nil {
		t.Fatalf("truncate outbox: %v", err)
	}
}

func insertOutboxEvent(t *testing.T, id uuid.UUID, processingAtSQL string) {
	t.Helper()
	query := `
		INSERT INTO outbox_events
		  (id, event_type, aggregate_id, aggregate_type, payload, occurred_at, processing_at)
		VALUES ($1, 'transaction.posted', $2, 'Transaction', '{}'::jsonb, NOW(), ` + processingAtSQL + `)
	`
	_, err := relayTestPool.Exec(context.Background(), query, id, uuid.New())
	if err != nil {
		t.Fatalf("insert outbox event: %v", err)
	}
}

func makeProcessingStale(t *testing.T, id uuid.UUID) {
	t.Helper()
	_, err := relayTestPool.Exec(context.Background(),
		`UPDATE outbox_events SET processing_at = NOW() - INTERVAL '6 minutes' WHERE id = $1`, id)
	if err != nil {
		t.Fatalf("set stale processing_at: %v", err)
	}
}

func isPublished(t *testing.T, id uuid.UUID) bool {
	t.Helper()
	var publishedAt *time.Time
	err := relayTestPool.QueryRow(context.Background(),
		`SELECT published_at FROM outbox_events WHERE id = $1`, id).Scan(&publishedAt)
	if err != nil {
		t.Fatalf("query published_at: %v", err)
	}
	return publishedAt != nil
}

type recordingPublisher struct {
	failFor map[uuid.UUID]int
	hits    map[uuid.UUID]int
}

func newRecordingPublisher() *recordingPublisher {
	return &recordingPublisher{
		failFor: map[uuid.UUID]int{},
		hits:    map[uuid.UUID]int{},
	}
}

func (p *recordingPublisher) Publish(_ context.Context, event domain.Event) error {
	if p.failFor[event.ID] > 0 {
		p.failFor[event.ID]--
		return errors.New("simulated publish failure")
	}
	p.hits[event.ID]++
	return nil
}

type flakyOutboxRepo struct {
	inner        ports.OutboxRepository
	failMarkLeft int
}

func (r *flakyOutboxRepo) FetchAndClaim(ctx context.Context, limit int) ([]domain.Event, error) {
	return r.inner.FetchAndClaim(ctx, limit)
}

func (r *flakyOutboxRepo) MarkPublished(ctx context.Context, ids []uuid.UUID) error {
	if r.failMarkLeft > 0 {
		r.failMarkLeft--
		return errors.New("simulated mark published failure")
	}
	return r.inner.MarkPublished(ctx, ids)
}

func TestRelayRetryAfterPublishFailure(t *testing.T) {
	truncateOutbox(t)

	eventID := uuid.New()
	insertOutboxEvent(t, eventID, "NULL")

	repo := pgadapter.NewOutboxRepo(relayTestPool)
	pub := newRecordingPublisher()
	pub.failFor[eventID] = 1

	relay := NewRelay(repo, pub, zap.NewNop(), time.Millisecond, 10)
	ctx := context.Background()

	// First tick claims event but publish fails.
	relay.tick(ctx)
	if pub.hits[eventID] != 0 {
		t.Fatalf("expected 0 successful publishes after first tick, got %d", pub.hits[eventID])
	}
	if isPublished(t, eventID) {
		t.Fatal("event should not be marked published after failed publish")
	}

	// Simulate claim timeout / relay crash recovery window.
	makeProcessingStale(t, eventID)

	// Second tick retries and should publish successfully.
	relay.tick(ctx)
	if pub.hits[eventID] != 1 {
		t.Fatalf("expected 1 successful publish after retry, got %d", pub.hits[eventID])
	}
	if !isPublished(t, eventID) {
		t.Fatal("event should be marked published after successful retry")
	}
}

func TestRelayDuplicateDeliveryWhenMarkPublishedFails(t *testing.T) {
	truncateOutbox(t)

	eventID := uuid.New()
	insertOutboxEvent(t, eventID, "NULL")

	innerRepo := pgadapter.NewOutboxRepo(relayTestPool)
	repo := &flakyOutboxRepo{inner: innerRepo, failMarkLeft: 1}
	pub := newRecordingPublisher()

	relay := NewRelay(repo, pub, zap.NewNop(), time.Millisecond, 10)
	ctx := context.Background()

	// First tick publishes successfully but DB mark fails.
	relay.tick(ctx)
	if pub.hits[eventID] != 1 {
		t.Fatalf("expected 1 successful publish on first tick, got %d", pub.hits[eventID])
	}
	if isPublished(t, eventID) {
		t.Fatal("event should remain unpublished when mark published fails")
	}

	// Make claim stale so next tick can reclaim and republish.
	makeProcessingStale(t, eventID)
	relay.tick(ctx)

	if pub.hits[eventID] != 2 {
		t.Fatalf("expected duplicate publish (2 total), got %d", pub.hits[eventID])
	}
	if !isPublished(t, eventID) {
		t.Fatal("event should eventually be marked published")
	}
}

func TestRelayRecoversStaleClaimsFromCrashedWorker(t *testing.T) {
	truncateOutbox(t)

	eventID := uuid.New()
	// Looks like it was claimed recently by another (now crashed) worker.
	insertOutboxEvent(t, eventID, "NOW()")

	repo := pgadapter.NewOutboxRepo(relayTestPool)
	pub := newRecordingPublisher()
	relay := NewRelay(repo, pub, zap.NewNop(), time.Millisecond, 10)
	ctx := context.Background()

	// Fresh claim should not be processed yet.
	relay.tick(ctx)
	if pub.hits[eventID] != 0 {
		t.Fatalf("expected 0 publishes for fresh claim, got %d", pub.hits[eventID])
	}

	// After claim timeout, relay should recover and process it.
	makeProcessingStale(t, eventID)
	relay.tick(ctx)
	if pub.hits[eventID] != 1 {
		t.Fatalf("expected 1 publish after stale-claim recovery, got %d", pub.hits[eventID])
	}
	if !isPublished(t, eventID) {
		t.Fatal("event should be marked published after stale-claim recovery")
	}
}

