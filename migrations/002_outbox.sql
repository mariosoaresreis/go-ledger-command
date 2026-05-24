-- migrations/002_outbox.sql
-- Transactional Outbox table for reliable Kafka event delivery.
--
-- How it works:
--   1. Business data (transaction, account) + outbox row are written in ONE atomic DB tx.
--   2. A background relay claims rows (processing_at), publishes to Kafka, marks published_at.
--   3. If the relay crashes before marking published, the processing_at timeout (5 min)
--      makes the row available again — guaranteeing at-least-once delivery.
--
-- Consumers MUST be idempotent (use event.id for deduplication).

CREATE TABLE IF NOT EXISTS outbox_events (
    id             UUID        PRIMARY KEY,
    event_type     TEXT        NOT NULL,
    aggregate_id   UUID        NOT NULL,
    aggregate_type TEXT        NOT NULL,
    payload        JSONB       NOT NULL,
    occurred_at    TIMESTAMPTZ NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    processing_at  TIMESTAMPTZ,   -- set by relay when claiming; NULL = available
    published_at   TIMESTAMPTZ    -- set by relay after Kafka ack; NULL = not yet published
);

-- Partial index on pending rows only — stays tiny and fast as published rows grow.
CREATE INDEX IF NOT EXISTS idx_outbox_pending
    ON outbox_events (created_at ASC)
    WHERE published_at IS NULL;

