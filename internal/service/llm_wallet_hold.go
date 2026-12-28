package service

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/db"
	"fanapi/internal/model"
)

//go:embed llm_wallet_debit.sql
var llmWalletDebitSQL string

// TryLLMWalletHold skips the separate quota reservation for ordinary wallet
// requests. Only (false, nil) permits the caller to use the lease path. In
// particular a lost database reply must never trigger another debit.
func TryLLMWalletHold(ctx context.Context, tx model.BillingTransaction, routingKey string) (bool, error) {
	if tx.Type != "hold" {
		return false, errors.New("invalid LLM wallet hold")
	}
	return tryLLMWalletDebit(ctx, tx, routingKey, 0)
}

// TryLLMWalletSettle charges a positive token delta against the original
// wallet hold. As for a hold, only (false, nil) allows a quota debit.
func TryLLMWalletSettle(ctx context.Context, tx model.BillingTransaction, routingKey string, held int64) (bool, error) {
	if tx.Type != "settle" || held <= 0 {
		return false, errors.New("invalid LLM wallet settlement")
	}
	return tryLLMWalletDebit(ctx, tx, routingKey, held)
}

func tryLLMWalletDebit(ctx context.Context, tx model.BillingTransaction, routingKey string, held int64) (bool, error) {
	if tx.CorrID == "" || tx.UserID <= 0 || tx.Credits <= 0 ||
		tx.ModelCreditCharged != 0 || tx.TaskID != 0 || tx.LLMLogID != 0 {
		return false, errors.New("invalid LLM wallet debit")
	}
	if tx.APIKeyID <= 0 || routingKey == "" {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	metrics := cloneMetrics(tx.Metrics)
	metrics["atomic_wallet"] = true
	dedupe := ensureBillingDedupeKey(tx.UserID, tx.CorrID, tx.Type, tx.Credits, tx.Cost, 0, 0, 0, metrics)
	// Finish the accounting decision even if the HTTP client disconnects
	// mid-statement. The caller can then refund a confirmed hold normally.
	debitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var applied, duplicate, invalidHold bool
	err := db.Engine.DB().QueryRowContext(debitCtx, llmWalletDebitSQL,
		tx.UserID, tx.APIKeyID, routingKey, tx.ChannelID, tx.Credits,
		tx.PoolKeyID, tx.CorrID, tx.Cost, metrics, time.Now(), dedupe, tx.Type, held).Scan(&applied, &duplicate, &invalidHold)
	if err != nil {
		if tx.Type == "hold" && isUniqueViolation(err) {
			return false, fmt.Errorf("%w: %v", ErrDuplicateBillingTransaction, err)
		}
		return false, fmt.Errorf("LLM wallet %s: %w", tx.Type, err)
	}
	if duplicate {
		return false, ErrDuplicateBillingTransaction
	}
	if invalidHold {
		return false, errors.New("LLM settlement has no matching open wallet hold")
	}
	if applied {
		billing.InvalidateBalanceCache(debitCtx, tx.UserID)
	}
	return applied, nil
}
