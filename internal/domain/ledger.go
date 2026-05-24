// Package domain holds the pure business model for the ledger command side.
// No framework, no database, no Kafka — only Go types and rules.
package domain

import (
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// ── Value objects ────────────────────────────────────────────────────────────

type Currency string

const (
	USD Currency = "USD"
	EUR Currency = "EUR"
	BRL Currency = "BRL"
)

type EntryType string

const (
	EntryDebit    EntryType = "DEBIT"
	EntryCredit   EntryType = "CREDIT"
	EntryReversal EntryType = "REVERSAL"
)

type TxStatus string

const (
	TxPending  TxStatus = "PENDING"
	TxPosted   TxStatus = "POSTED"
	TxReversed TxStatus = "REVERSED"
	TxFailed   TxStatus = "FAILED"
)

// ── Domain errors ────────────────────────────────────────────────────────────

var (
	ErrAccountNotFound     = errors.New("account not found")
	ErrTxNotFound          = errors.New("transaction not found")
	ErrInsufficientFunds   = errors.New("insufficient funds")
	ErrInvalidAmount       = errors.New("amount must be positive")
	ErrCurrencyMismatch    = errors.New("currency mismatch")
	ErrAlreadyReversed     = errors.New("transaction already reversed")
	ErrIdempotencyConflict = errors.New("idempotency key already used")
	ErrSameAccount         = errors.New("debit and credit accounts must differ")
)

// ── Account ──────────────────────────────────────────────────────────────────

type Account struct {
	ID          uuid.UUID
	OwnerID     uuid.UUID
	Currency    Currency
	Balance     decimal.Decimal
	HoldBalance decimal.Decimal // funds reserved, not yet settled
	Active      bool
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Version     int // optimistic-lock counter
}

func NewAccount(ownerID uuid.UUID, currency Currency) (*Account, error) {
	if ownerID == uuid.Nil {
		return nil, errors.New("ownerID is required")
	}
	now := time.Now().UTC()
	return &Account{
		ID:        uuid.New(),
		OwnerID:   ownerID,
		Currency:  currency,
		Balance:   decimal.Zero,
		Active:    true,
		CreatedAt: now,
		UpdatedAt: now,
		Version:   1,
	}, nil
}

func (a *Account) Available() decimal.Decimal {
	return a.Balance.Sub(a.HoldBalance)
}

func (a *Account) CanDebit(amount decimal.Decimal) error {
	if amount.IsNegative() || amount.IsZero() {
		return ErrInvalidAmount
	}
	if a.Available().LessThan(amount) {
		return ErrInsufficientFunds
	}
	return nil
}

// ── LedgerEntry ──────────────────────────────────────────────────────────────

// LedgerEntry is immutable once created — never updated, only appended.
type LedgerEntry struct {
	ID            uuid.UUID
	AccountID     uuid.UUID
	TransactionID uuid.UUID
	Type          EntryType
	Amount        decimal.Decimal
	BalanceBefore decimal.Decimal
	BalanceAfter  decimal.Decimal
	Currency      Currency
	Description   string
	Metadata      map[string]string
	CreatedAt     time.Time
}

// ── Transaction ──────────────────────────────────────────────────────────────

type Transaction struct {
	ID              uuid.UUID
	IdempotencyKey  string
	DebitAccountID  uuid.UUID
	CreditAccountID uuid.UUID
	Amount          decimal.Decimal
	Currency        Currency
	Description     string
	Status          TxStatus
	ReversalOfID    *uuid.UUID
	Entries         []LedgerEntry
	Metadata        map[string]string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

func NewTransaction(
	key string,
	debitID, creditID uuid.UUID,
	amount decimal.Decimal,
	currency Currency,
	description string,
	metadata map[string]string,
) (*Transaction, error) {
	if amount.IsNegative() || amount.IsZero() {
		return nil, ErrInvalidAmount
	}
	if debitID == creditID {
		return nil, ErrSameAccount
	}
	now := time.Now().UTC()
	return &Transaction{
		ID:              uuid.New(),
		IdempotencyKey:  key,
		DebitAccountID:  debitID,
		CreditAccountID: creditID,
		Amount:          amount,
		Currency:        currency,
		Description:     description,
		Status:          TxPending,
		Metadata:        metadata,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}

// Post applies double-entry rules: one DEBIT + one CREDIT entry, balances updated.
// Returns the two ledger entries on success.
func (t *Transaction) Post(debit, credit *Account) ([]LedgerEntry, error) {
	if debit.Currency != t.Currency || credit.Currency != t.Currency {
		return nil, ErrCurrencyMismatch
	}
	if err := debit.CanDebit(t.Amount); err != nil {
		return nil, err
	}

	now := time.Now().UTC()

	de := LedgerEntry{
		ID:            uuid.New(),
		AccountID:     debit.ID,
		TransactionID: t.ID,
		Type:          EntryDebit,
		Amount:        t.Amount,
		BalanceBefore: debit.Balance,
		BalanceAfter:  debit.Balance.Sub(t.Amount),
		Currency:      t.Currency,
		Description:   t.Description,
		Metadata:      t.Metadata,
		CreatedAt:     now,
	}
	ce := LedgerEntry{
		ID:            uuid.New(),
		AccountID:     credit.ID,
		TransactionID: t.ID,
		Type:          EntryCredit,
		Amount:        t.Amount,
		BalanceBefore: credit.Balance,
		BalanceAfter:  credit.Balance.Add(t.Amount),
		Currency:      t.Currency,
		Description:   t.Description,
		Metadata:      t.Metadata,
		CreatedAt:     now,
	}

	debit.Balance = de.BalanceAfter
	credit.Balance = ce.BalanceAfter
	t.Status = TxPosted
	t.Entries = []LedgerEntry{de, ce}
	t.UpdatedAt = now

	return t.Entries, nil
}

// ── Domain events ────────────────────────────────────────────────────────────

type EventType string

const (
	EventAccountCreated    EventType = "account.created"
	EventTxPosted          EventType = "transaction.posted"
	EventTxReversed        EventType = "transaction.reversed"
	EventTxFailed          EventType = "transaction.failed"
)

// Event is the envelope emitted to Kafka after every state change.
// It carries enough data so consumers never need to call back.
type Event struct {
	ID            uuid.UUID `json:"id"`
	Type          EventType `json:"type"`
	AggregateID   uuid.UUID `json:"aggregate_id"`
	AggregateType string    `json:"aggregate_type"`
	OccurredAt    time.Time `json:"occurred_at"`
	Payload       any       `json:"payload"`
}

func NewEvent(t EventType, aggID uuid.UUID, aggType string, payload any) Event {
	return Event{
		ID:            uuid.New(),
		Type:          t,
		AggregateID:   aggID,
		AggregateType: aggType,
		OccurredAt:    time.Now().UTC(),
		Payload:       payload,
	}
}

// ── Event payloads ────────────────────────────────────────────────────────────

type AccountCreatedPayload struct {
	AccountID uuid.UUID `json:"account_id"`
	OwnerID   uuid.UUID `json:"owner_id"`
	Currency  Currency  `json:"currency"`
}

type TxPostedPayload struct {
	TransactionID   uuid.UUID      `json:"transaction_id"`
	IdempotencyKey  string         `json:"idempotency_key"`
	DebitAccountID  uuid.UUID      `json:"debit_account_id"`
	CreditAccountID uuid.UUID      `json:"credit_account_id"`
	Amount          decimal.Decimal `json:"amount"`
	Currency        Currency       `json:"currency"`
	Description     string         `json:"description"`
	Entries         []LedgerEntry  `json:"entries"`
}

type TxReversedPayload struct {
	OriginalTxID uuid.UUID `json:"original_tx_id"`
	ReversalTxID uuid.UUID `json:"reversal_tx_id"`
}
