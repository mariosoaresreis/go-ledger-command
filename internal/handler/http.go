// Package handler contains the Gin HTTP handlers.
// Each handler does exactly three things: decode request, call service, encode response.
// No business logic lives here.
package handler

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
	"github.com/mariosoaresreis/go-ledger-command/internal/ports"
)

type Handler struct {
	svc ports.CommandService
	log *zap.Logger
}

func New(svc ports.CommandService, log *zap.Logger) *Handler {
	return &Handler{svc: svc, log: log}
}

// Register wires all routes onto the given router group.
func (h *Handler) Register(rg *gin.RouterGroup) {
	rg.POST("/accounts",                   h.CreateAccount)
	rg.POST("/transactions",               h.PostTransaction)
	rg.POST("/transactions/:id/reversals", h.ReverseTransaction)
}

// ── POST /v1/accounts ────────────────────────────────────────────────────────
// Body:     { "owner_id": "<uuid>", "currency": "USD|EUR|BRL" }
// Response: 201 { account_id, owner_id, currency, balance, created_at }
func (h *Handler) CreateAccount(c *gin.Context) {
	var body struct {
		OwnerID  string `json:"owner_id"  binding:"required,uuid"`
		Currency string `json:"currency"  binding:"required,oneof=USD EUR BRL"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, errResp(err))
		return
	}

	acc, err := h.svc.CreateAccount(c.Request.Context(), ports.CreateAccountCmd{
		OwnerID:  uuid.MustParse(body.OwnerID),
		Currency: domain.Currency(body.Currency),
	})
	if err != nil {
		h.log.Error("CreateAccount", zap.Error(err))
		c.JSON(http.StatusInternalServerError, errResp(err))
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"account_id": acc.ID,
		"owner_id":   acc.OwnerID,
		"currency":   acc.Currency,
		"balance":    "0",
		"created_at": acc.CreatedAt,
	})
}

// ── POST /v1/transactions ─────────────────────────────────────────────────────
// Body:     { "idempotency_key", "debit_account_id", "credit_account_id",
//             "amount", "currency", "description"?, "metadata"? }
// Response: 201 { transaction_id, status, amount, currency, created_at }
//           409 duplicate idempotency_key (returns original result)
//           422 insufficient_funds | currency_mismatch
func (h *Handler) PostTransaction(c *gin.Context) {
	var body struct {
		IdempotencyKey  string            `json:"idempotency_key"   binding:"required"`
		DebitAccountID  string            `json:"debit_account_id"  binding:"required,uuid"`
		CreditAccountID string            `json:"credit_account_id" binding:"required,uuid"`
		Amount          string            `json:"amount"            binding:"required"`
		Currency        string            `json:"currency"          binding:"required,oneof=USD EUR BRL"`
		Description     string            `json:"description"`
		Metadata        map[string]string `json:"metadata"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, errResp(err))
		return
	}

	amount, err := decimal.NewFromString(body.Amount)
	if err != nil || !amount.IsPositive() {
		c.JSON(http.StatusBadRequest, errResp(errors.New("amount must be a positive decimal")))
		return
	}

	tx, err := h.svc.PostTransaction(c.Request.Context(), ports.PostTransactionCmd{
		IdempotencyKey:  body.IdempotencyKey,
		DebitAccountID:  uuid.MustParse(body.DebitAccountID),
		CreditAccountID: uuid.MustParse(body.CreditAccountID),
		Amount:          amount,
		Currency:        domain.Currency(body.Currency),
		Description:     body.Description,
		Metadata:        body.Metadata,
	})
	if err != nil {
		c.JSON(statusFor(err), errResp(err))
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"transaction_id":    tx.ID,
		"idempotency_key":   tx.IdempotencyKey,
		"debit_account_id":  tx.DebitAccountID,
		"credit_account_id": tx.CreditAccountID,
		"amount":            tx.Amount.String(),
		"currency":          tx.Currency,
		"status":            tx.Status,
		"created_at":        tx.CreatedAt,
	})
}

// ── POST /v1/transactions/:id/reversals ───────────────────────────────────────
// Body:     { "idempotency_key": "...", "description"? }
// Response: 201 { reversal_id, original_tx_id, status, created_at }
//           404 original not found
//           409 already reversed
func (h *Handler) ReverseTransaction(c *gin.Context) {
	txID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, errResp(errors.New("invalid transaction id")))
		return
	}

	var body struct {
		IdempotencyKey string `json:"idempotency_key" binding:"required"`
		Description    string `json:"description"`
	}
	if err := c.ShouldBindJSON(&body); err != nil {
		c.JSON(http.StatusBadRequest, errResp(err))
		return
	}

	reversal, err := h.svc.ReverseTransaction(c.Request.Context(), ports.ReverseTransactionCmd{
		OriginalTxID:   txID,
		IdempotencyKey: body.IdempotencyKey,
		Description:    body.Description,
	})
	if err != nil {
		c.JSON(statusFor(err), errResp(err))
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"reversal_id":    reversal.ID,
		"original_tx_id": txID,
		"status":         reversal.Status,
		"created_at":     reversal.CreatedAt,
	})
}

// ── helpers ──────────────────────────────────────────────────────────────────

func errResp(err error) gin.H { return gin.H{"error": err.Error()} }

func statusFor(err error) int {
	switch {
	case errors.Is(err, domain.ErrInsufficientFunds),
		errors.Is(err, domain.ErrCurrencyMismatch),
		errors.Is(err, domain.ErrInvalidAmount),
		errors.Is(err, domain.ErrSameAccount):
		return http.StatusUnprocessableEntity
	case errors.Is(err, domain.ErrAccountNotFound),
		errors.Is(err, domain.ErrTxNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrAlreadyReversed),
		errors.Is(err, domain.ErrIdempotencyConflict):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}
