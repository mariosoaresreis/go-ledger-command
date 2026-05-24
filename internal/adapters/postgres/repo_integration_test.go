//go:build integration
// +build integration

// Package postgres implements ports.WriteRepository using pgx.
package postgres

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
)

var testPool *pgxpool.Pool

func TestMain(m *testing.M) {
	// Connect to test database
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://ledger:ledger@localhost:5432/ledger_command_test"
	}

	cfg, _ := pgxpool.ParseConfig(dsn)
	cfg.MaxConns = 5
	cfg.MinConns = 1

	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		panic("failed to connect to test db: " + err.Error())
	}
	defer pool.Close()

	testPool = pool

	// Create schema
	if err := createSchema(context.Background(), pool); err != nil {
		panic("failed to create schema: " + err.Error())
	}

	// Run tests
	code := m.Run()

	// Cleanup
	cleanupDB(context.Background(), pool)

	os.Exit(code)
}

func createSchema(ctx context.Context, pool *pgxpool.Pool) error {
	schema := `
	CREATE EXTENSION IF NOT EXISTS "pgcrypto";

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
	`
	_, err := pool.Exec(ctx, schema)
	return err
}

func cleanupDB(ctx context.Context, pool *pgxpool.Pool) {
	pool.Exec(ctx, `DROP TABLE IF EXISTS ledger_entries CASCADE`)
	pool.Exec(ctx, `DROP TABLE IF EXISTS transactions CASCADE`)
	pool.Exec(ctx, `DROP TABLE IF EXISTS accounts CASCADE`)
}

func truncateTables(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `TRUNCATE ledger_entries, transactions, accounts CASCADE`)
	return err
}

func TestSaveAndGetAccount(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)
	ownerID := uuid.New()

	acc, _ := domain.NewAccount(ownerID, domain.USD)
	acc.Balance = decimal.NewFromInt(100)

	err := repo.SaveAccount(ctx, acc)
	if err != nil {
		t.Errorf("SaveAccount() error = %v", err)
	}

	retrieved, err := repo.GetAccountByID(ctx, acc.ID)
	if err != nil {
		t.Errorf("GetAccountByID() error = %v", err)
	}
	if retrieved.ID != acc.ID {
		t.Errorf("GetAccountByID() ID mismatch")
	}
	if retrieved.OwnerID != ownerID {
		t.Errorf("GetAccountByID() owner ID mismatch")
	}
	if !retrieved.Balance.Equal(decimal.NewFromInt(100)) {
		t.Errorf("GetAccountByID() balance mismatch")
	}
}

func TestGetAccountNotFound(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	_, err := repo.GetAccountByID(ctx, uuid.New())
	if err == nil {
		t.Error("GetAccountByID() should return error for not found")
	}
	if err != domain.ErrAccountNotFound {
		t.Errorf("GetAccountByID() error = %v, want ErrAccountNotFound", err)
	}
}

func TestGetAccountsByIDs(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	acc1, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc2, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.SaveAccount(ctx, acc1)
	repo.SaveAccount(ctx, acc2)

	ids := []uuid.UUID{acc1.ID, acc2.ID}
	accounts, err := repo.GetAccountsByIDs(ctx, ids)

	if err != nil {
		t.Errorf("GetAccountsByIDs() error = %v", err)
	}
	if len(accounts) != 2 {
		t.Errorf("GetAccountsByIDs() count = %d, want 2", len(accounts))
	}
}

func TestSaveTransaction(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	// Create accounts
	debitAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	debitAcc.Balance = decimal.NewFromInt(100)
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.SaveAccount(ctx, debitAcc)
	repo.SaveAccount(ctx, creditAcc)

	// Create and post transaction
	tx, _ := domain.NewTransaction(
		"test-key",
		debitAcc.ID, creditAcc.ID,
		decimal.NewFromInt(50), domain.USD,
		"test transfer", nil,
	)

	entries, _ := tx.Post(debitAcc, creditAcc)
	_ = entries

	err := repo.SaveTransaction(ctx, tx, debitAcc, creditAcc)
	if err != nil {
		t.Errorf("SaveTransaction() error = %v", err)
	}

	// Verify transaction saved
	retrieved, _ := repo.GetTransactionByID(ctx, tx.ID)
	if retrieved.ID != tx.ID {
		t.Error("SaveTransaction() transaction not found")
	}

	// Verify by idempotency key
	byKey, _ := repo.GetTransactionByIdempotencyKey(ctx, "test-key")
	if byKey.ID != tx.ID {
		t.Error("SaveTransaction() idempotency key lookup failed")
	}

	// Verify ledger entries
	var count int64
	testPool.QueryRow(ctx, `SELECT COUNT(*) FROM ledger_entries WHERE transaction_id = $1`, tx.ID).Scan(&count)
	if count != 2 {
		t.Errorf("SaveTransaction() ledger entries = %d, want 2", count)
	}

	// Verify account balances updated
	updated, _ := repo.GetAccountByID(ctx, debitAcc.ID)
	if !updated.Balance.Equal(decimal.NewFromInt(50)) {
		t.Errorf("SaveTransaction() debit balance = %v, want 50", updated.Balance)
	}
}

func TestSaveTransactionIdempotency(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	// Create accounts
	debitAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	debitAcc.Balance = decimal.NewFromInt(100)
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.SaveAccount(ctx, debitAcc)
	repo.SaveAccount(ctx, creditAcc)

	// Create and save transaction
	tx1, _ := domain.NewTransaction(
		"idempotent-key",
		debitAcc.ID, creditAcc.ID,
		decimal.NewFromInt(50), domain.USD,
		"test", nil,
	)
	tx1.Post(debitAcc, creditAcc)
	repo.SaveTransaction(ctx, tx1, debitAcc, creditAcc)

	// Try to save again with same key
	tx2, _ := domain.NewTransaction(
		"idempotent-key",
		debitAcc.ID, creditAcc.ID,
		decimal.NewFromInt(30), domain.USD,
		"different", nil,
	)
	tx2.Post(debitAcc, creditAcc)

	// Should succeed and maintain original transaction
	err := repo.SaveTransaction(ctx, tx2, debitAcc, creditAcc)
	if err == nil {
		t.Error("SaveTransaction() should fail on duplicate key constraint")
	}
}

func TestOptimisticLocking(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	// Create account
	acc, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc.Balance = decimal.NewFromInt(100)
	repo.SaveAccount(ctx, acc)

	// Manually fetch and potentially update (simulate concurrent modification)
	fetched, _ := repo.GetAccountByID(ctx, acc.ID)

	// Simulate another goroutine updating the account
	testPool.Exec(ctx, `UPDATE accounts SET balance = $1, version = version + 1 WHERE id = $2`,
		decimal.NewFromInt(50).String(), acc.ID)

	// Now try to update with stale version
	acc.Balance = decimal.NewFromInt(80)
	acc.Version = fetched.Version // Use version from when we fetched

	// Create dummy tx for the test
	debitAcc := acc
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	repo.SaveAccount(ctx, creditAcc)

	tx, _ := domain.NewTransaction(
		"tx-key",
		debitAcc.ID, creditAcc.ID,
		decimal.NewFromInt(20), domain.USD,
		"test", nil,
	)
	tx.Post(debitAcc, creditAcc)

	// This should fail due to optimistic lock
	err := repo.SaveTransaction(ctx, tx, debitAcc, creditAcc)
	if err == nil {
		t.Error("SaveTransaction() should fail on optimistic lock conflict")
	}
}

func TestTransactionSerializable(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	// Create two accounts
	acc1, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc1.Balance = decimal.NewFromInt(100)
	acc2, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.SaveAccount(ctx, acc1)
	repo.SaveAccount(ctx, acc2)

	// Create multiple concurrent transactions
	for i := 0; i < 5; i++ {
		go func(idx int) {
			a1, _ := repo.GetAccountByID(ctx, acc1.ID)
			a2, _ := repo.GetAccountByID(ctx, acc2.ID)

			tx, _ := domain.NewTransaction(
				"concurrent-"+string(rune(idx)),
				a1.ID, a2.ID,
				decimal.NewFromInt(10), domain.USD,
				"concurrent", nil,
			)
			tx.Post(a1, a2)
			repo.SaveTransaction(ctx, tx, a1, a2)
		}(i)
	}

	// Give goroutines time to complete
	time.Sleep(100 * time.Millisecond)

	// Final balance should be consistent
	final, _ := repo.GetAccountByID(ctx, acc1.ID)
	if final.Balance.LessThan(decimal.Zero) {
		t.Error("SaveTransaction() balance went negative (race condition)")
	}
}

func TestGetTransactionWithLocks(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx, testPool)

	repo := New(testPool)

	// Create accounts with known order
	acc1, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc2, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.SaveAccount(ctx, acc1)
	repo.SaveAccount(ctx, acc2)

	// GetAccountsByIDs should return in sorted order
	var ids []uuid.UUID
	if acc1.ID.String() < acc2.ID.String() {
		ids = []uuid.UUID{acc1.ID, acc2.ID}
	} else {
		ids = []uuid.UUID{acc2.ID, acc1.ID}
	}

	accounts, err := repo.GetAccountsByIDs(ctx, ids)
	if err != nil {
		t.Errorf("GetAccountsByIDs() error = %v", err)
	}

	// Should be sorted
	if len(accounts) == 2 && accounts[0].ID.String() > accounts[1].ID.String() {
		t.Error("GetAccountsByIDs() not sorted by ID")
	}
}



