// Package application implements the command-side use cases.
package application

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/ports"
)

// ── Mocks ──────────────────────────────────────────────────────────────────

type mockRepository struct {
	accounts     map[uuid.UUID]*domain.Account
	transactions map[uuid.UUID]*domain.Transaction
	txByKey      map[string]*domain.Transaction
	outboxEvents []domain.Event
	saveErr      error
}

func newMockRepository() *mockRepository {
	return &mockRepository{
		accounts:     make(map[uuid.UUID]*domain.Account),
		transactions: make(map[uuid.UUID]*domain.Transaction),
		txByKey:      make(map[string]*domain.Transaction),
		outboxEvents: make([]domain.Event, 0),
	}
}

func (m *mockRepository) SaveAccount(ctx context.Context, a *domain.Account, events ...domain.Event) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.accounts[a.ID] = a
	m.outboxEvents = append(m.outboxEvents, events...)
	return nil
}

func (m *mockRepository) GetAccountByID(ctx context.Context, id uuid.UUID) (*domain.Account, error) {
	acc, ok := m.accounts[id]
	if !ok {
		return nil, domain.ErrAccountNotFound
	}
	return acc, nil
}

func (m *mockRepository) GetAccountsByIDs(ctx context.Context, ids []uuid.UUID) ([]*domain.Account, error) {
	var result []*domain.Account
	for _, id := range ids {
		if acc, ok := m.accounts[id]; ok {
			result = append(result, acc)
		}
	}
	if len(result) != len(ids) {
		return nil, domain.ErrAccountNotFound
	}
	return result, nil
}

func (m *mockRepository) SaveTransaction(ctx context.Context, tx *domain.Transaction, debit, credit *domain.Account, events ...domain.Event) error {
	if m.saveErr != nil {
		return m.saveErr
	}
	m.transactions[tx.ID] = tx
	m.txByKey[tx.IdempotencyKey] = tx
	if debit != nil {
		m.accounts[debit.ID] = debit
	}
	if credit != nil {
		m.accounts[credit.ID] = credit
	}
	m.outboxEvents = append(m.outboxEvents, events...)
	return nil
}

func (m *mockRepository) GetTransactionByID(ctx context.Context, id uuid.UUID) (*domain.Transaction, error) {
	tx, ok := m.transactions[id]
	if !ok {
		return nil, domain.ErrTxNotFound
	}
	return tx, nil
}

func (m *mockRepository) GetTransactionByIdempotencyKey(ctx context.Context, key string) (*domain.Transaction, error) {
	tx, ok := m.txByKey[key]
	if !ok {
		return nil, domain.ErrTxNotFound
	}
	return tx, nil
}

type mockPublisher struct {
	events []domain.Event
	err    error
}

func newMockPublisher() *mockPublisher {
	return &mockPublisher{events: make([]domain.Event, 0)}
}

func (m *mockPublisher) Publish(ctx context.Context, event domain.Event) error {
	if m.err != nil {
		return m.err
	}
	m.events = append(m.events, event)
	return nil
}

// ── Tests ──────────────────────────────────────────────────────────────────

func TestCreateAccount(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	ownerID := uuid.New()
	cmd := ports.CreateAccountCmd{
		OwnerID:  ownerID,
		Currency: domain.USD,
	}

	acc, err := svc.CreateAccount(context.Background(), cmd)

	if err != nil {
		t.Errorf("CreateAccount() error = %v, want nil", err)
	}
	if acc.ID == uuid.Nil {
		t.Error("CreateAccount() account ID is nil")
	}
	if acc.OwnerID != ownerID {
		t.Errorf("CreateAccount() owner ID = %v, want %v", acc.OwnerID, ownerID)
	}
	if acc.Currency != domain.USD {
		t.Errorf("CreateAccount() currency = %v, want %v", acc.Currency, domain.USD)
	}

	// Verify persisted
	stored, err := repo.GetAccountByID(context.Background(), acc.ID)
	if err != nil {
		t.Errorf("GetAccountByID() error = %v", err)
	}
	if stored.ID != acc.ID {
		t.Errorf("Stored account ID = %v, want %v", stored.ID, acc.ID)
	}

	// Verify event persisted to outbox (not directly published)
	if len(repo.outboxEvents) != 1 {
		t.Errorf("outbox event count = %d, want 1", len(repo.outboxEvents))
	}
	if len(repo.outboxEvents) > 0 && repo.outboxEvents[0].Type != domain.EventAccountCreated {
		t.Errorf("outbox event type = %v, want %v", repo.outboxEvents[0].Type, domain.EventAccountCreated)
	}
	if len(pub.events) != 0 {
		t.Errorf("Publish() event count = %d, want 0 for state-change events", len(pub.events))
	}
}

func TestCreateAccountRepoError(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	repo.saveErr = errors.New("db error")
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	acc, err := svc.CreateAccount(context.Background(), ports.CreateAccountCmd{
		OwnerID:  uuid.New(),
		Currency: domain.USD,
	})

	if err == nil {
		t.Error("CreateAccount() should return error")
	}
	if acc != nil {
		t.Error("CreateAccount() account should be nil on error")
	}
}

func TestPostTransaction(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	// Setup accounts
	debitAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	debitAcc.Balance = decimal.NewFromInt(100)
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.accounts[debitAcc.ID] = debitAcc
	repo.accounts[creditAcc.ID] = creditAcc

	cmd := ports.PostTransactionCmd{
		IdempotencyKey:  "tx-1",
		DebitAccountID:  debitAcc.ID,
		CreditAccountID: creditAcc.ID,
		Amount:          decimal.NewFromInt(50),
		Currency:        domain.USD,
		Description:     "test transfer",
	}

	tx, err := svc.PostTransaction(context.Background(), cmd)

	if err != nil {
		t.Errorf("PostTransaction() error = %v, want nil", err)
	}
	if tx.ID == uuid.Nil {
		t.Error("PostTransaction() transaction ID is nil")
	}
	if tx.Status != domain.TxPosted {
		t.Errorf("PostTransaction() status = %v, want %v", tx.Status, domain.TxPosted)
	}

	// Verify balances updated
	updatedDebit := repo.accounts[debitAcc.ID]
	if !updatedDebit.Balance.Equal(decimal.NewFromInt(50)) {
		t.Errorf("PostTransaction() debit balance = %v, want 50", updatedDebit.Balance)
	}

	updatedCredit := repo.accounts[creditAcc.ID]
	if !updatedCredit.Balance.Equal(decimal.NewFromInt(50)) {
		t.Errorf("PostTransaction() credit balance = %v, want 50", updatedCredit.Balance)
	}

	// Verify event persisted to outbox (not directly published)
	if len(repo.outboxEvents) != 1 {
		t.Errorf("outbox event count = %d, want 1", len(repo.outboxEvents))
	}
	if len(repo.outboxEvents) > 0 && repo.outboxEvents[0].Type != domain.EventTxPosted {
		t.Errorf("outbox event type = %v, want %v", repo.outboxEvents[0].Type, domain.EventTxPosted)
	}
	if len(pub.events) != 0 {
		t.Errorf("Publish() event count = %d, want 0 for state-change events", len(pub.events))
	}
}

func TestPostTransactionIdempotency(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	// Setup accounts
	debitAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	debitAcc.Balance = decimal.NewFromInt(100)
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.accounts[debitAcc.ID] = debitAcc
	repo.accounts[creditAcc.ID] = creditAcc

	cmd := ports.PostTransactionCmd{
		IdempotencyKey:  "idempotent-tx",
		DebitAccountID:  debitAcc.ID,
		CreditAccountID: creditAcc.ID,
		Amount:          decimal.NewFromInt(50),
		Currency:        domain.USD,
	}

	// First post
	tx1, _ := svc.PostTransaction(context.Background(), cmd)

	// Reset publication events
	pub.events = make([]domain.Event, 0)

	// Second post with same key
	tx2, err := svc.PostTransaction(context.Background(), cmd)

	if err != nil {
		t.Errorf("PostTransaction() replay error = %v, want nil", err)
	}
	if tx2.ID != tx1.ID {
		t.Errorf("PostTransaction() replay returned different tx ID")
	}

	// Should not create new event
	if len(pub.events) != 0 {
		t.Errorf("PostTransaction() replay published events = %d, want 0", len(pub.events))
	}
}

func TestPostTransactionInsufficientFunds(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	// Setup accounts
	debitAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	debitAcc.Balance = decimal.NewFromInt(30) // Only 30
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)

	repo.accounts[debitAcc.ID] = debitAcc
	repo.accounts[creditAcc.ID] = creditAcc

	cmd := ports.PostTransactionCmd{
		IdempotencyKey:  "tx-2",
		DebitAccountID:  debitAcc.ID,
		CreditAccountID: creditAcc.ID,
		Amount:          decimal.NewFromInt(50), // Try debit 50
		Currency:        domain.USD,
	}

	tx, err := svc.PostTransaction(context.Background(), cmd)

	if err == nil {
		t.Error("PostTransaction() should return error for insufficient funds")
	}
	if !errors.Is(err, domain.ErrInsufficientFunds) {
		t.Errorf("PostTransaction() error = %v, want ErrInsufficientFunds", err)
	}
	if tx != nil {
		t.Error("PostTransaction() should return nil tx on error")
	}

	// Verify failure event published
	if len(pub.events) != 1 {
		t.Errorf("Publish() event count = %d, want 1", len(pub.events))
	}
	if pub.events[0].Type != domain.EventTxFailed {
		t.Errorf("Publish() event type = %v, want %v", pub.events[0].Type, domain.EventTxFailed)
	}
}

func TestReverseTransaction(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	// Setup accounts with posted transaction
	debitAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	debitAcc.Balance = decimal.NewFromInt(50) // After posting 50
	creditAcc, _ := domain.NewAccount(uuid.New(), domain.USD)
	creditAcc.Balance = decimal.NewFromInt(50) // After receiving 50

	repo.accounts[debitAcc.ID] = debitAcc
	repo.accounts[creditAcc.ID] = creditAcc

	// Create and store original transaction
	origTx, _ := domain.NewTransaction(
		"orig-tx",
		debitAcc.ID, creditAcc.ID,
		decimal.NewFromInt(50), domain.USD,
		"original", nil,
	)
	origTx.Status = domain.TxPosted
	origTx.Entries = []domain.LedgerEntry{
		{
			ID: uuid.New(), AccountID: debitAcc.ID, TransactionID: origTx.ID,
			Type: domain.EntryDebit, Amount: decimal.NewFromInt(50),
		},
		{
			ID: uuid.New(), AccountID: creditAcc.ID, TransactionID: origTx.ID,
			Type: domain.EntryCredit, Amount: decimal.NewFromInt(50),
		},
	}
	repo.transactions[origTx.ID] = origTx

	// Reverse
	cmd := ports.ReverseTransactionCmd{
		OriginalTxID:   origTx.ID,
		IdempotencyKey: "reversal-tx",
		Description:    "reversal",
	}

	reversal, err := svc.ReverseTransaction(context.Background(), cmd)

	if err != nil {
		t.Errorf("ReverseTransaction() error = %v, want nil", err)
	}
	if reversal.ID == uuid.Nil {
		t.Error("ReverseTransaction() reversal ID is nil")
	}

	// Verify original marked as reversed
	updated := repo.transactions[origTx.ID]
	if updated.Status != domain.TxReversed {
		t.Errorf("ReverseTransaction() original status = %v, want %v", updated.Status, domain.TxReversed)
	}

	// Verify balances restored
	updatedDebit := repo.accounts[debitAcc.ID]
	if !updatedDebit.Balance.Equal(decimal.NewFromInt(100)) {
		t.Errorf("ReverseTransaction() debit balance = %v, want 100", updatedDebit.Balance)
	}

	updatedCredit := repo.accounts[creditAcc.ID]
	if !updatedCredit.Balance.Equal(decimal.Zero) {
		t.Errorf("ReverseTransaction() credit balance = %v, want 0", updatedCredit.Balance)
	}

	// Verify reversal event persisted to outbox
	var txReversedEvent bool
	for _, evt := range repo.outboxEvents {
		if evt.Type == domain.EventTxReversed {
			txReversedEvent = true
		}
	}
	if !txReversedEvent {
		t.Error("ReverseTransaction() EventTxReversed not written to outbox")
	}
}

func TestReverseTransactionNotFound(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	cmd := ports.ReverseTransactionCmd{
		OriginalTxID:   uuid.New(),
		IdempotencyKey: "reversal-tx",
	}

	reversal, err := svc.ReverseTransaction(context.Background(), cmd)

	if err == nil {
		t.Error("ReverseTransaction() should return error for not found")
	}
	if !errors.Is(err, domain.ErrTxNotFound) {
		t.Errorf("ReverseTransaction() error = %v, want ErrTxNotFound", err)
	}
	if reversal != nil {
		t.Error("ReverseTransaction() should return nil on error")
	}
}

func TestReverseTransactionAlreadyReversed(t *testing.T) {
	logger, _ := zap.NewDevelopment()
	repo := newMockRepository()
	pub := newMockPublisher()
	svc := New(repo, pub, logger)

	origTx, _ := domain.NewTransaction(
		"orig-tx",
		uuid.New(), uuid.New(),
		decimal.NewFromInt(50), domain.USD,
		"original", nil,
	)
	origTx.Status = domain.TxReversed
	repo.transactions[origTx.ID] = origTx

	cmd := ports.ReverseTransactionCmd{
		OriginalTxID:   origTx.ID,
		IdempotencyKey: "reversal-tx",
	}

	reversal, err := svc.ReverseTransaction(context.Background(), cmd)

	if err == nil {
		t.Error("ReverseTransaction() should return error for already reversed")
	}
	if !errors.Is(err, domain.ErrAlreadyReversed) {
		t.Errorf("ReverseTransaction() error = %v, want ErrAlreadyReversed", err)
	}
	if reversal != nil {
		t.Error("ReverseTransaction() should return nil on error")
	}
}



