// Package handler contains the Gin HTTP handlers.
package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/ports"
)

// ── Mocks ──────────────────────────────────────────────────────────────────

type mockCommandService struct {
	createAccountErr error
	postTxErr        error
	reverseTxErr     error
}

func newMockCommandService() *mockCommandService {
	return &mockCommandService{}
}

func (m *mockCommandService) CreateAccount(ctx context.Context, cmd ports.CreateAccountCmd) (*domain.Account, error) {
	if m.createAccountErr != nil {
		return nil, m.createAccountErr
	}
	return &domain.Account{
		ID:       uuid.New(),
		OwnerID:  cmd.OwnerID,
		Currency: cmd.Currency,
		Balance:  decimal.Zero,
		Active:   true,
		Version:  1,
	}, nil
}

func (m *mockCommandService) PostTransaction(ctx context.Context, cmd ports.PostTransactionCmd) (*domain.Transaction, error) {
	if m.postTxErr != nil {
		return nil, m.postTxErr
	}
	return &domain.Transaction{
		ID:              uuid.New(),
		IdempotencyKey:  cmd.IdempotencyKey,
		DebitAccountID:  cmd.DebitAccountID,
		CreditAccountID: cmd.CreditAccountID,
		Amount:          cmd.Amount,
		Currency:        cmd.Currency,
		Description:     cmd.Description,
		Status:          domain.TxPosted,
	}, nil
}

func (m *mockCommandService) ReverseTransaction(ctx context.Context, cmd ports.ReverseTransactionCmd) (*domain.Transaction, error) {
	if m.reverseTxErr != nil {
		return nil, m.reverseTxErr
	}
	return &domain.Transaction{
		ID:     uuid.New(),
		Status: domain.TxPosted,
	}, nil
}

// ── Helpers ────────────────────────────────────────────────────────────────

func setupServer(svc ports.CommandService) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()

	logger, _ := zap.NewDevelopment()
	h := New(svc, logger)
	h.Register(r.Group("/v1"))

	return r
}

func post(r *gin.Engine, path string, body interface{}) *httptest.ResponseRecorder {
	jsonBody, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", path, bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

// ── Tests ──────────────────────────────────────────────────────────────────

func TestCreateAccountSuccess(t *testing.T) {
	svc := newMockCommandService()
	r := setupServer(svc)

	ownerID := uuid.New()
	body := map[string]string{
		"owner_id": ownerID.String(),
		"currency": "USD",
	}

	w := post(r, "/v1/accounts", body)

	if w.Code != http.StatusCreated {
		t.Errorf("CreateAccount() status = %d, want %d", w.Code, http.StatusCreated)
	}

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)

	if _, ok := resp["account_id"]; !ok {
		t.Error("CreateAccount() response missing account_id")
	}
	if resp["owner_id"] != ownerID.String() {
		t.Errorf("CreateAccount() owner_id = %v, want %v", resp["owner_id"], ownerID.String())
	}
	if resp["currency"] != "USD" {
		t.Errorf("CreateAccount() currency = %v, want USD", resp["currency"])
	}
}

func TestCreateAccountBadRequest(t *testing.T) {
	svc := newMockCommandService()
	r := setupServer(svc)

	tests := []struct {
		name string
		body map[string]string
	}{
		{
			name: "missing owner_id",
			body: map[string]string{"currency": "USD"},
		},
		{
			name: "invalid owner_id",
			body: map[string]string{"owner_id": "not-a-uuid", "currency": "USD"},
		},
		{
			name: "missing currency",
			body: map[string]string{"owner_id": uuid.New().String()},
		},
		{
			name: "invalid currency",
			body: map[string]string{"owner_id": uuid.New().String(), "currency": "XXX"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := post(r, "/v1/accounts", tt.body)

			if w.Code != http.StatusBadRequest {
				t.Errorf("CreateAccount() status = %d, want %d", w.Code, http.StatusBadRequest)
			}

			var resp map[string]interface{}
			json.Unmarshal(w.Body.Bytes(), &resp)

			if _, ok := resp["error"]; !ok {
				t.Error("CreateAccount() response missing error")
			}
		})
	}
}

func TestPostTransactionSuccess(t *testing.T) {
	svc := newMockCommandService()
	r := setupServer(svc)

	debitID := uuid.New()
	creditID := uuid.New()

	body := map[string]interface{}{
		"idempotency_key":  "test-key",
		"debit_account_id": debitID.String(),
		"credit_account_id": creditID.String(),
		"amount":           "100.5",
		"currency":         "USD",
		"description":      "test transfer",
		"metadata":         map[string]string{"key": "value"},
	}

	w := post(r, "/v1/transactions", body)

	if w.Code != http.StatusCreated {
		t.Errorf("PostTransaction() status = %d, want %d", w.Code, http.StatusCreated)
	}

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)

	if _, ok := resp["transaction_id"]; !ok {
		t.Error("PostTransaction() response missing transaction_id")
	}
	if resp["amount"] != "100.5" {
		t.Errorf("PostTransaction() amount = %v, want 100.5", resp["amount"])
	}
	if resp["status"] != "POSTED" {
		t.Errorf("PostTransaction() status = %v, want POSTED", resp["status"])
	}
}

func TestPostTransactionBadRequest(t *testing.T) {
	svc := newMockCommandService()
	r := setupServer(svc)

	tests := []struct {
		name string
		body map[string]interface{}
	}{
		{
			name: "missing idempotency_key",
			body: map[string]interface{}{
				"debit_account_id":  uuid.New().String(),
				"credit_account_id": uuid.New().String(),
				"amount":            "100",
				"currency":          "USD",
			},
		},
		{
			name: "invalid amount",
			body: map[string]interface{}{
				"idempotency_key":   "key",
				"debit_account_id":  uuid.New().String(),
				"credit_account_id": uuid.New().String(),
				"amount":            "invalid",
				"currency":          "USD",
			},
		},
		{
			name: "negative amount",
			body: map[string]interface{}{
				"idempotency_key":   "key",
				"debit_account_id":  uuid.New().String(),
				"credit_account_id": uuid.New().String(),
				"amount":            "-100",
				"currency":          "USD",
			},
		},
		{
			name: "zero amount",
			body: map[string]interface{}{
				"idempotency_key":   "key",
				"debit_account_id":  uuid.New().String(),
				"credit_account_id": uuid.New().String(),
				"amount":            "0",
				"currency":          "USD",
			},
		},
		{
			name: "invalid currency",
			body: map[string]interface{}{
				"idempotency_key":   "key",
				"debit_account_id":  uuid.New().String(),
				"credit_account_id": uuid.New().String(),
				"amount":            "100",
				"currency":          "XXX",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := post(r, "/v1/transactions", tt.body)

			if w.Code != http.StatusBadRequest {
				t.Errorf("PostTransaction() status = %d, want %d", w.Code, http.StatusBadRequest)
			}

			var resp map[string]interface{}
			json.Unmarshal(w.Body.Bytes(), &resp)

			if _, ok := resp["error"]; !ok {
				t.Error("PostTransaction() response missing error")
			}
		})
	}
}

func TestPostTransactionInsufficientFunds(t *testing.T) {
	svc := newMockCommandService()
	svc.postTxErr = domain.ErrInsufficientFunds
	r := setupServer(svc)

	body := map[string]interface{}{
		"idempotency_key":   "key",
		"debit_account_id":  uuid.New().String(),
		"credit_account_id": uuid.New().String(),
		"amount":            "100",
		"currency":          "USD",
	}

	w := post(r, "/v1/transactions", body)

	if w.Code != http.StatusUnprocessableEntity {
		t.Errorf("PostTransaction() status = %d, want %d", w.Code, http.StatusUnprocessableEntity)
	}
}

func TestPostTransactionNotFound(t *testing.T) {
	svc := newMockCommandService()
	svc.postTxErr = domain.ErrAccountNotFound
	r := setupServer(svc)

	body := map[string]interface{}{
		"idempotency_key":   "key",
		"debit_account_id":  uuid.New().String(),
		"credit_account_id": uuid.New().String(),
		"amount":            "100",
		"currency":          "USD",
	}

	w := post(r, "/v1/transactions", body)

	if w.Code != http.StatusNotFound {
		t.Errorf("PostTransaction() status = %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestReverseTransactionSuccess(t *testing.T) {
	svc := newMockCommandService()
	r := setupServer(svc)

	txID := uuid.New()
	body := map[string]string{
		"idempotency_key": "reversal-key",
		"description":     "test reversal",
	}

	jsonBody, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "/v1/transactions/"+txID.String()+"/reversals", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Errorf("ReverseTransaction() status = %d, want %d", w.Code, http.StatusCreated)
	}

	var resp map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &resp)

	if _, ok := resp["reversal_id"]; !ok {
		t.Error("ReverseTransaction() response missing reversal_id")
	}
}

func TestReverseTransactionBadID(t *testing.T) {
	svc := newMockCommandService()
	r := setupServer(svc)

	body := map[string]string{
		"idempotency_key": "reversal-key",
	}

	jsonBody, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "/v1/transactions/invalid-id/reversals", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Errorf("ReverseTransaction() status = %d, want %d", w.Code, http.StatusBadRequest)
	}
}

func TestReverseTransactionNotFound(t *testing.T) {
	svc := newMockCommandService()
	svc.reverseTxErr = domain.ErrTxNotFound
	r := setupServer(svc)

	txID := uuid.New()
	body := map[string]string{
		"idempotency_key": "reversal-key",
	}

	jsonBody, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "/v1/transactions/"+txID.String()+"/reversals", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusNotFound {
		t.Errorf("ReverseTransaction() status = %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestReverseTransactionAlreadyReversed(t *testing.T) {
	svc := newMockCommandService()
	svc.reverseTxErr = domain.ErrAlreadyReversed
	r := setupServer(svc)

	txID := uuid.New()
	body := map[string]string{
		"idempotency_key": "reversal-key",
	}

	jsonBody, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", "/v1/transactions/"+txID.String()+"/reversals", bytes.NewReader(jsonBody))
	req.Header.Set("Content-Type", "application/json")

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusConflict {
		t.Errorf("ReverseTransaction() status = %d, want %d", w.Code, http.StatusConflict)
	}
}


