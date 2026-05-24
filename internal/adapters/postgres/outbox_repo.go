// Package postgres implements ports.OutboxRepository using pgx.
package postgres

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
)

// OutboxRepo reads and manages the outbox_events table.
// It is the only adapter that the outbox relay talks to.
type OutboxRepo struct {
	db *pgxpool.Pool
}

func NewOutboxRepo(db *pgxpool.Pool) *OutboxRepo { return &OutboxRepo{db: db} }

// FetchAndClaim atomically claims up to limit pending outbox events.
//
// It uses a CTE with FOR UPDATE SKIP LOCKED so that in a horizontally-scaled
// deployment, concurrent relay instances never process the same event twice.
// Events whose processing_at is older than 5 minutes are reclaimed automatically,
// which recovers from relay crashes without manual intervention.
func (r *OutboxRepo) FetchAndClaim(ctx context.Context, limit int) ([]domain.Event, error) {
	rows, err := r.db.Query(ctx, `
		UPDATE outbox_events
		SET    processing_at = NOW()
		WHERE  id IN (
		    SELECT id
		    FROM   outbox_events
		    WHERE  published_at   IS NULL
		    AND    (processing_at IS NULL
		            OR processing_at < NOW() - INTERVAL '5 minutes')
		    ORDER  BY created_at ASC
		    LIMIT  $1
		    FOR UPDATE SKIP LOCKED
		)
		RETURNING id, event_type, aggregate_id, aggregate_type, payload, occurred_at`,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("fetch outbox events: %w", err)
	}
	defer rows.Close()

	var events []domain.Event
	for rows.Next() {
		var (
			id, aggID     uuid.UUID
			eventType     string
			aggType       string
			rawPayload    []byte
			occurredAt    any
		)
		if err := rows.Scan(&id, &eventType, &aggID, &aggType, &rawPayload, &occurredAt); err != nil {
			return nil, fmt.Errorf("scan outbox row: %w", err)
		}

		// Payload is stored as JSONB. Wrapping it in json.RawMessage allows
		// the Kafka publisher to embed it as-is when re-serialising the Event
		// envelope — no double-encoding.
		events = append(events, domain.Event{
			ID:            id,
			Type:          domain.EventType(eventType),
			AggregateID:   aggID,
			AggregateType: aggType,
			Payload:       json.RawMessage(rawPayload),
		})
	}
	return events, rows.Err()
}

// MarkPublished stamps the given event IDs as successfully delivered to Kafka.
// Called by the relay after it receives an ack from the broker.
func (r *OutboxRepo) MarkPublished(ctx context.Context, ids []uuid.UUID) error {
	_, err := r.db.Exec(ctx,
		`UPDATE outbox_events SET published_at = NOW() WHERE id = ANY($1)`, ids)
	if err != nil {
		return fmt.Errorf("mark outbox published: %w", err)
	}
	return nil
}

