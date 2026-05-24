// Package domain holds the pure business model for the ledger command side.
package domain

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestNewAccount(t *testing.T) {
	tests := []struct {
		name    string
		ownerID uuid.UUID
		wantErr bool
		errMsg  string
	}{
		{
			name:    "valid account creation",
			ownerID: uuid.New(),
			wantErr: false,
		},
		{
			name:    "nil owner id",
			ownerID: uuid.Nil,
			wantErr: true,
			errMsg:  "ownerID is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			acc, err := NewAccount(tt.ownerID, USD)
			if (err != nil) != tt.wantErr {
				t.Errorf("NewAccount() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && err != nil && err.Error() != tt.errMsg {
				t.Errorf("NewAccount() error message = %v, want %v", err.Error(), tt.errMsg)
			}
			if !tt.wantErr {
				if acc.ID == uuid.Nil {
					t.Error("NewAccount() account ID is nil")
				}
				if acc.OwnerID != tt.ownerID {
					t.Errorf("NewAccount() owner ID = %v, want %v", acc.OwnerID, tt.ownerID)
				}
				if acc.Currency != USD {
					t.Errorf("NewAccount() currency = %v, want %v", acc.Currency, USD)
				}
				if !acc.Balance.Equal(decimal.Zero) {
					t.Errorf("NewAccount() balance = %v, want 0", acc.Balance)
				}
				if !acc.Active {
					t.Error("NewAccount() active should be true")
				}
				if acc.Version != 1 {
					t.Errorf("NewAccount() version = %d, want 1", acc.Version)
				}
			}
		})
	}
}

func TestAccountAvailable(t *testing.T) {
	tests := []struct {
		name       string
		balance    string
		holdBalance string
		want       string
	}{
		{
			name:        "positive available",
			balance:     "100",
			holdBalance: "30",
			want:        "70",
		},
		{
			name:        "zero available",
			balance:     "100",
			holdBalance: "100",
			want:        "0",
		},
		{
			name:        "no hold",
			balance:     "100",
			holdBalance: "0",
			want:        "100",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balance, _ := decimal.NewFromString(tt.balance)
			hold, _ := decimal.NewFromString(tt.holdBalance)
			want, _ := decimal.NewFromString(tt.want)

			acc := &Account{Balance: balance, HoldBalance: hold}
			got := acc.Available()

			if !got.Equal(want) {
				t.Errorf("Available() = %v, want %v", got, want)
			}
		})
	}
}

func TestAccountCanDebit(t *testing.T) {
	tests := []struct {
		name       string
		balance    string
		holdBalance string
		debitAmount string
		wantErr    bool
		errType    error
	}{
		{
			name:        "valid debit",
			balance:     "100",
			holdBalance: "0",
			debitAmount: "50",
			wantErr:     false,
		},
		{
			name:        "exact balance",
			balance:     "100",
			holdBalance: "0",
			debitAmount: "100",
			wantErr:     false,
		},
		{
			name:        "insufficient funds",
			balance:     "100",
			holdBalance: "0",
			debitAmount: "101",
			wantErr:     true,
			errType:     ErrInsufficientFunds,
		},
		{
			name:        "with hold balance",
			balance:     "100",
			holdBalance: "30",
			debitAmount: "71",
			wantErr:     true,
			errType:     ErrInsufficientFunds,
		},
		{
			name:        "available after hold",
			balance:     "100",
			holdBalance: "30",
			debitAmount: "70",
			wantErr:     false,
		},
		{
			name:        "negative amount",
			balance:     "100",
			holdBalance: "0",
			debitAmount: "-10",
			wantErr:     true,
			errType:     ErrInvalidAmount,
		},
		{
			name:        "zero amount",
			balance:     "100",
			holdBalance: "0",
			debitAmount: "0",
			wantErr:     true,
			errType:     ErrInvalidAmount,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			balance, _ := decimal.NewFromString(tt.balance)
			hold, _ := decimal.NewFromString(tt.holdBalance)
			amount, _ := decimal.NewFromString(tt.debitAmount)

			acc := &Account{Balance: balance, HoldBalance: hold}
			err := acc.CanDebit(amount)

			if (err != nil) != tt.wantErr {
				t.Errorf("CanDebit() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && !errors.Is(err, tt.errType) {
				t.Errorf("CanDebit() error = %v, want %v", err, tt.errType)
			}
		})
	}
}

func TestNewTransaction(t *testing.T) {
	ownerID1 := uuid.New()
	ownerID2 := uuid.New()
	amount := decimal.NewFromInt(100)

	tests := []struct {
		name     string
		key      string
		debitID  uuid.UUID
		creditID uuid.UUID
		amount   decimal.Decimal
		wantErr  bool
		errType  error
	}{
		{
			name:     "valid transaction",
			key:      "idempotent-key-1",
			debitID:  ownerID1,
			creditID: ownerID2,
			amount:   amount,
			wantErr:  false,
		},
		{
			name:     "same accounts",
			key:      "idempotent-key-2",
			debitID:  ownerID1,
			creditID: ownerID1,
			amount:   amount,
			wantErr:  true,
			errType:  ErrSameAccount,
		},
		{
			name:     "negative amount",
			key:      "idempotent-key-3",
			debitID:  ownerID1,
			creditID: ownerID2,
			amount:   decimal.NewFromInt(-100),
			wantErr:  true,
			errType:  ErrInvalidAmount,
		},
		{
			name:     "zero amount",
			key:      "idempotent-key-4",
			debitID:  ownerID1,
			creditID: ownerID2,
			amount:   decimal.Zero,
			wantErr:  true,
			errType:  ErrInvalidAmount,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tx, err := NewTransaction(
				tt.key, tt.debitID, tt.creditID,
				tt.amount, USD, "test payment", nil,
			)

			if (err != nil) != tt.wantErr {
				t.Errorf("NewTransaction() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && !errors.Is(err, tt.errType) {
				t.Errorf("NewTransaction() error = %v, want %v", err, tt.errType)
			}
			if !tt.wantErr {
				if tx.ID == uuid.Nil {
					t.Error("NewTransaction() transaction ID is nil")
				}
				if tx.IdempotencyKey != tt.key {
					t.Errorf("NewTransaction() key = %v, want %v", tx.IdempotencyKey, tt.key)
				}
				if tx.Status != TxPending {
					t.Errorf("NewTransaction() status = %v, want %v", tx.Status, TxPending)
				}
			}
		})
	}
}

func TestTransactionPost(t *testing.T) {
	tests := []struct {
		name           string
		debitBalance   string
		creditBalance  string
		debitHold      string
		creditHold     string
		debitCurrency  Currency
		creditCurrency Currency
		txCurrency     Currency
		amount         string
		wantErr        bool
		errType        error
		expectDebitBal string
		expectCreditBal string
	}{
		{
			name:           "valid posting",
			debitBalance:   "100",
			creditBalance:  "50",
			debitHold:      "0",
			creditHold:     "0",
			debitCurrency:  USD,
			creditCurrency: USD,
			txCurrency:     USD,
			amount:         "30",
			wantErr:        false,
			expectDebitBal: "70",
			expectCreditBal: "80",
		},
		{
			name:           "insufficient funds",
			debitBalance:   "20",
			creditBalance:  "50",
			debitHold:      "0",
			creditHold:     "0",
			debitCurrency:  USD,
			creditCurrency: USD,
			txCurrency:     USD,
			amount:         "30",
			wantErr:        true,
			errType:        ErrInsufficientFunds,
		},
		{
			name:           "currency mismatch debit",
			debitBalance:   "100",
			creditBalance:  "50",
			debitHold:      "0",
			creditHold:     "0",
			debitCurrency:  EUR,
			creditCurrency: USD,
			txCurrency:     USD,
			amount:         "30",
			wantErr:        true,
			errType:        ErrCurrencyMismatch,
		},
		{
			name:           "currency mismatch credit",
			debitBalance:   "100",
			creditBalance:  "50",
			debitHold:      "0",
			creditHold:     "0",
			debitCurrency:  USD,
			creditCurrency: EUR,
			txCurrency:     USD,
			amount:         "30",
			wantErr:        true,
			errType:        ErrCurrencyMismatch,
		},
		{
			name:           "debit with hold insufficient",
			debitBalance:   "100",
			creditBalance:  "50",
			debitHold:      "30",
			creditHold:     "0",
			debitCurrency:  USD,
			creditCurrency: USD,
			txCurrency:     USD,
			amount:         "71",
			wantErr:        true,
			errType:        ErrInsufficientFunds,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			debitBal, _ := decimal.NewFromString(tt.debitBalance)
			creditBal, _ := decimal.NewFromString(tt.creditBalance)
			debitHold, _ := decimal.NewFromString(tt.debitHold)
			creditHold, _ := decimal.NewFromString(tt.creditHold)
			amount, _ := decimal.NewFromString(tt.amount)

			debit := &Account{
				ID:          uuid.New(),
				Currency:    tt.debitCurrency,
				Balance:     debitBal,
				HoldBalance: debitHold,
				Version:     1,
			}
			credit := &Account{
				ID:          uuid.New(),
				Currency:    tt.creditCurrency,
				Balance:     creditBal,
				HoldBalance: creditHold,
				Version:     1,
			}

			tx, _ := NewTransaction(
				"test-key",
				debit.ID, credit.ID,
				amount, tt.txCurrency, "test", nil,
			)

			entries, err := tx.Post(debit, credit)

			if (err != nil) != tt.wantErr {
				t.Errorf("Post() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr && !errors.Is(err, tt.errType) {
				t.Errorf("Post() error = %v, want %v", err, tt.errType)
			}

			if !tt.wantErr {
				if len(entries) != 2 {
					t.Errorf("Post() entries count = %d, want 2", len(entries))
				}

				expectDebitBal, _ := decimal.NewFromString(tt.expectDebitBal)
				if !debit.Balance.Equal(expectDebitBal) {
					t.Errorf("Post() debit balance = %v, want %v", debit.Balance, expectDebitBal)
				}

				expectCreditBal, _ := decimal.NewFromString(tt.expectCreditBal)
				if !credit.Balance.Equal(expectCreditBal) {
					t.Errorf("Post() credit balance = %v, want %v", credit.Balance, expectCreditBal)
				}

				if tx.Status != TxPosted {
					t.Errorf("Post() tx status = %v, want %v", tx.Status, TxPosted)
				}

				if entries[0].Type != EntryDebit {
					t.Errorf("Post() first entry type = %v, want %v", entries[0].Type, EntryDebit)
				}
				if entries[1].Type != EntryCredit {
					t.Errorf("Post() second entry type = %v, want %v", entries[1].Type, EntryCredit)
				}

				if !entries[0].Amount.Equal(amount) {
					t.Errorf("Post() debit amount = %v, want %v", entries[0].Amount, amount)
				}
				if !entries[1].Amount.Equal(amount) {
					t.Errorf("Post() credit amount = %v, want %v", entries[1].Amount, amount)
				}
			}
		})
	}
}

func TestNewEvent(t *testing.T) {
	aggID := uuid.New()
	payload := map[string]string{"key": "value"}

	event := NewEvent(EventAccountCreated, aggID, "Account", payload)

	if event.ID == uuid.Nil {
		t.Error("NewEvent() event ID is nil")
	}
	if event.Type != EventAccountCreated {
		t.Errorf("NewEvent() type = %v, want %v", event.Type, EventAccountCreated)
	}
	if event.AggregateID != aggID {
		t.Errorf("NewEvent() aggregate ID = %v, want %v", event.AggregateID, aggID)
	}
	if event.AggregateType != "Account" {
		t.Errorf("NewEvent() aggregate type = %v, want %v", event.AggregateType, "Account")
	}
	// Verify payload is set (can't compare maps directly)
	if event.Payload == nil {
		t.Error("NewEvent() payload is nil")
	}
	if event.OccurredAt.IsZero() {
		t.Error("NewEvent() occurred_at is zero")
	}
}



