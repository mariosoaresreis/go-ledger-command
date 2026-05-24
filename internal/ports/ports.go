// Package ports defines every interface (port) in the hexagonal boundary.
// The application layer depends only on these — never on adapters directly.
package ports

import (
	"context"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
)

// ── Inbound ports (HTTP → application) ──────────────────────────────────────

// CommandService is the single inbound port for the HTTP handler.
type CommandService interface {
	CreateAccount(ctx context.Context, cmd CreateAccountCmd) (*domain.Account, error)
	PostTransaction(ctx context.Context, cmd PostTransactionCmd) (*domain.Transaction, error)
	ReverseTransaction(ctx context.Context, cmd ReverseTransactionCmd) (*domain.Transaction, error)
}

// ── Outbound ports (application → infrastructure) ────────────────────────────

// WriteRepository is the persistence port.
// Implemented by the Postgres adapter.
type WriteRepository interface {
	SaveAccount(ctx context.Context, a *domain.Account, events ...domain.Event) error
	GetAccountByID(ctx context.Context, id uuid.UUID) (*domain.Account, error)
	// GetAccountsByIDs returns accounts sorted by ID — caller relies on this
	// to guarantee a consistent lock-acquisition order (deadlock prevention).
	GetAccountsByIDs(ctx context.Context, ids []uuid.UUID) ([]*domain.Account, error)
	SaveTransaction(ctx context.Context, tx *domain.Transaction, debit, credit *domain.Account, events ...domain.Event) error
	GetTransactionByID(ctx context.Context, id uuid.UUID) (*domain.Transaction, error)
	GetTransactionByIdempotencyKey(ctx context.Context, key string) (*domain.Transaction, error)
}

// EventPublisher is the Kafka port.
// Implemented by the Kafka adapter.
type EventPublisher interface {
	Publish(ctx context.Context, event domain.Event) error
}

// OutboxRepository is the transactional outbox port.
type OutboxRepository interface {
	FetchAndClaim(ctx context.Context, limit int) ([]domain.Event, error)
	MarkPublished(ctx context.Context, ids []uuid.UUID) error
}

// ── Command DTOs ─────────────────────────────────────────────────────────────

type CreateAccountCmd struct {
	OwnerID  uuid.UUID
	Currency domain.Currency
}

type PostTransactionCmd struct {
	IdempotencyKey  string
	DebitAccountID  uuid.UUID
	CreditAccountID uuid.UUID
	Amount          decimal.Decimal
	Currency        domain.Currency
	Description     string
	Metadata        map[string]string
}

type ReverseTransactionCmd struct {
	OriginalTxID   uuid.UUID
	IdempotencyKey string
	Description    string
}
