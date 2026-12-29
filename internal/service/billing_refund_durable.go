package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"sync"
	"time"

	"fanapi/internal/billing"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/lib/pq"
)

const (
	durableRefundMode       = "db_refund_v1"
	inlineRefundTxTimeout   = 8 * time.Second
	inlineRefundLockTimeout = 2500 * time.Millisecond
	batchRefundTxTimeout    = 25 * time.Second
)

var (
	inlineRefundActive sync.Map
	refundWorkerWake   = make(chan struct{}, 1)
)

func tryAcquireInlineRefund(userID int64) (func(), bool) {
	if _, loaded := inlineRefundActive.LoadOrStore(userID, struct{}{}); loaded {
		return nil, false
	}
	return func() { inlineRefundActive.Delete(userID) }, true
}

func notifyRefundWorker() {
	select {
	case refundWorkerWake <- struct{}{}:
	default:
	}
}

func formatDBTimestamp(t time.Time) string {
	return t.Format("2006-01-02 15:04:05.999999")
}

func refundBackoff(attempts int64) time.Duration {
	if attempts < 1 {
		attempts = 1
	}
	backoff := time.Duration(attempts*attempts) * time.Second
	if backoff > 5*time.Minute {
		backoff = 5 * time.Minute
	}
	return backoff
}

// Old binaries only claim pending/running. Separate states prevent them from
// applying a new database-first intent using legacy pre-applied semantics.
func refundPendingStatus(metrics model.JSON) string {
	if metrics["refund_mode"] == durableRefundMode {
		return "pending_db"
	}
	return "pending"
}

// Refund events are identified by request and phase, not mutable usage or
// error text. Each request settles once, or aborts once; retries use a new corr.
func durableRefundDedupeKey(userID int64, corrID string, metrics model.JSON) string {
	if key, _ := metrics["refund_dedupe_key"].(string); key != "" {
		return key
	}
	phase := "abort"
	if _, ok := metrics["actual_cost"]; ok {
		phase = "settlement"
	}
	if metrics["reason"] == "image_count_adjust" {
		phase = "settlement"
	}
	payload, _ := json.Marshal([]interface{}{userID, corrID, phase})
	sum := sha256.Sum256(payload)
	key := "db-refund:" + hex.EncodeToString(sum[:])
	metrics["refund_dedupe_key"] = key
	return key
}

func refundIntentMatchesJob(job model.BillingRefundJob, userID, channelID, apiKeyID, poolKeyID int64, corrID string, credits, cost, modelCredits int64, routingKey string) bool {
	jobRouting, _ := job.Metrics["routing_key"].(string)
	jobMode, _ := job.Metrics["refund_mode"].(string)
	return job.UserID == userID &&
		job.CorrID == corrID &&
		job.Credits == credits &&
		job.ModelCreditRefunded == modelCredits &&
		job.Cost == cost &&
		job.ChannelID == channelID &&
		job.APIKeyID == apiKeyID &&
		job.PoolKeyID == poolKeyID &&
		jobRouting == routingKey &&
		jobMode == durableRefundMode
}

func prepareDurableRefundMetrics(metrics model.JSON, dedupeKey string, cause error) model.JSON {
	out := cloneMetrics(metrics)
	out["refund_mode"] = durableRefundMode
	out["refund_retry_job"] = true
	out["skip_redis_sync"] = true
	if dedupeKey != "" {
		out["refund_dedupe_key"] = dedupeKey
	}
	if cause != nil {
		out["deferred_error"] = cause.Error()
	}
	return out
}

func marshalMetricsJSON(metrics model.JSON) string {
	if metrics == nil {
		return "{}"
	}
	b, err := json.Marshal(metrics)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// RefundTx durably accepts a refund before changing any money. A nil return
// means the refund is committed or its intent is queued for retry. Redis is
// never credited: general refunds return to users.balance, and model credits,
// the ledger and reward attribution commit in the same database transaction.
func RefundTx(ctx context.Context, userID, channelID, apiKeyID, poolKeyID int64, corrID string, credits, cost, modelCredits int64, metrics model.JSON) error {
	if credits == 0 {
		return nil
	}
	if userID <= 0 || corrID == "" || credits < 0 || modelCredits < 0 || modelCredits > credits {
		return fmt.Errorf("invalid refund intent")
	}
	metrics = cloneMetrics(metrics)
	routingKey, _ := metrics["routing_key"].(string)
	if modelCredits > 0 && routingKey == "" {
		return fmt.Errorf("model credit refund requires routing_key")
	}
	metrics["refund_mode"] = durableRefundMode
	key := durableRefundDedupeKey(userID, corrID, metrics)
	jobMetrics := prepareDurableRefundMetrics(metrics, key, nil)
	spec := model.BillingRefundJob{
		UserID:              userID,
		ChannelID:           channelID,
		APIKeyID:            apiKeyID,
		PoolKeyID:           poolKeyID,
		CorrID:              corrID,
		Credits:             credits,
		Cost:                cost,
		ModelCreditRefunded: modelCredits,
		Metrics:             jobMetrics,
		DedupeKey:           key,
	}

	// Only one inline refund per user may hold a DB connection at a time.
	// Concurrent bursts immediately enqueue lock-free pending_db intents and
	// wake the batch worker so they settle together in a single transaction
	// without saturating the API server's DB connection pool.
	if release, ok := tryAcquireInlineRefund(userID); ok {
		defer release()
		outcome := tryInlineDurableRefund(ctx, spec)
		if outcome.committed {
			billing.InvalidateModelCreditCache(userID, routingKey)
			return nil
		}
		if outcome.existingJob {
			return handleExistingInlineRefundJob(ctx, spec, routingKey)
		}
		// Inline attempt failed (validation, lock timeout, trigger, or DB hiccup).
		// Durably persist the retry intent so the refund is never lost.
		cause := outcome.validationErr
		if cause == nil {
			cause = outcome.err
		}
		fallbackCtx := ctx
		if fallbackCtx.Err() != nil {
			var cancel context.CancelFunc
			fallbackCtx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
		}
		inserted, existing, enqueueErr := enqueueDurableRefundIntent(fallbackCtx, spec, cause)
		if enqueueErr != nil {
			return fmt.Errorf("persist refund intent: %w", enqueueErr)
		}
		if !inserted {
			if !refundIntentMatchesJob(existing, userID, channelID, apiKeyID, poolKeyID, corrID, credits, cost, modelCredits, routingKey) {
				return fmt.Errorf("refund dedupe key conflicts with existing intent")
			}
			return nil
		}
		if outcome.validationErr == nil {
			log.Printf("[billing-refund] inline attempt deferred user=%d corr_id=%s err=%v", userID, corrID, cause)
			notifyRefundWorker()
		}
		return nil
	}

	inserted, existing, err := enqueueDurableRefundIntent(ctx, spec, nil)
	if err != nil {
		return fmt.Errorf("persist refund intent: %w", err)
	}
	if !inserted {
		if !refundIntentMatchesJob(existing, userID, channelID, apiKeyID, poolKeyID, corrID, credits, cost, modelCredits, routingKey) {
			return fmt.Errorf("refund dedupe key conflicts with existing intent")
		}
		return nil
	}
	notifyRefundWorker()
	return nil
}

func handleExistingInlineRefundJob(ctx context.Context, spec model.BillingRefundJob, routingKey string) error {
	existing, found, err := getDurableRefundJobByDedupe(ctx, spec.DedupeKey)
	if err != nil {
		log.Printf("[billing-refund] accepted intent lookup deferred user=%d corr_id=%s err=%v", spec.UserID, spec.CorrID, err)
		notifyRefundWorker()
		return nil
	}
	if !found || !refundIntentMatchesJob(existing, spec.UserID, spec.ChannelID, spec.APIKeyID, spec.PoolKeyID, spec.CorrID, spec.Credits, spec.Cost, spec.ModelCreditRefunded, routingKey) {
		return fmt.Errorf("refund dedupe key conflicts with existing intent")
	}
	if existing.Status == "done" {
		return nil
	}
	claimed, err := claimBillingRefundJob(ctx, existing.ID)
	if err != nil || !claimed {
		notifyRefundWorker()
		return nil
	}
	existing.Status = "running_db"
	if _, err := processDurableRefundUserBatch(ctx, spec.UserID, []model.BillingRefundJob{existing}); err != nil {
		log.Printf("[billing-refund] accepted intent processing deferred user=%d corr_id=%s err=%v", spec.UserID, spec.CorrID, err)
		notifyRefundWorker()
	}
	return nil
}

func getDurableRefundJobByDedupe(ctx context.Context, dedupeKey string) (model.BillingRefundJob, bool, error) {
	var job model.BillingRefundJob
	found, err := db.Engine.Context(ctx).Where("dedupe_key = ? AND dedupe_key <> ''", dedupeKey).Get(&job)
	return job, found, err
}

func enqueueDurableRefundIntent(ctx context.Context, spec model.BillingRefundJob, cause error) (bool, model.BillingRefundJob, error) {
	now := time.Now()
	nextRun := now
	attempts := int64(0)
	lastErr := ""
	metrics := spec.Metrics
	if cause != nil {
		attempts = 1
		nextRun = now.Add(refundBackoff(attempts))
		lastErr = cause.Error()
		metrics = prepareDurableRefundMetrics(spec.Metrics, spec.DedupeKey, cause)
	}
	nowStr := formatDBTimestamp(now)
	nextRunStr := formatDBTimestamp(nextRun)
	var insertedID int64
	err := db.Engine.DB().QueryRowContext(ctx, `
INSERT INTO billing_refund_jobs (
	user_id, channel_id, api_key_id, pool_key_id, corr_id,
	credits, cost, model_credit_refunded, metrics, dedupe_key,
	status, attempts, next_run_at, last_error, created_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,'pending_db',$11,$12::timestamp,$13,$14::timestamp,$14::timestamp)
ON CONFLICT (dedupe_key) WHERE dedupe_key <> '' DO NOTHING
RETURNING id`,
		spec.UserID, spec.ChannelID, spec.APIKeyID, spec.PoolKeyID, spec.CorrID,
		spec.Credits, spec.Cost, spec.ModelCreditRefunded, marshalMetricsJSON(metrics), spec.DedupeKey,
		attempts, nextRunStr, lastErr, nowStr,
	).Scan(&insertedID)
	if err == nil {
		return true, model.BillingRefundJob{}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, model.BillingRefundJob{}, err
	}
	existing, found, lookupErr := getDurableRefundJobByDedupe(ctx, spec.DedupeKey)
	if lookupErr != nil {
		return false, model.BillingRefundJob{}, lookupErr
	}
	if !found {
		return false, model.BillingRefundJob{}, fmt.Errorf("refund intent conflict without existing row")
	}
	return false, existing, nil
}

type inlineRefundOutcome struct {
	committed     bool
	existingJob   bool
	validationErr error
	err           error
}

// tryInlineDurableRefund inserts the refund job as done and applies all
// accounting changes in a single database transaction (1 SyncRep commit).
func tryInlineDurableRefund(ctx context.Context, spec model.BillingRefundJob) inlineRefundOutcome {
	txCtx, cancel := context.WithTimeout(ctx, inlineRefundTxTimeout)
	defer cancel()

	tx, err := db.Engine.DB().BeginTx(txCtx, nil)
	if err != nil {
		return inlineRefundOutcome{err: err}
	}
	defer tx.Rollback()

	lockCtx, lockCancel := context.WithTimeout(txCtx, inlineRefundLockTimeout)
	var baseBalance, leaseBalance int64
	err = tx.QueryRowContext(lockCtx, `
SELECT u.balance,
       COALESCE((
           SELECT SUM(remaining_credits)::bigint
           FROM billing_quota_leases
           WHERE user_id = u.id AND status = 'active' AND expires_at > NOW()
       ), 0) AS lease_balance
FROM users u
WHERE u.id = $1
FOR NO KEY UPDATE OF u`, spec.UserID).Scan(&baseBalance, &leaseBalance)
	lockCancel()
	if errors.Is(err, sql.ErrNoRows) {
		return inlineRefundOutcome{validationErr: fmt.Errorf("refund user missing: %d", spec.UserID)}
	}
	if err != nil {
		return inlineRefundOutcome{err: err}
	}

	rows, err := tx.QueryContext(txCtx, `
SELECT 'job'::text AS kind, id::bigint AS v1, 0::bigint AS v2
FROM billing_refund_jobs
WHERE dedupe_key = $2 AND dedupe_key <> ''
UNION ALL
SELECT 'dedupe'::text AS kind, id::bigint AS v1, 0::bigint AS v2
FROM billing_transactions
WHERE type = 'refund'
  AND COALESCE(metrics->>'refund_dedupe_key', '') <> ''
  AND metrics->>'refund_dedupe_key' = $2
UNION ALL
SELECT 'net'::text AS kind,
       COALESCE(SUM(CASE WHEN type IN ('hold','charge','settle') THEN credits - model_credit_charged WHEN type = 'refund' THEN -(credits - model_credit_charged) ELSE 0 END), 0)::bigint AS v1,
       COALESCE(SUM(CASE WHEN type IN ('hold','charge','settle') THEN model_credit_charged WHEN type = 'refund' THEN -model_credit_charged ELSE 0 END), 0)::bigint AS v2
FROM billing_transactions
WHERE user_id = $1 AND corr_id <> '' AND corr_id = $3`, spec.UserID, spec.DedupeKey, spec.CorrID)
	if err != nil {
		return inlineRefundOutcome{err: err}
	}
	var existingJob, alreadyRefunded bool
	var netGeneral, netModel int64
	for rows.Next() {
		var kind string
		var v1, v2 int64
		if scanErr := rows.Scan(&kind, &v1, &v2); scanErr != nil {
			rows.Close()
			return inlineRefundOutcome{err: scanErr}
		}
		switch kind {
		case "job":
			existingJob = true
		case "dedupe":
			alreadyRefunded = true
		case "net":
			netGeneral, netModel = v1, v2
		}
	}
	if err := rows.Close(); err != nil {
		return inlineRefundOutcome{err: err}
	}
	if err := rows.Err(); err != nil {
		return inlineRefundOutcome{err: err}
	}
	if existingJob {
		return inlineRefundOutcome{existingJob: true}
	}

	nowStr := formatDBTimestamp(time.Now())
	metricsJSON := marshalMetricsJSON(spec.Metrics)
	if alreadyRefunded {
		if _, err := tx.ExecContext(txCtx, `
INSERT INTO billing_refund_jobs (
	user_id, channel_id, api_key_id, pool_key_id, corr_id,
	credits, cost, model_credit_refunded, metrics, dedupe_key,
	status, attempts, next_run_at, last_error, created_at, updated_at
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,'done',1,$11::timestamp,'',$11::timestamp,$11::timestamp)`,
			spec.UserID, spec.ChannelID, spec.APIKeyID, spec.PoolKeyID, spec.CorrID,
			spec.Credits, spec.Cost, spec.ModelCreditRefunded, metricsJSON, spec.DedupeKey, nowStr,
		); err != nil {
			if isUniqueViolation(err) {
				return inlineRefundOutcome{existingJob: true}
			}
			return inlineRefundOutcome{err: err}
		}
		if err := tx.Commit(); err != nil {
			return inlineRefundOutcome{err: err}
		}
		return inlineRefundOutcome{committed: true}
	}

	if valErr := validateRefundAmounts(spec.Credits, spec.ModelCreditRefunded, netGeneral, netModel, spec.Metrics); valErr != nil {
		return inlineRefundOutcome{validationErr: valErr}
	}

	general := spec.Credits - spec.ModelCreditRefunded
	var rebateID, rebateGeneral, rebateReward, rebateEligible int64
	tracked := true
	err = tx.QueryRowContext(txCtx, `
SELECT id, general_credits, reward_credits, eligible_credits
FROM invite_rebates
WHERE user_id = $1 AND corr_id = $2
FOR UPDATE`, spec.UserID, spec.CorrID).Scan(&rebateID, &rebateGeneral, &rebateReward, &rebateEligible)
	if errors.Is(err, sql.ErrNoRows) {
		tracked = false
	} else if err != nil {
		return inlineRefundOutcome{err: err}
	}

	var rewardReturn int64
	var newRebateGeneral, newRebateReward, newRebateEligible int64
	legacyRebateCredits := int64(0)
	if tracked {
		rewardReturn = min(rebateReward, max(int64(0), general-(rebateGeneral-rebateReward)))
		newRebateGeneral = max(int64(0), rebateGeneral-general)
		newRebateReward = rebateReward - rewardReturn
		newRebateEligible = max(int64(0), rebateEligible-(spec.Credits-rewardReturn))
	} else {
		legacyRebateCredits = spec.Credits
	}

	if spec.ModelCreditRefunded > 0 {
		routingKey, _ := spec.Metrics["routing_key"].(string)
		if err := billing.RefundModelCreditSQLTx(txCtx, tx, spec.UserID, routingKey, spec.ModelCreditRefunded); err != nil {
			return inlineRefundOutcome{err: err}
		}
	}

	balanceAfter := baseBalance + leaseBalance + general
	postJob := postBillingJobForTx(spec.UserID, spec.PoolKeyID, "refund", legacyRebateCredits, spec.Cost)
	hasPost := postJob != nil
	postCredits, postCost, postRebateDone := int64(0), int64(0), true
	if postJob != nil {
		postCredits = postJob.Credits
		postCost = postJob.Cost
		postRebateDone = legacyRebateCredits == 0
	}

	_, err = tx.ExecContext(txCtx, `
WITH ins_job AS (
	INSERT INTO billing_refund_jobs (
		user_id, channel_id, api_key_id, pool_key_id, corr_id,
		credits, cost, model_credit_refunded, metrics, dedupe_key,
		status, attempts, next_run_at, last_error, created_at, updated_at
	) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb,$10,'done',1,$11::timestamp,'',$11::timestamp,$11::timestamp)
	RETURNING id
), upd_user AS (
	UPDATE users
	SET balance = balance + $12,
	    reward_balance = reward_balance + $13
	WHERE id = $1 AND ($12 <> 0 OR $13 <> 0)
	RETURNING id
), ins_tx AS (
	INSERT INTO billing_transactions (
		user_id, channel_id, api_key_id, pool_key_id, corr_id, type,
		credits, cost, model_credit_charged, balance_after, metrics,
		llm_log_id, task_id, created_at
	) VALUES ($1,$2,$3,$4,$5,'refund',$6,$7,$8,$14,$9::jsonb,$15,$16,$11::timestamp)
	RETURNING id
), upd_rebate AS (
	UPDATE invite_rebates
	SET general_credits = $18,
	    reward_credits = $19,
	    eligible_credits = $20,
	    pending = true,
	    updated_at = $11::timestamp
	WHERE $17 AND id = $21
), ins_post AS (
	INSERT INTO billing_post_billing_jobs (
		user_id, pool_key_id, credits, cost, rebate_done, vendor_done,
		status, attempts, next_run_at, last_error, created_at, updated_at
	)
	SELECT $1, $4, $23, $24, $25, false, 'pending', 0, $11::timestamp, '', $11::timestamp, $11::timestamp
	WHERE $22
)
SELECT 1`,
		spec.UserID, spec.ChannelID, spec.APIKeyID, spec.PoolKeyID, spec.CorrID,
		spec.Credits, spec.Cost, spec.ModelCreditRefunded, metricsJSON, spec.DedupeKey,
		nowStr, general, rewardReturn, balanceAfter,
		metricInt64(spec.Metrics, "llm_log_id"), metricInt64(spec.Metrics, "task_id"),
		tracked, newRebateGeneral, newRebateReward, newRebateEligible, rebateID,
		hasPost, postCredits, postCost, postRebateDone,
	)
	if err != nil {
		if isUniqueViolation(err) {
			return inlineRefundOutcome{existingJob: true}
		}
		return inlineRefundOutcome{err: err}
	}
	if err := tx.Commit(); err != nil {
		return inlineRefundOutcome{err: err}
	}
	return inlineRefundOutcome{committed: true}
}

func validateRefundAmounts(credits, modelCredits, netGeneral, netModel int64, metrics model.JSON) error {
	if _, ok := metrics["recovery_expected_net"]; ok {
		expected := metricInt64(metrics, "recovery_expected_net")
		if netGeneral+netModel != expected {
			return fmt.Errorf("refund recovery net changed: actual=%d expected=%d", netGeneral+netModel, expected)
		}
	}
	if _, ok := metrics["recovery_expected_model_net"]; ok {
		expected := metricInt64(metrics, "recovery_expected_model_net")
		if netModel != expected {
			return fmt.Errorf("refund recovery model net changed: actual=%d expected=%d", netModel, expected)
		}
	}
	general := credits - modelCredits
	if general > netGeneral || modelCredits > netModel {
		return fmt.Errorf("refund exceeds remaining charge: requested_general=%d available_general=%d requested_model=%d available_model=%d",
			general, netGeneral, modelCredits, netModel)
	}
	return nil
}

// writeDurableRefund is called by WriteTx when metrics carry refund_mode=db_refund_v1.
// It uses the same row-lock and partial-index-friendly single transaction as the
// batch worker, avoiding the user-wide quota advisory lock and multi-RTT overhead.
func writeDurableRefund(ctx context.Context, userID, channelID, apiKeyID, poolKeyID int64, corrID string, credits, cost, modelCredits int64, metrics model.JSON) error {
	if credits <= 0 || modelCredits < 0 || modelCredits > credits || corrID == "" {
		return fmt.Errorf("invalid durable refund")
	}
	metrics = cloneMetrics(metrics)
	routingKey, _ := metrics["routing_key"].(string)
	if modelCredits > 0 && routingKey == "" {
		return fmt.Errorf("model credit refund requires routing_key")
	}
	key := durableRefundDedupeKey(userID, corrID, metrics)

	tx, err := db.Engine.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var baseBalance, leaseBalance int64
	err = tx.QueryRowContext(ctx, `
SELECT u.balance,
       COALESCE((
           SELECT SUM(remaining_credits)::bigint
           FROM billing_quota_leases
           WHERE user_id = u.id AND status = 'active' AND expires_at > NOW()
       ), 0) AS lease_balance
FROM users u
WHERE u.id = $1
FOR NO KEY UPDATE OF u`, userID).Scan(&baseBalance, &leaseBalance)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("refund user missing: %d", userID)
	}
	if err != nil {
		return err
	}

	rows, err := tx.QueryContext(ctx, `
SELECT 'dedupe'::text AS kind, id::bigint AS v1, 0::bigint AS v2
FROM billing_transactions
WHERE type = 'refund'
  AND COALESCE(metrics->>'refund_dedupe_key', '') <> ''
  AND metrics->>'refund_dedupe_key' = $2
UNION ALL
SELECT 'net'::text AS kind,
       COALESCE(SUM(CASE WHEN type IN ('hold','charge','settle') THEN credits - model_credit_charged WHEN type = 'refund' THEN -(credits - model_credit_charged) ELSE 0 END), 0)::bigint AS v1,
       COALESCE(SUM(CASE WHEN type IN ('hold','charge','settle') THEN model_credit_charged WHEN type = 'refund' THEN -model_credit_charged ELSE 0 END), 0)::bigint AS v2
FROM billing_transactions
WHERE user_id = $1 AND corr_id <> '' AND corr_id = $3`, userID, key, corrID)
	if err != nil {
		return err
	}
	var alreadyRefunded bool
	var netGeneral, netModel int64
	for rows.Next() {
		var kind string
		var v1, v2 int64
		if scanErr := rows.Scan(&kind, &v1, &v2); scanErr != nil {
			rows.Close()
			return scanErr
		}
		if kind == "dedupe" {
			alreadyRefunded = true
		} else if kind == "net" {
			netGeneral, netModel = v1, v2
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if alreadyRefunded {
		return tx.Commit()
	}

	if err := validateRefundAmounts(credits, modelCredits, netGeneral, netModel, metrics); err != nil {
		return err
	}

	general := credits - modelCredits
	var rebateID, rebateGeneral, rebateReward, rebateEligible int64
	tracked := true
	err = tx.QueryRowContext(ctx, `
SELECT id, general_credits, reward_credits, eligible_credits
FROM invite_rebates
WHERE user_id = $1 AND corr_id = $2
FOR UPDATE`, userID, corrID).Scan(&rebateID, &rebateGeneral, &rebateReward, &rebateEligible)
	if errors.Is(err, sql.ErrNoRows) {
		tracked = false
	} else if err != nil {
		return err
	}

	var rewardReturn int64
	var newRebateGeneral, newRebateReward, newRebateEligible int64
	legacyRebateCredits := int64(0)
	if tracked {
		rewardReturn = min(rebateReward, max(int64(0), general-(rebateGeneral-rebateReward)))
		newRebateGeneral = max(int64(0), rebateGeneral-general)
		newRebateReward = rebateReward - rewardReturn
		newRebateEligible = max(int64(0), rebateEligible-(credits-rewardReturn))
	} else {
		legacyRebateCredits = credits
	}

	if modelCredits > 0 {
		if err := billing.RefundModelCreditSQLTx(ctx, tx, userID, routingKey, modelCredits); err != nil {
			return err
		}
	}

	nowStr := formatDBTimestamp(time.Now())
	balanceAfter := baseBalance + leaseBalance + general
	postJob := postBillingJobForTx(userID, poolKeyID, "refund", legacyRebateCredits, cost)
	hasPost := postJob != nil
	postCredits, postCost, postRebateDone := int64(0), int64(0), true
	if postJob != nil {
		postCredits = postJob.Credits
		postCost = postJob.Cost
		postRebateDone = legacyRebateCredits == 0
	}

	_, err = tx.ExecContext(ctx, `
WITH upd_user AS (
	UPDATE users
	SET balance = balance + $11,
	    reward_balance = reward_balance + $12
	WHERE id = $1 AND ($11 <> 0 OR $12 <> 0)
	RETURNING id
), ins_tx AS (
	INSERT INTO billing_transactions (
		user_id, channel_id, api_key_id, pool_key_id, corr_id, type,
		credits, cost, model_credit_charged, balance_after, metrics,
		llm_log_id, task_id, created_at
	) VALUES ($1,$2,$3,$4,$5,'refund',$6,$7,$8,$13,$9::jsonb,$14,$15,$10::timestamp)
	RETURNING id
), upd_rebate AS (
	UPDATE invite_rebates
	SET general_credits = $17,
	    reward_credits = $18,
	    eligible_credits = $19,
	    pending = true,
	    updated_at = $10::timestamp
	WHERE $16 AND id = $20
), ins_post AS (
	INSERT INTO billing_post_billing_jobs (
		user_id, pool_key_id, credits, cost, rebate_done, vendor_done,
		status, attempts, next_run_at, last_error, created_at, updated_at
	)
	SELECT $1, $4, $22, $23, $24, false, 'pending', 0, $10::timestamp, '', $10::timestamp, $10::timestamp
	WHERE $21
)
SELECT 1`,
		userID, channelID, apiKeyID, poolKeyID, corrID,
		credits, cost, modelCredits, marshalMetricsJSON(metrics), nowStr,
		general, rewardReturn, balanceAfter,
		metricInt64(metrics, "llm_log_id"), metricInt64(metrics, "task_id"),
		tracked, newRebateGeneral, newRebateReward, newRebateEligible, rebateID,
		hasPost, postCredits, postCost, postRebateDone,
	)
	if err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	billing.InvalidateModelCreditCache(userID, routingKey)
	return nil
}

type durableRefundCandidate struct {
	job        model.BillingRefundJob
	metrics    model.JSON
	dedupeKey  string
	routingKey string
}

type durableRefundFailure struct {
	id        int64
	attempts  int64
	nextRunAt string
	lastError string
}

type durableRebateState struct {
	id       int64
	general  int64
	reward   int64
	eligible int64
	modified bool
}

type durableNetCharge struct {
	general int64
	model   int64
}

// claimPendingDurableRefundJobs atomically claims up to limit due pending_db
// jobs across users in round-robin order using SKIP LOCKED so multiple API
// instances never collide and one high-volume user cannot starve smaller users.
func claimPendingDurableRefundJobs(ctx context.Context, now time.Time, limit int) ([]model.BillingRefundJob, error) {
	if limit <= 0 {
		limit = 100
	}
	nowStr := formatDBTimestamp(now)
	rows, err := db.Engine.DB().QueryContext(ctx, `
WITH due AS (
	SELECT id, user_id,
	       row_number() OVER (PARTITION BY user_id ORDER BY id ASC) AS rn
	FROM billing_refund_jobs
	WHERE status = 'pending_db' AND next_run_at <= $1::timestamp
), picked AS (
	SELECT b.id
	FROM due
	JOIN billing_refund_jobs b ON b.id = due.id
	WHERE b.status = 'pending_db' AND b.next_run_at <= $1::timestamp
	ORDER BY due.rn ASC, b.id ASC
	LIMIT $2
	FOR UPDATE OF b SKIP LOCKED
)
UPDATE billing_refund_jobs j
SET status = 'running_db', updated_at = $1::timestamp
FROM picked
WHERE j.id = picked.id AND j.status = 'pending_db'
RETURNING j.id, j.user_id, COALESCE(j.channel_id, 0), COALESCE(j.api_key_id, 0), j.pool_key_id,
          COALESCE(j.corr_id, ''), j.credits, j.cost, j.model_credit_refunded,
          COALESCE(j.metrics, '{}'::jsonb), j.dedupe_key, j.status, j.attempts,
          j.next_run_at, COALESCE(j.last_error, ''), j.created_at, j.updated_at`,
		nowStr, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var jobs []model.BillingRefundJob
	for rows.Next() {
		var j model.BillingRefundJob
		var rawMetrics []byte
		var nextRunAt, createdAt, updatedAt sql.NullTime
		if err := rows.Scan(
			&j.ID, &j.UserID, &j.ChannelID, &j.APIKeyID, &j.PoolKeyID,
			&j.CorrID, &j.Credits, &j.Cost, &j.ModelCreditRefunded,
			&rawMetrics, &j.DedupeKey, &j.Status, &j.Attempts,
			&nextRunAt, &j.LastError, &createdAt, &updatedAt,
		); err != nil {
			return nil, err
		}
		if len(rawMetrics) > 0 {
			_ = json.Unmarshal(rawMetrics, &j.Metrics)
		}
		if j.Metrics == nil {
			j.Metrics = model.JSON{}
		}
		if nextRunAt.Valid {
			j.NextRunAt = nextRunAt.Time
		}
		if createdAt.Valid {
			j.CreatedAt = createdAt.Time
		}
		if updatedAt.Valid {
			j.UpdatedAt = updatedAt.Time
		}
		jobs = append(jobs, j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return jobs, nil
}

// processDurableRefundUserBatch settles all claimed running_db refund jobs for
// a single user in ONE database transaction (1 users UPDATE, 1 SyncRep commit).
// Validation errors on individual jobs (such as over-refunds) record backoff on
// those specific rows without aborting valid jobs in the same batch.
func processDurableRefundUserBatch(ctx context.Context, userID int64, jobs []model.BillingRefundJob) (int, error) {
	if len(jobs) == 0 {
		return 0, nil
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].ID < jobs[j].ID })

	now := time.Now()
	nowStr := formatDBTimestamp(now)

	candidates := make([]durableRefundCandidate, 0, len(jobs))
	failures := make([]durableRefundFailure, 0)
	dedupeSet := make(map[string]struct{}, len(jobs))
	corrSet := make(map[string]struct{}, len(jobs))

	for _, job := range jobs {
		metrics := cloneMetrics(job.Metrics)
		metrics["refund_mode"] = durableRefundMode
		metrics["refund_retry_job"] = true
		metrics["skip_redis_sync"] = true
		if job.DedupeKey != "" {
			metrics["refund_dedupe_key"] = job.DedupeKey
		}
		routingKey, _ := metrics["routing_key"].(string)
		if job.Credits <= 0 || job.ModelCreditRefunded < 0 || job.ModelCreditRefunded > job.Credits || job.CorrID == "" {
			attempts := job.Attempts + 1
			failures = append(failures, durableRefundFailure{
				id:        job.ID,
				attempts:  attempts,
				nextRunAt: formatDBTimestamp(now.Add(refundBackoff(attempts))),
				lastError: "invalid durable refund",
			})
			continue
		}
		if job.ModelCreditRefunded > 0 && routingKey == "" {
			attempts := job.Attempts + 1
			failures = append(failures, durableRefundFailure{
				id:        job.ID,
				attempts:  attempts,
				nextRunAt: formatDBTimestamp(now.Add(refundBackoff(attempts))),
				lastError: "model credit refund requires routing_key",
			})
			continue
		}
		key := job.DedupeKey
		if key == "" {
			key = durableRefundDedupeKey(job.UserID, job.CorrID, metrics)
		}
		candidates = append(candidates, durableRefundCandidate{
			job:        job,
			metrics:    metrics,
			dedupeKey:  key,
			routingKey: routingKey,
		})
		dedupeSet[key] = struct{}{}
		corrSet[job.CorrID] = struct{}{}
	}

	if len(candidates) == 0 {
		if err := applyDurableRefundFailures(ctx, failures, nowStr); err != nil {
			releaseDurableRefundBatchOnError(jobs, err)
			return 0, err
		}
		return len(failures), nil
	}

	txCtx, cancel := context.WithTimeout(ctx, batchRefundTxTimeout)
	defer cancel()

	tx, err := db.Engine.DB().BeginTx(txCtx, nil)
	if err != nil {
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}
	defer tx.Rollback()

	var baseBalance, leaseBalance int64
	err = tx.QueryRowContext(txCtx, `
SELECT u.balance,
       COALESCE((
           SELECT SUM(remaining_credits)::bigint
           FROM billing_quota_leases
           WHERE user_id = u.id AND status = 'active' AND expires_at > NOW()
       ), 0) AS lease_balance
FROM users u
WHERE u.id = $1
FOR NO KEY UPDATE OF u`, userID).Scan(&baseBalance, &leaseBalance)
	if errors.Is(err, sql.ErrNoRows) {
		_ = tx.Rollback()
		missingMsg := fmt.Sprintf("refund user missing: %d", userID)
		for _, c := range candidates {
			attempts := c.job.Attempts + 1
			failures = append(failures, durableRefundFailure{
				id:        c.job.ID,
				attempts:  attempts,
				nextRunAt: formatDBTimestamp(now.Add(refundBackoff(attempts))),
				lastError: missingMsg,
			})
		}
		if err := applyDurableRefundFailures(ctx, failures, nowStr); err != nil {
			releaseDurableRefundBatchOnError(jobs, err)
			return 0, err
		}
		return len(failures), nil
	}
	if err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}

	dedupeKeys := make([]string, 0, len(dedupeSet))
	for k := range dedupeSet {
		dedupeKeys = append(dedupeKeys, k)
	}
	corrIDs := make([]string, 0, len(corrSet))
	for c := range corrSet {
		corrIDs = append(corrIDs, c)
	}

	rows, err := tx.QueryContext(txCtx, `
SELECT 'dedupe'::text AS kind,
       metrics->>'refund_dedupe_key' AS key_val,
       0::bigint AS general_net,
       0::bigint AS model_net
FROM billing_transactions
WHERE type = 'refund'
  AND COALESCE(metrics->>'refund_dedupe_key', '') <> ''
  AND metrics->>'refund_dedupe_key' = ANY($2::text[])
UNION ALL
SELECT 'net'::text AS kind,
       corr_id AS key_val,
       COALESCE(SUM(CASE WHEN type IN ('hold','charge','settle') THEN credits - model_credit_charged WHEN type = 'refund' THEN -(credits - model_credit_charged) ELSE 0 END), 0)::bigint AS general_net,
       COALESCE(SUM(CASE WHEN type IN ('hold','charge','settle') THEN model_credit_charged WHEN type = 'refund' THEN -model_credit_charged ELSE 0 END), 0)::bigint AS model_net
FROM billing_transactions
WHERE user_id = $1 AND corr_id <> '' AND corr_id = ANY($3::text[])
GROUP BY corr_id`, userID, pq.Array(dedupeKeys), pq.Array(corrIDs))
	if err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}
	alreadyRefunded := make(map[string]bool, len(dedupeKeys))
	netByCorr := make(map[string]*durableNetCharge, len(corrIDs))
	for rows.Next() {
		var kind, keyVal string
		var gNet, mNet int64
		if scanErr := rows.Scan(&kind, &keyVal, &gNet, &mNet); scanErr != nil {
			rows.Close()
			_ = tx.Rollback()
			releaseDurableRefundBatchOnError(jobs, scanErr)
			return 0, scanErr
		}
		if kind == "dedupe" {
			alreadyRefunded[keyVal] = true
		} else if kind == "net" {
			netByCorr[keyVal] = &durableNetCharge{general: gNet, model: mNet}
		}
	}
	if err := rows.Close(); err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}
	if err := rows.Err(); err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}

	rebateRows, err := tx.QueryContext(txCtx, `
SELECT id, corr_id, general_credits, reward_credits, eligible_credits
FROM invite_rebates
WHERE user_id = $1 AND corr_id = ANY($2::text[])
ORDER BY id
FOR UPDATE`, userID, pq.Array(corrIDs))
	if err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}
	rebateByCorr := make(map[string]*durableRebateState, len(corrIDs))
	rebateOrder := make([]*durableRebateState, 0, len(corrIDs))
	for rebateRows.Next() {
		var st durableRebateState
		var corr string
		if scanErr := rebateRows.Scan(&st.id, &corr, &st.general, &st.reward, &st.eligible); scanErr != nil {
			rebateRows.Close()
			_ = tx.Rollback()
			releaseDurableRefundBatchOnError(jobs, scanErr)
			return 0, scanErr
		}
		rebateByCorr[corr] = &st
		rebateOrder = append(rebateOrder, &st)
	}
	if err := rebateRows.Close(); err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}
	if err := rebateRows.Err(); err != nil {
		_ = tx.Rollback()
		releaseDurableRefundBatchOnError(jobs, err)
		return 0, err
	}

	var totalGeneral, totalRewardReturn int64
	modelCreditAdds := make(map[string]int64)
	touchedRoutingKeys := make(map[string]struct{})

	txChannelIDs := make([]int64, 0, len(candidates))
	txAPIKeyIDs := make([]int64, 0, len(candidates))
	txPoolKeyIDs := make([]int64, 0, len(candidates))
	txCorrIDs := make([]string, 0, len(candidates))
	txCredits := make([]int64, 0, len(candidates))
	txCosts := make([]int64, 0, len(candidates))
	txModelCredits := make([]int64, 0, len(candidates))
	txBalanceAfter := make([]int64, 0, len(candidates))
	txMetrics := make([]string, 0, len(candidates))
	txLLMLogIDs := make([]int64, 0, len(candidates))
	txTaskIDs := make([]int64, 0, len(candidates))

	postPoolKeyIDs := make([]int64, 0, len(candidates))
	postCredits := make([]int64, 0, len(candidates))
	postCosts := make([]int64, 0, len(candidates))
	postRebateDone := make([]bool, 0, len(candidates))

	doneJobIDs := make([]int64, 0, len(candidates))

	for _, c := range candidates {
		if alreadyRefunded[c.dedupeKey] {
			doneJobIDs = append(doneJobIDs, c.job.ID)
			continue
		}
		net := netByCorr[c.job.CorrID]
		if net == nil {
			net = &durableNetCharge{}
			netByCorr[c.job.CorrID] = net
		}
		if valErr := validateRefundAmounts(c.job.Credits, c.job.ModelCreditRefunded, net.general, net.model, c.metrics); valErr != nil {
			attempts := c.job.Attempts + 1
			failures = append(failures, durableRefundFailure{
				id:        c.job.ID,
				attempts:  attempts,
				nextRunAt: formatDBTimestamp(now.Add(refundBackoff(attempts))),
				lastError: valErr.Error(),
			})
			continue
		}

		general := c.job.Credits - c.job.ModelCreditRefunded
		alreadyRefunded[c.dedupeKey] = true
		net.general -= general
		net.model -= c.job.ModelCreditRefunded
		totalGeneral += general
		balanceAfter := baseBalance + leaseBalance + totalGeneral

		legacyRebateCredits := int64(0)
		if st, tracked := rebateByCorr[c.job.CorrID]; tracked {
			reward := min(st.reward, max(int64(0), general-(st.general-st.reward)))
			st.general = max(int64(0), st.general-general)
			st.reward -= reward
			st.eligible = max(int64(0), st.eligible-(c.job.Credits-reward))
			st.modified = true
			totalRewardReturn += reward
		} else {
			legacyRebateCredits = c.job.Credits
		}

		if c.job.ModelCreditRefunded > 0 {
			modelCreditAdds[c.routingKey] += c.job.ModelCreditRefunded
		}
		touchedRoutingKeys[c.routingKey] = struct{}{}

		txChannelIDs = append(txChannelIDs, c.job.ChannelID)
		txAPIKeyIDs = append(txAPIKeyIDs, c.job.APIKeyID)
		txPoolKeyIDs = append(txPoolKeyIDs, c.job.PoolKeyID)
		txCorrIDs = append(txCorrIDs, c.job.CorrID)
		txCredits = append(txCredits, c.job.Credits)
		txCosts = append(txCosts, c.job.Cost)
		txModelCredits = append(txModelCredits, c.job.ModelCreditRefunded)
		txBalanceAfter = append(txBalanceAfter, balanceAfter)
		txMetrics = append(txMetrics, marshalMetricsJSON(c.metrics))
		txLLMLogIDs = append(txLLMLogIDs, metricInt64(c.metrics, "llm_log_id"))
		txTaskIDs = append(txTaskIDs, metricInt64(c.metrics, "task_id"))

		if postJob := postBillingJobForTx(userID, c.job.PoolKeyID, "refund", legacyRebateCredits, c.job.Cost); postJob != nil {
			postPoolKeyIDs = append(postPoolKeyIDs, postJob.PoolKeyID)
			postCredits = append(postCredits, postJob.Credits)
			postCosts = append(postCosts, postJob.Cost)
			postRebateDone = append(postRebateDone, legacyRebateCredits == 0)
		}

		doneJobIDs = append(doneJobIDs, c.job.ID)
	}

	if len(modelCreditAdds) > 0 {
		keys := make([]string, 0, len(modelCreditAdds))
		for k := range modelCreditAdds {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := billing.RefundModelCreditSQLTx(txCtx, tx, userID, k, modelCreditAdds[k]); err != nil {
				_ = tx.Rollback()
				return fallbackOrReleaseBatch(ctx, userID, jobs, err)
			}
		}
	}

	rebateIDs := make([]int64, 0, len(rebateOrder))
	rebateGenerals := make([]int64, 0, len(rebateOrder))
	rebateRewards := make([]int64, 0, len(rebateOrder))
	rebateEligibles := make([]int64, 0, len(rebateOrder))
	for _, st := range rebateOrder {
		if !st.modified {
			continue
		}
		rebateIDs = append(rebateIDs, st.id)
		rebateGenerals = append(rebateGenerals, st.general)
		rebateRewards = append(rebateRewards, st.reward)
		rebateEligibles = append(rebateEligibles, st.eligible)
	}

	failIDs := make([]int64, 0, len(failures))
	failAttempts := make([]int64, 0, len(failures))
	failNextRuns := make([]string, 0, len(failures))
	failErrors := make([]string, 0, len(failures))
	for _, f := range failures {
		failIDs = append(failIDs, f.id)
		failAttempts = append(failAttempts, f.attempts)
		failNextRuns = append(failNextRuns, f.nextRunAt)
		failErrors = append(failErrors, f.lastError)
	}

	_, err = tx.ExecContext(txCtx, `
WITH upd_user AS (
	UPDATE users
	SET balance = balance + $2,
	    reward_balance = reward_balance + $3
	WHERE id = $1 AND ($2 <> 0 OR $3 <> 0)
	RETURNING id
), ins_tx AS (
	INSERT INTO billing_transactions (
		user_id, channel_id, api_key_id, pool_key_id, corr_id, type,
		credits, cost, model_credit_charged, balance_after, metrics,
		llm_log_id, task_id, created_at
	)
	SELECT $1, v.channel_id, v.api_key_id, v.pool_key_id, v.corr_id, 'refund',
	       v.credits, v.cost, v.model_credit_charged, v.balance_after, v.metrics::jsonb,
	       v.llm_log_id, v.task_id, $4::timestamp
	FROM unnest(
		$5::bigint[], $6::bigint[], $7::bigint[], $8::text[],
		$9::bigint[], $10::bigint[], $11::bigint[], $12::bigint[],
		$13::text[], $14::bigint[], $15::bigint[]
	) AS v(channel_id, api_key_id, pool_key_id, corr_id,
	       credits, cost, model_credit_charged, balance_after,
	       metrics, llm_log_id, task_id)
), upd_rebates AS (
	UPDATE invite_rebates r
	SET general_credits = v.general_credits,
	    reward_credits = v.reward_credits,
	    eligible_credits = v.eligible_credits,
	    pending = true,
	    updated_at = $4::timestamp
	FROM unnest(
		$16::bigint[], $17::bigint[], $18::bigint[], $19::bigint[]
	) AS v(id, general_credits, reward_credits, eligible_credits)
	WHERE r.id = v.id
), ins_post AS (
	INSERT INTO billing_post_billing_jobs (
		user_id, pool_key_id, credits, cost, rebate_done, vendor_done,
		status, attempts, next_run_at, last_error, created_at, updated_at
	)
	SELECT $1, v.pool_key_id, v.credits, v.cost, v.rebate_done, false,
	       'pending', 0, $4::timestamp, '', $4::timestamp, $4::timestamp
	FROM unnest(
		$20::bigint[], $21::bigint[], $22::bigint[], $23::boolean[]
	) AS v(pool_key_id, credits, cost, rebate_done)
), upd_done AS (
	UPDATE billing_refund_jobs
	SET status = 'done',
	    attempts = attempts + 1,
	    last_error = '',
	    updated_at = $4::timestamp
	WHERE id = ANY($24::bigint[])
), upd_failed AS (
	UPDATE billing_refund_jobs j
	SET status = 'pending_db',
	    attempts = v.attempts,
	    next_run_at = v.next_run_at::timestamp,
	    last_error = v.last_error,
	    updated_at = $4::timestamp
	FROM unnest(
		$25::bigint[], $26::bigint[], $27::text[], $28::text[]
	) AS v(id, attempts, next_run_at, last_error)
	WHERE j.id = v.id
)
SELECT 1`,
		userID, totalGeneral, totalRewardReturn, nowStr,
		pq.Array(txChannelIDs), pq.Array(txAPIKeyIDs), pq.Array(txPoolKeyIDs), pq.Array(txCorrIDs),
		pq.Array(txCredits), pq.Array(txCosts), pq.Array(txModelCredits), pq.Array(txBalanceAfter),
		pq.Array(txMetrics), pq.Array(txLLMLogIDs), pq.Array(txTaskIDs),
		pq.Array(rebateIDs), pq.Array(rebateGenerals), pq.Array(rebateRewards), pq.Array(rebateEligibles),
		pq.Array(postPoolKeyIDs), pq.Array(postCredits), pq.Array(postCosts), pq.Array(postRebateDone),
		pq.Array(doneJobIDs),
		pq.Array(failIDs), pq.Array(failAttempts), pq.Array(failNextRuns), pq.Array(failErrors),
	)
	if err != nil {
		_ = tx.Rollback()
		return fallbackOrReleaseBatch(ctx, userID, jobs, err)
	}
	if err := tx.Commit(); err != nil {
		return fallbackOrReleaseBatch(ctx, userID, jobs, err)
	}

	if len(txChannelIDs) > 0 {
		for rk := range touchedRoutingKeys {
			billing.InvalidateModelCreditCache(userID, rk)
		}
	}
	return len(doneJobIDs) + len(failures), nil
}

func fallbackOrReleaseBatch(ctx context.Context, userID int64, jobs []model.BillingRefundJob, cause error) (int, error) {
	// If a multi-job batch hit a non-timeout write error (such as a row-specific
	// trigger or constraint), isolate the bad row by processing individually.
	if len(jobs) > 1 && ctx.Err() == nil && !errors.Is(cause, context.DeadlineExceeded) && !errors.Is(cause, context.Canceled) {
		total := 0
		var lastErr error
		for i := range jobs {
			n, err := processDurableRefundUserBatch(ctx, userID, jobs[i:i+1])
			total += n
			if err != nil {
				lastErr = err
			}
		}
		return total, lastErr
	}
	releaseDurableRefundBatchOnError(jobs, cause)
	return 0, cause
}

func applyDurableRefundFailures(ctx context.Context, failures []durableRefundFailure, nowStr string) error {
	if len(failures) == 0 {
		return nil
	}
	failIDs := make([]int64, 0, len(failures))
	failAttempts := make([]int64, 0, len(failures))
	failNextRuns := make([]string, 0, len(failures))
	failErrors := make([]string, 0, len(failures))
	for _, f := range failures {
		failIDs = append(failIDs, f.id)
		failAttempts = append(failAttempts, f.attempts)
		failNextRuns = append(failNextRuns, f.nextRunAt)
		failErrors = append(failErrors, f.lastError)
	}
	_, err := db.Engine.DB().ExecContext(ctx, `
UPDATE billing_refund_jobs j
SET status = 'pending_db',
    attempts = v.attempts,
    next_run_at = v.next_run_at::timestamp,
    last_error = v.last_error,
    updated_at = $1::timestamp
FROM unnest(
	$2::bigint[], $3::bigint[], $4::text[], $5::text[]
) AS v(id, attempts, next_run_at, last_error)
WHERE j.id = v.id AND j.status = 'running_db'`,
		nowStr, pq.Array(failIDs), pq.Array(failAttempts), pq.Array(failNextRuns), pq.Array(failErrors),
	)
	return err
}

func releaseDurableRefundBatchOnError(jobs []model.BillingRefundJob, cause error) {
	if len(jobs) == 0 {
		return
	}
	now := time.Now()
	nowStr := formatDBTimestamp(now)
	errText := fmt.Sprint(cause)
	failures := make([]durableRefundFailure, 0, len(jobs))
	for _, j := range jobs {
		attempts := j.Attempts + 1
		failures = append(failures, durableRefundFailure{
			id:        j.ID,
			attempts:  attempts,
			nextRunAt: formatDBTimestamp(now.Add(refundBackoff(attempts))),
			lastError: errText,
		})
	}
	retryCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := applyDurableRefundFailures(retryCtx, failures, nowStr); err != nil {
		log.Printf("[billing-refund] release failed durable batch count=%d err=%v", len(jobs), err)
	}
}
