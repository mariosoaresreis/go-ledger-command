// Package postgres implements ports.WriteRepository using pgx.
package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
)

// Repo is the Postgres write adapter.
type Repo struct {
	db *pgxpool.Pool
}

func New(db *pgxpool.Pool) *Repo { return &Repo{db: db} }

// ── Account ───────────────────────────────────────────────────────────────────

// SaveAccount persists the account. If events are provided they are written to
// the outbox_events table inside the same database transaction.
func (r *Repo) SaveAccount(ctx context.Context, a *domain.Account, events ...domain.Event) error {
	if len(events) == 0 {
		_, err := r.db.Exec(ctx, `
			INSERT INTO accounts
			  (id, owner_id, currency, balance, hold_balance, active, created_at, updated_at, version)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			a.ID, a.OwnerID, string(a.Currency),
			a.Balance.String(), a.HoldBalance.String(),
			a.Active, a.CreatedAt, a.UpdatedAt, a.Version,
		)
		return err
	}
	// Wrap in a transaction so the account row and outbox entries are atomic.
	return pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{}, func(dbtx pgx.Tx) error {
		if _, err := dbtx.Exec(ctx, `
			INSERT INTO accounts
			  (id, owner_id, currency, balance, hold_balance, active, created_at, updated_at, version)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			a.ID, a.OwnerID, string(a.Currency),
			a.Balance.String(), a.HoldBalance.String(),
			a.Active, a.CreatedAt, a.UpdatedAt, a.Version,
		); err != nil {
			return err
		}
		return appendOutboxEvents(ctx, dbtx, events)
	})
}

func (r *Repo) GetAccountByID(ctx context.Context, id uuid.UUID) (*domain.Account, error) {
	row := r.db.QueryRow(ctx, `
		SELECT id,owner_id,currency,balance,hold_balance,active,created_at,updated_at,version
		FROM accounts WHERE id=$1`, id)
	return scanAccount(row)
}

// GetAccountsByIDs returns accounts sorted by ID (for deterministic lock order).
// Uses FOR UPDATE so the caller's transaction holds row locks.
func (r *Repo) GetAccountsByIDs(ctx context.Context, ids []uuid.UUID) ([]*domain.Account, error) {
	rows, err := r.db.Query(ctx, `
		SELECT id,owner_id,currency,balance,hold_balance,active,created_at,updated_at,version
		FROM accounts
		WHERE id = ANY($1)
		ORDER BY id
		FOR UPDATE`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Account
	for rows.Next() {
		a, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ── Transaction ───────────────────────────────────────────────────────────────

func (r *Repo) GetTransactionByID(ctx context.Context, id uuid.UUID) (*domain.Transaction, error) {
	row := r.db.QueryRow(ctx, `
		SELECT id,idempotency_key,debit_account_id,credit_account_id,
		       amount,currency,description,status,reversal_of_id,created_at,updated_at
		FROM transactions WHERE id=$1`, id)
	return scanTx(row)
}

func (r *Repo) GetTransactionByIdempotencyKey(ctx context.Context, key string) (*domain.Transaction, error) {
	row := r.db.QueryRow(ctx, `
		SELECT id,idempotency_key,debit_account_id,credit_account_id,
		       amount,currency,description,status,reversal_of_id,created_at,updated_at
		FROM transactions WHERE idempotency_key=$1`, key)
	return scanTx(row)
}

// SaveTransaction atomically persists the transaction row, its ledger entries,
// account balance updates, and any domain events in the outbox — all in a single
// SERIALIZABLE database transaction with optimistic-version checking on accounts.
func (r *Repo) SaveTransaction(ctx context.Context, tx *domain.Transaction, debit, credit *domain.Account, events ...domain.Event) error {
	return pgx.BeginTxFunc(ctx, r.db, pgx.TxOptions{IsoLevel: pgx.Serializable}, func(dbtx pgx.Tx) error {
		// Upsert the transaction (idempotent on id conflict).
		if _, err := dbtx.Exec(ctx, `
			INSERT INTO transactions
			  (id,idempotency_key,debit_account_id,credit_account_id,
			   amount,currency,description,status,reversal_of_id,created_at,updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
			ON CONFLICT (id) DO UPDATE
			  SET status=EXCLUDED.status, updated_at=EXCLUDED.updated_at`,
			tx.ID, tx.IdempotencyKey, tx.DebitAccountID, tx.CreditAccountID,
			tx.Amount.String(), string(tx.Currency), tx.Description, string(tx.Status),
			tx.ReversalOfID, tx.CreatedAt, tx.UpdatedAt,
		); err != nil {
			return fmt.Errorf("insert transaction: %w", err)
		}

		// Append ledger entries (pure insert — never updated).
		for _, e := range tx.Entries {
			if _, err := dbtx.Exec(ctx, `
				INSERT INTO ledger_entries
				  (id,account_id,transaction_id,type,
				   amount,balance_before,balance_after,currency,description,created_at)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
				e.ID, e.AccountID, e.TransactionID, string(e.Type),
				e.Amount.String(), e.BalanceBefore.String(), e.BalanceAfter.String(),
				string(e.Currency), e.Description, e.CreatedAt,
			); err != nil {
				return fmt.Errorf("insert entry %s: %w", e.ID, err)
			}
		}

		// Bump account balances with optimistic-version guard.
		for _, acc := range []*domain.Account{debit, credit} {
			if acc == nil {
				continue
			}
			tag, err := dbtx.Exec(ctx, `
				UPDATE accounts
				SET balance=$1, hold_balance=$2, updated_at=$3, version=version+1
				WHERE id=$4 AND version=$5`,
				acc.Balance.String(), acc.HoldBalance.String(), acc.UpdatedAt, acc.ID, acc.Version,
			)
			if err != nil {
				return fmt.Errorf("update account %s: %w", acc.ID, err)
			}
			if tag.RowsAffected() == 0 {
				return fmt.Errorf("optimistic lock conflict on account %s", acc.ID)
			}
		}

		// ── Outbox: write domain events inside the same SERIALIZABLE tx ──────
		// This is the core of the Transactional Outbox Pattern: events and
		// business state are committed atomically — no event is ever lost.
		return appendOutboxEvents(ctx, dbtx, events)
	})
}

// ── Outbox helper ─────────────────────────────────────────────────────────────

// appendOutboxEvents inserts domain events into the outbox_events table using
// the given in-flight transaction. The payload is stored as JSONB so the relay
// can forward it to Kafka without re-serialising business objects.
func appendOutboxEvents(ctx context.Context, tx pgx.Tx, events []domain.Event) error {
	for _, e := range events {
		payload, err := json.Marshal(e.Payload)
		if err != nil {
			return fmt.Errorf("marshal outbox payload for event %s: %w", e.ID, err)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbox_events
			  (id, event_type, aggregate_id, aggregate_type, payload, occurred_at)
			VALUES ($1, $2, $3, $4, $5, $6)`,
			e.ID, string(e.Type), e.AggregateID, e.AggregateType,
			payload, e.OccurredAt,
		); err != nil {
			return fmt.Errorf("insert outbox event %s: %w", e.ID, err)
		}
	}
	return nil
}

// ── scanners ──────────────────────────────────────────────────────────────────

type scanner interface{ Scan(...any) error }

func scanAccount(s scanner) (*domain.Account, error) {
	var (
		id, ownerID          uuid.UUID
		cur                  string
		bal, hold            string
		active               bool
		createdAt, updatedAt any
		version              int
	)
	if err := s.Scan(&id, &ownerID, &cur, &bal, &hold, &active, &createdAt, &updatedAt, &version); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrAccountNotFound
		}
		return nil, err
	}
	b, _ := decimal.NewFromString(bal)
	h, _ := decimal.NewFromString(hold)
	return &domain.Account{
		ID:          id,
		OwnerID:     ownerID,
		Currency:    domain.Currency(cur),
		Balance:     b,
		HoldBalance: h,
		Active:      active,
		Version:     version,
	}, nil
}

func scanTx(s scanner) (*domain.Transaction, error) {
	var (
		id, debitID, creditID    uuid.UUID
		ikey, cur, desc, status  string
		amt                      string
		reversalOfID             *uuid.UUID
		createdAt, updatedAt     any
	)
	if err := s.Scan(&id, &ikey, &debitID, &creditID,
		&amt, &cur, &desc, &status, &reversalOfID, &createdAt, &updatedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, domain.ErrTxNotFound
		}
		return nil, err
	}
	a, _ := decimal.NewFromString(amt)
	return &domain.Transaction{
		ID:              id,
		IdempotencyKey:  ikey,
		DebitAccountID:  debitID,
		CreditAccountID: creditID,
		Amount:          a,
		Currency:        domain.Currency(cur),
		Description:     desc,
		Status:          domain.TxStatus(status),
		ReversalOfID:    reversalOfID,
	}, nil
}
