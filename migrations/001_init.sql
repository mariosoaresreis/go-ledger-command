-- migrations/001_init.sql
-- Write-side schema for the ledger command service.
-- Append-only: ledger_entries are NEVER updated.
-- Accounts use optimistic locking (version column).

CREATE EXTENSION IF NOT EXISTS "pgcrypto";

-- ── accounts ──────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS accounts (
    id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id      UUID        NOT NULL,
    currency      CHAR(3)     NOT NULL,
    balance       NUMERIC(20,8) NOT NULL DEFAULT 0
                  CONSTRAINT balance_non_negative CHECK (balance >= 0),
    hold_balance  NUMERIC(20,8) NOT NULL DEFAULT 0
                  CONSTRAINT hold_non_negative    CHECK (hold_balance >= 0),
    active        BOOLEAN     NOT NULL DEFAULT TRUE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    version       INT         NOT NULL DEFAULT 1
);

CREATE INDEX IF NOT EXISTS idx_accounts_owner_id ON accounts (owner_id);

-- ── transactions ──────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS transactions (
    id                 UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    idempotency_key    TEXT        NOT NULL,
    debit_account_id   UUID        NOT NULL REFERENCES accounts(id),
    credit_account_id  UUID        NOT NULL REFERENCES accounts(id),
    amount             NUMERIC(20,8) NOT NULL
                       CONSTRAINT amount_positive CHECK (amount > 0),
    currency           CHAR(3)     NOT NULL,
    description        TEXT,
    status             TEXT        NOT NULL
                       CONSTRAINT valid_status
                       CHECK (status IN ('PENDING','POSTED','REVERSED','FAILED')),
    reversal_of_id     UUID        REFERENCES transactions(id),
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT different_accounts CHECK (debit_account_id <> credit_account_id)
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_tx_idempotency_key
    ON transactions (idempotency_key);

CREATE INDEX IF NOT EXISTS idx_tx_debit_account
    ON transactions (debit_account_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_tx_credit_account
    ON transactions (credit_account_id, created_at DESC);

-- ── ledger_entries ────────────────────────────────────────────────────────────
-- Immutable append-only log. One DEBIT + one CREDIT per transaction.

CREATE TABLE IF NOT EXISTS ledger_entries (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id      UUID        NOT NULL REFERENCES accounts(id),
    transaction_id  UUID        NOT NULL REFERENCES transactions(id),
    type            TEXT        NOT NULL
                    CONSTRAINT valid_type CHECK (type IN ('DEBIT','CREDIT','REVERSAL')),
    amount          NUMERIC(20,8) NOT NULL,
    balance_before  NUMERIC(20,8) NOT NULL,
    balance_after   NUMERIC(20,8) NOT NULL,
    currency        CHAR(3)     NOT NULL,
    description     TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_entries_account_id
    ON ledger_entries (account_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_entries_transaction_id
    ON ledger_entries (transaction_id);
