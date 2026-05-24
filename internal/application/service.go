// Package application implements the command-side use cases.
// It imports only domain and ports — never adapters or frameworks.
package application

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/ports"
)

// Service orchestrates all write-side use cases.
type Service struct {
	repo ports.WriteRepository
	pub  ports.EventPublisher
	log  *zap.Logger
}

func New(repo ports.WriteRepository, pub ports.EventPublisher, log *zap.Logger) *Service {
	return &Service{repo: repo, pub: pub, log: log}
}

// ── CreateAccount ─────────────────────────────────────────────────────────────

func (s *Service) CreateAccount(ctx context.Context, cmd ports.CreateAccountCmd) (*domain.Account, error) {
	acc, err := domain.NewAccount(cmd.OwnerID, cmd.Currency)
	if err != nil {
		return nil, err
	}
	evt := domain.NewEvent(
		domain.EventAccountCreated, acc.ID, "Account",
		domain.AccountCreatedPayload{AccountID: acc.ID, OwnerID: acc.OwnerID, Currency: acc.Currency},
	)
	if err := s.repo.SaveAccount(ctx, acc, evt); err != nil {
		return nil, fmt.Errorf("save account: %w", err)
	}
	s.log.Info("account created", zap.String("id", acc.ID.String()))
	return acc, nil
}

// ── PostTransaction ───────────────────────────────────────────────────────────

func (s *Service) PostTransaction(ctx context.Context, cmd ports.PostTransactionCmd) (*domain.Transaction, error) {
	// Idempotency: return existing result without re-processing.
	if existing, err := s.repo.GetTransactionByIdempotencyKey(ctx, cmd.IdempotencyKey); err == nil {
		s.log.Info("idempotent replay", zap.String("key", cmd.IdempotencyKey))
		return existing, nil
	}

	// Lock accounts in sorted UUID order to prevent deadlocks.
	ids := sortedPair(cmd.DebitAccountID, cmd.CreditAccountID)
	accounts, err := s.repo.GetAccountsByIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("fetch accounts: %w", err)
	}
	if len(accounts) != 2 {
		return nil, domain.ErrAccountNotFound
	}
	debit, credit := accounts[0], accounts[1]
	if debit.ID != cmd.DebitAccountID {
		debit, credit = accounts[1], accounts[0]
	}

	tx, err := domain.NewTransaction(
		cmd.IdempotencyKey,
		cmd.DebitAccountID, cmd.CreditAccountID,
		cmd.Amount, cmd.Currency, cmd.Description, cmd.Metadata,
	)
	if err != nil {
		return nil, err
	}

	if _, err := tx.Post(debit, credit); err != nil {
		// EventTxFailed is intentionally best-effort: no state change is committed,
		// so losing this notification does not create data inconsistency.
		s.bestEffortPublish(ctx, domain.NewEvent(domain.EventTxFailed, tx.ID, "Transaction",
			map[string]string{"reason": err.Error()}))
		return nil, err
	}

	evt := domain.NewEvent(domain.EventTxPosted, tx.ID, "Transaction",
		domain.TxPostedPayload{
			TransactionID:   tx.ID,
			IdempotencyKey:  tx.IdempotencyKey,
			DebitAccountID:  tx.DebitAccountID,
			CreditAccountID: tx.CreditAccountID,
			Amount:          tx.Amount,
			Currency:        tx.Currency,
			Description:     tx.Description,
			Entries:         tx.Entries,
		},
	)
	if err := s.repo.SaveTransaction(ctx, tx, debit, credit, evt); err != nil {
		return nil, fmt.Errorf("save transaction: %w", err)
	}

	s.log.Info("transaction posted",
		zap.String("id", tx.ID.String()),
		zap.String("amount", tx.Amount.String()),
		zap.String("currency", string(tx.Currency)),
	)
	return tx, nil
}

// ── ReverseTransaction ────────────────────────────────────────────────────────

func (s *Service) ReverseTransaction(ctx context.Context, cmd ports.ReverseTransactionCmd) (*domain.Transaction, error) {
	orig, err := s.repo.GetTransactionByID(ctx, cmd.OriginalTxID)
	if err != nil {
		return nil, domain.ErrTxNotFound
	}
	if orig.Status == domain.TxReversed {
		return nil, domain.ErrAlreadyReversed
	}
	if orig.Status != domain.TxPosted {
		return nil, errors.New("only posted transactions can be reversed")
	}

	// A reversal is just a new transaction with swapped debit/credit.
	reversal, err := s.PostTransaction(ctx, ports.PostTransactionCmd{
		IdempotencyKey:  cmd.IdempotencyKey,
		DebitAccountID:  orig.CreditAccountID,
		CreditAccountID: orig.DebitAccountID,
		Amount:          orig.Amount,
		Currency:        orig.Currency,
		Description:     cmd.Description,
	})
	if err != nil {
		return nil, fmt.Errorf("post reversal: %w", err)
	}

	orig.Status = domain.TxReversed
	// EventTxReversed is written atomically with original status update via outbox.
	reversedEvt := domain.NewEvent(domain.EventTxReversed, orig.ID, "Transaction",
		domain.TxReversedPayload{OriginalTxID: orig.ID, ReversalTxID: reversal.ID})
	if err := s.repo.SaveTransaction(ctx, orig, nil, nil, reversedEvt); err != nil {
		return nil, fmt.Errorf("mark original reversed: %w", err)
	}

	s.log.Info("transaction reversed",
		zap.String("original_id", orig.ID.String()),
		zap.String("reversal_id", reversal.ID.String()),
	)
	return reversal, nil
}

// ── helpers ──────────────────────────────────────────────────────────────────

func (s *Service) bestEffortPublish(ctx context.Context, e domain.Event) {
	if err := s.pub.Publish(ctx, e); err != nil {
		// Non-state-change events are best-effort by design.
		s.log.Warn("best-effort publish failed",
			zap.String("type", string(e.Type)),
			zap.String("id", e.ID.String()),
			zap.Error(err),
		)
	}
}

// sortedPair returns [a, b] sorted lexicographically by UUID string so that
// GetAccountsByIDs always acquires row locks in the same order regardless of
// which account is debit and which is credit.
func sortedPair(a, b uuid.UUID) []uuid.UUID {
	if a.String() < b.String() {
		return []uuid.UUID{a, b}
	}
	return []uuid.UUID{b, a}
}
