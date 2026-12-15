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

//go:embed llm_wallet_hold.sql
var llmWalletHoldSQL string

// TryLLMWalletHold skips the separate quota reservation for ordinary wallet
// requests. Only (false, nil) permits the caller to use the lease path. In
// particular a lost database reply must never trigger another debit.
func TryLLMWalletHold(ctx context.Context, tx model.BillingTransaction, routingKey string) (bool, error) {
	if tx.Type != "hold" || tx.CorrID == "" || tx.UserID <= 0 || tx.Credits <= 0 ||
		tx.ModelCreditCharged != 0 || tx.TaskID != 0 || tx.LLMLogID != 0 {
		return false, errors.New("invalid LLM wallet hold")
	}
	if tx.APIKeyID <= 0 || routingKey == "" {
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	metrics := cloneMetrics(tx.Metrics)
	dedupe := ensureBillingDedupeKey(tx.UserID, tx.CorrID, "hold", tx.Credits, tx.Cost, 0, 0, 0, metrics)
	// Finish the accounting decision even if the HTTP client disconnects
	// mid-statement. The caller can then refund a confirmed hold normally.
	holdCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var applied, duplicate bool
	err := db.Engine.DB().QueryRowContext(holdCtx, llmWalletHoldSQL,
		tx.UserID, tx.APIKeyID, routingKey, tx.ChannelID, tx.Credits,
		tx.PoolKeyID, tx.CorrID, tx.Cost, metrics, time.Now(), dedupe).Scan(&applied, &duplicate)
	if err != nil {
		if isUniqueViolation(err) {
			return false, fmt.Errorf("%w: %v", ErrDuplicateBillingTransaction, err)
		}
		return false, fmt.Errorf("LLM wallet hold: %w", err)
	}
	if duplicate {
		return false, ErrDuplicateBillingTransaction
	}
	if applied {
		billing.InvalidateBalanceCache(holdCtx, tx.UserID)
	}
	return applied, nil
}
