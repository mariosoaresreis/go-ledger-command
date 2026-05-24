// +build integration

package integration_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"

	pgadapter "github.com/mariosoaresreis/go-ledger-command/internal/adapters/postgres"
	"github.com/mariosoaresreis/go-ledger-command/internal/application"
	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/handler"
)

var (
	testPool *pgxpool.Pool
	testSvc  *application.Service
	testH    *handler.Handler
)

func TestMain(m *testing.M) {
	// Skip if test DB not available
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		dsn = "postgres://ledger:ledger@localhost:5432/ledger_command_test"
	}

	cfg, _ := pgxpool.ParseConfig(dsn)
	cfg.MaxConns = 5
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		os.Exit(0) // Skip if DB unavailable
	}
	defer pool.Close()

	testPool = pool

	// Setup logger, publisher, service
	logger, _ := zap.NewDevelopment()
	repo := pgadapter.New(pool)

	// Use no-op publisher (skip real Kafka for integration tests)
	testSvc = application.New(repo, noopPublisher{}, logger)

	gin.SetMode(gin.TestMode)
	testH = handler.New(testSvc, logger)

	// Create schema
	if err := createSchema(context.Background(), pool); err != nil {
		os.Exit(1)
	}

	code := m.Run()

	pool.Exec(context.Background(), `DROP TABLE IF EXISTS ledger_entries CASCADE`)
	pool.Exec(context.Background(), `DROP TABLE IF EXISTS transactions CASCADE`)
	pool.Exec(context.Background(), `DROP TABLE IF EXISTS accounts CASCADE`)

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

func truncateTables(ctx context.Context) error {
	_, err := testPool.Exec(ctx, `TRUNCATE ledger_entries, transactions, accounts CASCADE`)
	return err
}

// noopPublisher satisfies ports.EventPublisher but does nothing
type noopPublisher struct{}

func (m noopPublisher) Publish(ctx context.Context, event domain.Event) error {
	return nil
}

// ── Integration Tests ─────────────────────────────────────────────────────

func TestE2ECreateAndPostTransaction(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx)

	r := gin.New()
	testH.Register(r.Group("/v1"))

	// Create first account via API
	owner1 := uuid.New()
	body1 := map[string]string{"owner_id": owner1.String(), "currency": "USD"}
	jsonBody1, _ := json.Marshal(body1)
	req1, _ := http.NewRequest("POST", "/v1/accounts", bytes.NewReader(jsonBody1))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)

	if w1.Code != http.StatusCreated {
		t.Fatalf("CreateAccount 1 status = %d, want 201", w1.Code)
	}

	var resp1 map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &resp1)
	accID1 := resp1["account_id"].(string)

	// Create second account via API
	owner2 := uuid.New()
	body2 := map[string]string{"owner_id": owner2.String(), "currency": "USD"}
	jsonBody2, _ := json.Marshal(body2)
	req2, _ := http.NewRequest("POST", "/v1/accounts", bytes.NewReader(jsonBody2))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)

	if w2.Code != http.StatusCreated {
		t.Fatalf("CreateAccount 2 status = %d, want 201", w2.Code)
	}

	var resp2 map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &resp2)
	accID2 := resp2["account_id"].(string)

	// Seed acc1 with 5000 directly (simulates an initial deposit / system funding)
	testPool.Exec(ctx, `UPDATE accounts SET balance = '5000', version = version + 1 WHERE id = $1`, accID1)

	// Transfer 1000 from acc1 → acc2
	tx1body := map[string]interface{}{
		"idempotency_key":   "transfer-1",
		"debit_account_id":  accID1,
		"credit_account_id": accID2,
		"amount":            "1000",
		"currency":          "USD",
		"description":       "initial transfer",
	}
	jsonTx1, _ := json.Marshal(tx1body)
	txReq1, _ := http.NewRequest("POST", "/v1/transactions", bytes.NewReader(jsonTx1))
	txReq1.Header.Set("Content-Type", "application/json")
	txW1 := httptest.NewRecorder()
	r.ServeHTTP(txW1, txReq1)

	if txW1.Code != http.StatusCreated {
		t.Fatalf("PostTransaction status = %d, want 201. body: %s", txW1.Code, txW1.Body.String())
	}

	var txResp1 map[string]interface{}
	json.Unmarshal(txW1.Body.Bytes(), &txResp1)

	if txResp1["status"] != "POSTED" {
		t.Errorf("PostTransaction status = %v, want POSTED", txResp1["status"])
	}
	if txResp1["amount"] != "1000" {
		t.Errorf("PostTransaction amount = %v, want 1000", txResp1["amount"])
	}

	txID1 := txResp1["transaction_id"].(string)

	// Verify acc1 balance in DB (5000 - 1000 = 4000)
	var dbBalance decimal.Decimal
	err := testPool.QueryRow(ctx, `SELECT balance FROM accounts WHERE id = $1`, accID1).Scan(&dbBalance)
	if err != nil {
		t.Fatalf("failed to query account balance: %v", err)
	}
	if !dbBalance.Equal(decimal.NewFromInt(4000)) {
		t.Errorf("DB acc1 balance = %v, want 4000", dbBalance)
	}

	// Verify acc2 received the credit
	var dbBalance2 decimal.Decimal
	testPool.QueryRow(ctx, `SELECT balance FROM accounts WHERE id = $1`, accID2).Scan(&dbBalance2)
	if !dbBalance2.Equal(decimal.NewFromInt(1000)) {
		t.Errorf("DB acc2 balance = %v, want 1000", dbBalance2)
	}

	// Verify ledger entries
	var entryCount int
	testPool.QueryRow(ctx, `SELECT COUNT(*) FROM ledger_entries WHERE transaction_id = $1`, txID1).Scan(&entryCount)
	if entryCount != 2 {
		t.Errorf("ledger entries = %d, want 2", entryCount)
	}
}

func TestE2ETransactionIdempotency(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx)

	r := gin.New()
	testH.Register(r.Group("/v1"))

	// Create two accounts
	acc1, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc1.Balance = decimal.NewFromInt(100)
	acc2, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo := pgadapter.New(testPool)
	repo.SaveAccount(ctx, acc1)
	repo.SaveAccount(ctx, acc2)

	// Post transaction
	txBody := map[string]interface{}{
		"idempotency_key":  "idempotent-transfer",
		"debit_account_id": acc1.ID.String(),
		"credit_account_id": acc2.ID.String(),
		"amount":           "50",
		"currency":         "USD",
	}
	jsonBody, _ := json.Marshal(txBody)
	req1, _ := http.NewRequest("POST", "/v1/transactions", bytes.NewReader(jsonBody))
	req1.Header.Set("Content-Type", "application/json")
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, req1)

	if w1.Code != http.StatusCreated {
		t.Fatalf("PostTransaction 1 status = %d", w1.Code)
	}

	var resp1 map[string]interface{}
	json.Unmarshal(w1.Body.Bytes(), &resp1)
	txID1 := resp1["transaction_id"].(string)

	// Post again with same key
	req2, _ := http.NewRequest("POST", "/v1/transactions", bytes.NewReader(jsonBody))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, req2)

	if w2.Code != http.StatusCreated {
		t.Fatalf("PostTransaction 2 status = %d", w2.Code)
	}

	var resp2 map[string]interface{}
	json.Unmarshal(w2.Body.Bytes(), &resp2)
	txID2 := resp2["transaction_id"].(string)

	// Should return same transaction
	if txID1 != txID2 {
		t.Error("Idempotent post returned different transaction ID")
	}

	// Verify balance not double-debited
	var balance decimal.Decimal
	testPool.QueryRow(ctx, `SELECT balance FROM accounts WHERE id = $1`, acc1.ID).Scan(&balance)
	if !balance.Equal(decimal.NewFromInt(50)) {
		t.Errorf("account balance = %v (after idempotent post), want 50", balance)
	}
}

func TestE2EReverseTransaction(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx)

	r := gin.New()
	testH.Register(r.Group("/v1"))

	// Create two accounts and post transaction
	acc1, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc1.Balance = decimal.NewFromInt(100)
	acc2, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo := pgadapter.New(testPool)
	repo.SaveAccount(ctx, acc1)
	repo.SaveAccount(ctx, acc2)

	// Post transaction
	txBody := map[string]interface{}{
		"idempotency_key":  "original-tx",
		"debit_account_id": acc1.ID.String(),
		"credit_account_id": acc2.ID.String(),
		"amount":           "75",
		"currency":         "USD",
	}
	jsonBody, _ := json.Marshal(txBody)
	req, _ := http.NewRequest("POST", "/v1/transactions", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	var txResp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &txResp)
	txID := txResp["transaction_id"].(string)

	// Reverse it
	reverseBody := map[string]string{
		"idempotency_key": "reversal-key",
		"description":     "reversal",
	}
	jsonReverse, _ := json.Marshal(reverseBody)
	revReq, _ := http.NewRequest("POST", "/v1/transactions/"+txID+"/reversals", bytes.NewReader(jsonReverse))
	revReq.Header.Set("Content-Type", "application/json")
	revW := httptest.NewRecorder()
	r.ServeHTTP(revW, revReq)

	if revW.Code != http.StatusCreated {
		t.Fatalf("ReverseTransaction status = %d, want 201", revW.Code)
	}

	// Verify balances restored
	var bal1, bal2 decimal.Decimal
	testPool.QueryRow(ctx, `SELECT balance FROM accounts WHERE id = $1`, acc1.ID).Scan(&bal1)
	testPool.QueryRow(ctx, `SELECT balance FROM accounts WHERE id = $1`, acc2.ID).Scan(&bal2)

	if !bal1.Equal(decimal.NewFromInt(100)) {
		t.Errorf("account 1 balance after reversal = %v, want 100", bal1)
	}
	if !bal2.Equal(decimal.Zero) {
		t.Errorf("account 2 balance after reversal = %v, want 0", bal2)
	}

	// Verify original marked as reversed
	var txStatus string
	testPool.QueryRow(ctx, `SELECT status FROM transactions WHERE id = $1`, txID).Scan(&txStatus)
	if txStatus != "REVERSED" {
		t.Errorf("original tx status = %v, want REVERSED", txStatus)
	}
}

func TestE2EInsufficientFunds(t *testing.T) {
	if testPool == nil {
		t.Skip("test database not available")
	}

	ctx := context.Background()
	truncateTables(ctx)

	r := gin.New()
	testH.Register(r.Group("/v1"))

	// Create two accounts, first with low balance
	acc1, _ := domain.NewAccount(uuid.New(), domain.USD)
	acc1.Balance = decimal.NewFromInt(10)
	acc2, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo := pgadapter.New(testPool)
	repo.SaveAccount(ctx, acc1)
	repo.SaveAccount(ctx, acc2)

	// Try to transfer more than balance
	txBody := map[string]interface{}{
		"idempotency_key":  "insufficient-tx",
		"debit_account_id": acc1.ID.String(),
		"credit_account_id": acc2.ID.String(),
		"amount":           "50",
		"currency":         "USD",
	}
	jsonBody, _ := json.Marshal(txBody)
	req, _ := http.NewRequest("POST", "/v1/transactions", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PostTransaction status = %d, want 422", w.Code)
	}

	// Verify no balance change
	var balance decimal.Decimal
	testPool.QueryRow(ctx, `SELECT balance FROM accounts WHERE id = $1`, acc1.ID).Scan(&balance)
	if !balance.Equal(decimal.NewFromInt(10)) {
		t.Errorf("account balance = %v (should be unchanged), want 10", balance)
	}
}





