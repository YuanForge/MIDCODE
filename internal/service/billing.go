package service

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"
	"xorm.io/xorm"

	"fanapi/internal/billing"
	"fanapi/internal/cache"
	"fanapi/internal/db"
	"fanapi/internal/model"
)

var ErrKeyCreditLimit = errors.New("API 密钥累计积分限额不足")

var ErrDuplicateBillingTransaction = errors.New("duplicate billing transaction")

const (
	billingRefundJobRunningTimeout = 2 * time.Minute
	billingPostJobRunningTimeout   = 10 * time.Minute
)

// Include old refunds that predate explicit key attribution.
func checkKeySpend(sess *xorm.Session, userID, keyID, limit, amount int64) error {
	var allowed bool
	_, err := sess.SQL(`SELECT greatest(0, coalesce(sum(amount),0)) + ? <= ?
FROM (
 SELECT CASE WHEN type='refund' THEN -credits::numeric ELSE credits END AS amount
 FROM billing_transactions WHERE user_id=? AND api_key_id=? AND api_key_id>0 AND type IN ('hold','charge','settle','refund')
 UNION ALL
 SELECT -b.credits::numeric FROM billing_transactions b
 WHERE b.user_id=? AND b.type='refund' AND (b.api_key_id IS NULL OR b.api_key_id<=0) AND b.corr_id<>''
 AND ?=(SELECT max(t.api_key_id) FROM billing_transactions t WHERE t.user_id=b.user_id AND t.corr_id<>'' AND t.corr_id=b.corr_id AND t.type IN ('hold','charge','settle'))
) amounts`, amount, limit, userID, keyID, userID, keyID).Get(&allowed)
	if err != nil {
		return err
	}
	if !allowed {
		return ErrKeyCreditLimit
	}
	return nil
}

// WriteTx 写入一条计费流水，并在需要时同步余额。
// poolKeyID 为本次请求使用的号池 Key ID（0 表示未使用号池）。
// cost 为支付给上游的进价成本（若暂不记录可传 0）。
// modelCreditCharged 为本次从专属模型积分中扣除的数量（0 表示全部来自通用余额）。
// DB 仅更新通用余额（users.balance），模型积分存储在 user_model_credits 表中。
//
// 余额策略：
//   - "hold"/"settle"/"charge"/"refund"：调用方必须先成功操作 Redis 授权额度；
//     WriteTx 在同一 DB 事务中写流水并同步扣减/返还 billing_quota_leases.remaining_credits。
//   - "recharge"/"adjust"：先在 DB 原子更新 users.balance，再增量同步余额缓存。
func WriteTx(ctx context.Context, userID, channelID, apiKeyID, poolKeyID int64, corrID, txType string, credits, cost, modelCreditCharged int64, metrics model.JSON) error {
	if txType == "refund" && metrics["refund_mode"] == durableRefundMode {
		return writeDurableRefund(ctx, userID, channelID, apiKeyID, poolKeyID, corrID, credits, cost, modelCreditCharged, metrics)
	}
	if metrics == nil {
		metrics = model.JSON{}
	}
	taskID := metricInt64(metrics, "task_id")
	llmLogID := metricInt64(metrics, "llm_log_id")
	skipRedisSync := metricBool(metrics, "skip_redis_sync")
	refundRetryJob := txType == "refund" && metricBool(metrics, "refund_retry_job")
	refundDedupeKey := ""
	if txType == "refund" {
		refundDedupeKey = ensureRefundDedupeKey(userID, corrID, credits, cost, modelCreditCharged, metrics)
	}
	consumptionDedupeKey := ""
	if isDedupeProtectedTx(txType) || hasExplicitRechargeDedupeKey(txType, metrics) {
		consumptionDedupeKey = ensureBillingDedupeKey(userID, corrID, txType, credits, cost, modelCreditCharged, taskID, llmLogID, metrics)
	}
	tx := &model.BillingTransaction{
		UserID:             userID,
		ChannelID:          channelID,
		APIKeyID:           apiKeyID,
		PoolKeyID:          poolKeyID,
		CorrID:             corrID,
		Type:               txType,
		Credits:            credits,
		ModelCreditCharged: modelCreditCharged,
		Cost:               cost,
		Metrics:            metrics,
		LLMLogID:           llmLogID,
		TaskID:             taskID,
	}

	// DB 仅反映通用余额变化；专属模型积分变化记录在 user_model_credits 表。
	generalCredits := credits - modelCreditCharged
	if generalCredits < 0 {
		generalCredits = 0
	}

	var delta int64
	redisPreApplied := false
	switch txType {
	case "charge", "settle", "hold":
		delta = -generalCredits
		redisPreApplied = true
	case "refund", "recharge":
		delta = generalCredits
		redisPreApplied = txType == "refund"
	case "adjust":
		delta = credits
	}
	var balanceSyncJob *model.BalanceSyncJob

	compensateRedis := func(reason string) {
		if skipRedisSync || !redisPreApplied || delta == 0 {
			return
		}
		if err := billing.ApplyQuotaDelta(context.Background(), userID, -delta); err != nil {
			log.Printf("[billing] quota compensation failed user=%d type=%s corr_id=%s delta=%d reason=%s err=%v",
				userID, txType, corrID, -delta, reason, err)
		}
	}
	handlePreAppliedFailure := func(reason string, cause error) error {
		if txType == "refund" && redisPreApplied && !refundRetryJob && !skipRedisSync && credits > 0 {
			if err := enqueueRefundJob(context.Background(), userID, channelID, apiKeyID, poolKeyID, corrID, credits, cost, modelCreditCharged, metrics, refundDedupeKey, cause); err == nil {
				log.Printf("[billing] refund tx deferred user=%d corr_id=%s credits=%d reason=%s err=%v",
					userID, corrID, credits, reason, cause)
				if n, processErr := ProcessBillingRefundJobs(context.Background(), 10); processErr != nil {
					log.Printf("[billing] immediate refund job retry failed after %d jobs user=%d corr_id=%s err=%v",
						n, userID, corrID, processErr)
				}
				return nil
			} else {
				log.Printf("[billing] enqueue refund job failed user=%d corr_id=%s credits=%d reason=%s err=%v queue_err=%v",
					userID, corrID, credits, reason, cause, err)
			}
		}
		compensateRedis(reason)
		return cause
	}

	// 将余额更新与流水插入包在同一事务，避免余额已改但流水缺失
	sess := db.Engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return handlePreAppliedFailure("begin", err)
	}
	if !redisPreApplied && !skipRedisSync && delta != 0 {
		if _, err := sess.Exec("SELECT pg_advisory_xact_lock($1, $2)", int64(20260617), userID); err != nil {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			return err
		}
	}

	if redisPreApplied {
		if txType == "refund" && refundDedupeKey != "" {
			if exists, err := refundTxExists(sess, refundDedupeKey); err != nil {
				if rbErr := sess.Rollback(); rbErr != nil {
					log.Printf("[billing] rollback failed: %v", rbErr)
				}
				return handlePreAppliedFailure("dedupe_lookup", err)
			} else if exists {
				if rbErr := sess.Rollback(); rbErr != nil {
					log.Printf("[billing] rollback failed: %v", rbErr)
				}
				compensateRedis("duplicate_refund_tx")
				billing.InvalidateBalanceCache(context.Background(), userID)
				return nil
			}
		}
		if consumptionDedupeKey != "" {
			if exists, err := billingTxExistsByDedupeKey(sess, consumptionDedupeKey); err != nil {
				if rbErr := sess.Rollback(); rbErr != nil {
					log.Printf("[billing] rollback failed: %v", rbErr)
				}
				return handlePreAppliedFailure("dedupe_lookup", err)
			} else if exists {
				if rbErr := sess.Rollback(); rbErr != nil {
					log.Printf("[billing] rollback failed: %v", rbErr)
				}
				compensateRedis("duplicate_consumption_tx")
				billing.InvalidateBalanceCache(context.Background(), userID)
				return fmt.Errorf("%w: %s", ErrDuplicateBillingTransaction, consumptionDedupeKey)
			}
		}
		if apiKeyID > 0 && credits > 0 && txType != "refund" {
			var limit int64
			found, err := sess.SQL("SELECT credit_limit FROM api_keys WHERE id=? AND credit_limit>0 FOR UPDATE", apiKeyID).Get(&limit)
			if err == nil && found {
				err = checkKeySpend(sess, userID, apiKeyID, limit, credits)
			}
			if err != nil {
				_ = sess.Rollback()
				return handlePreAppliedFailure("key_limit", err)
			}
		}
		if err := billing.ApplyQuotaLeaseTx(sess, userID, txType, generalCredits); err != nil {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			if errors.Is(err, billing.ErrQuotaLeaseInsufficient) {
				// Adding the rejected pre-charge back would perpetuate the corrupt bucket.
				// The next request rebuilds from authoritative DB leases before reserving.
				billing.InvalidateQuotaCache(context.Background(), userID)
				return err
			}
			return handlePreAppliedFailure("quota_lease_update", err)
		}
		if bal, err := billing.SpendableBalanceTx(sess, userID); err == nil {
			tx.BalanceAfter = bal
		}
	} else if delta != 0 {
		rows, err := sess.QueryString(
			"UPDATE users SET balance = balance + $1 WHERE id = $2 AND balance + $1 >= 0 RETURNING balance",
			delta, userID,
		)
		if err != nil {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			compensateRedis("update_error")
			return err
		}
		if len(rows) == 0 {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			compensateRedis("update_no_rows")
			return fmt.Errorf("用户余额不足或用户不存在")
		}
		if bal, err := billing.SpendableBalanceTx(sess, userID); err == nil {
			tx.BalanceAfter = bal
		} else if balStr, ok := rows[0]["balance"]; ok {
			tx.BalanceAfter, _ = strconv.ParseInt(balStr, 10, 64)
		}
	}

	if _, err := sess.Insert(tx); err != nil {
		if rbErr := sess.Rollback(); rbErr != nil {
			log.Printf("[billing] rollback failed: %v", rbErr)
		}
		if txType == "refund" && refundDedupeKey != "" && isUniqueViolation(err) {
			compensateRedis("duplicate_refund_tx")
			billing.InvalidateBalanceCache(context.Background(), userID)
			return nil
		}
		if consumptionDedupeKey != "" && isUniqueViolation(err) {
			compensateRedis("duplicate_consumption_tx")
			billing.InvalidateBalanceCache(context.Background(), userID)
			return fmt.Errorf("%w: %s", ErrDuplicateBillingTransaction, consumptionDedupeKey)
		}
		return handlePreAppliedFailure("insert_tx", err)
	}

	if txType == "recharge" {
		if _, _, err := refreshUserVIPGroupTx(sess, userID); err != nil {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			return err
		}
	}

	if !skipRedisSync && !redisPreApplied && delta != 0 {
		balanceSyncJob = &model.BalanceSyncJob{
			UserID: userID,
			Delta:  delta,
			Reason: txType,
			CorrID: corrID,
			Status: "pending",
		}
		if _, err := sess.Insert(balanceSyncJob); err != nil {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			return err
		}
	}

	if err := trackInviteFundsTx(sess, tx); err != nil {
		_ = sess.Rollback()
		return handlePreAppliedFailure("invite_funds", err)
	}
	// Invite rewards are settled separately after the request finishes. These
	// existing jobs continue to handle vendor earnings without paying holds.
	legacyRebateCredits := int64(0)
	if txType == "refund" {
		tracked, err := sess.Where("user_id = ? AND corr_id = ?", userID, corrID).Exist(new(model.InviteRebate))
		if err != nil {
			_ = sess.Rollback()
			return handlePreAppliedFailure("invite_refund_lookup", err)
		}
		if !tracked {
			legacyRebateCredits = credits
		}
	}
	if postJob := postBillingJobForTx(userID, poolKeyID, txType, legacyRebateCredits, cost); postJob != nil {
		postJob.RebateDone = legacyRebateCredits == 0
		if _, err := sess.Insert(postJob); err != nil {
			if rbErr := sess.Rollback(); rbErr != nil {
				log.Printf("[billing] rollback failed: %v", rbErr)
			}
			return handlePreAppliedFailure("insert_post_billing_job", err)
		}
	}

	if err := sess.Commit(); err != nil {
		return handlePreAppliedFailure("commit", err)
	}

	billing.InvalidateBalanceCache(context.Background(), userID)

	// 未预先操作 Redis 的 DB 余额变更（如充值、手动调账）在事务成功后用增量同步到 Redis 缓存。
	if !skipRedisSync && !redisPreApplied && delta != 0 {
		if balanceSyncJob == nil {
			log.Printf("[billing] missing balance sync job user=%d type=%s corr_id=%s delta=%d",
				userID, txType, corrID, delta)
			return nil
		}
		if err := billing.ApplyBalanceSyncJob(context.Background(), *balanceSyncJob); err != nil {
			log.Printf("[billing] apply db delta to redis failed user=%d type=%s corr_id=%s delta=%d err=%v",
				userID, txType, corrID, delta, err)
		} else if _, err := db.Engine.ID(balanceSyncJob.ID).Cols("status").Update(&model.BalanceSyncJob{Status: "done"}); err != nil {
			log.Printf("[billing] mark db->redis balance sync done failed user=%d type=%s corr_id=%s job_id=%d err=%v",
				userID, txType, corrID, balanceSyncJob.ID, err)
		}
	}

	// Durable post-billing jobs are drained by the periodic worker. Starting a
	// global scan for every transaction creates unbounded concurrent DB work.
	return nil
}

// applyPostBillingHooks 在消费发生后异步处理：
//  1. 邀请返佣：若用户有邀请人，按比例将 credits 加入邀请人的冻结余额
//  2. 号商收益：若本次请求使用了号商的 Key，按比例计入号商可提现余额
//
// credits/cost 可为负值（refund 场景），表示回扣已发放的返佣/收益，不会使余额低于 0。
func metricInt64(metrics model.JSON, key string) int64 {
	if metrics == nil {
		return 0
	}
	switch v := metrics[key].(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case int32:
		return int64(v)
	case float64:
		return int64(v)
	case float32:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	case string:
		n, _ := strconv.ParseInt(v, 10, 64)
		return n
	default:
		return 0
	}
}

func metricBool(metrics model.JSON, key string) bool {
	if metrics == nil {
		return false
	}
	switch v := metrics[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	default:
		return false
	}
}

func postBillingJobForTx(userID, poolKeyID int64, txType string, credits, cost int64) *model.BillingPostBillingJob {
	switch txType {
	case "charge", "settle", "hold":
	case "refund":
		credits = -credits
		cost = -cost
	default:
		return nil
	}
	if credits == 0 && (poolKeyID <= 0 || cost == 0) {
		return nil
	}
	return &model.BillingPostBillingJob{
		UserID:    userID,
		PoolKeyID: poolKeyID,
		Credits:   credits,
		Cost:      cost,
		Status:    "pending",
		NextRunAt: time.Now(),
	}
}

func isPostBillingTx(txType string) bool {
	switch txType {
	case "charge", "settle", "hold", "refund":
		return true
	default:
		return false
	}
}

func applyPostBillingHooks(userID, poolKeyID, credits, cost int64) {
	ctx := context.Background()

	// ── 邀请返佣 ─────────────────────────────────────────────────────────
	if credits != 0 {
		var inviterID int64
		var rebateRatio *float64
		rows, err := db.Engine.QueryString(
			"SELECT inviter_id, rebate_ratio FROM users WHERE id = $1", userID,
		)
		if err == nil && len(rows) > 0 {
			if s := rows[0]["inviter_id"]; s != "" {
				inviterID, _ = strconv.ParseInt(s, 10, 64)
			}
			if s := rows[0]["rebate_ratio"]; s != "" {
				var r float64
				if _, err2 := fmt.Sscanf(s, "%f", &r); err2 == nil {
					rebateRatio = &r
				}
			}
		}

		if inviterID > 0 {
			ratio := getRebateRatio(ctx, rebateRatio)
			if ratio > 0 {
				rebateCredits := int64(float64(credits) * ratio)
				if rebateCredits != 0 {
					var sql string
					if rebateCredits > 0 {
						sql = "UPDATE users SET frozen_balance = frozen_balance + $1 WHERE id = $2"
					} else {
						// 回扣：floor 0，不允许透支冻结余额
						sql = "UPDATE users SET frozen_balance = GREATEST(0, frozen_balance + $1) WHERE id = $2"
					}
					if _, err := db.Engine.Exec(sql, rebateCredits, inviterID); err != nil {
						log.Printf("[billing] apply inviter rebate failed user=%d inviter=%d err=%v", userID, inviterID, err)
					}
				}
			}
		}
	}

	// ── 号商收益 ──────────────────────────────────────────────────────────
	if poolKeyID > 0 && cost != 0 {
		rows, err := db.Engine.QueryString(
			"SELECT vendor_id FROM pool_keys WHERE id = $1", poolKeyID,
		)
		if err == nil && len(rows) > 0 {
			vendorIDStr := rows[0]["vendor_id"]
			if vendorIDStr != "" {
				vendorID, _ := strconv.ParseInt(vendorIDStr, 10, 64)
				if vendorID > 0 {
					commission := getVendorCommission(ctx, vendorID)
					// 号商到手 = cost * (1 - commission)；负值时回扣
					vendorEarns := int64(float64(cost) * (1 - commission))
					if vendorEarns != 0 {
						var sql string
						if vendorEarns > 0 {
							sql = "UPDATE vendors SET balance = balance + $1 WHERE id = $2"
						} else {
							// 回扣：floor 0
							sql = "UPDATE vendors SET balance = GREATEST(0, balance + $1) WHERE id = $2"
						}
						if _, err2 := db.Engine.Exec(sql, vendorEarns, vendorID); err2 != nil {
							log.Printf("[billing] apply vendor earning failed vendor=%d err=%v", vendorID, err2)
						}
					}
				}
			}
		}
	}
}

// getRebateRatio 返回有效的返佣比例：优先使用用户个人设置，否则读取系统默认值。
func getRebateRatio(_ context.Context, userRatio *float64) float64 {
	if userRatio != nil {
		return *userRatio
	}
	s := &model.SystemSetting{}
	if found, _ := db.Engine.Where("key = ?", "default_rebate_ratio").Get(s); found && s.Value != "" {
		var r float64
		if _, err := fmt.Sscanf(s.Value, "%f", &r); err == nil {
			return r
		}
	}
	return 0
}

// getVendorCommission 返回有效的平台手续费比例：优先使用号商个人设置，否则读取系统默认值。
func getVendorCommission(_ context.Context, vendorID int64) float64 {
	rows, _ := db.Engine.QueryString("SELECT commission_ratio FROM vendors WHERE id = $1", vendorID)
	if len(rows) > 0 && rows[0]["commission_ratio"] != "" {
		var r float64
		if _, err := fmt.Sscanf(rows[0]["commission_ratio"], "%f", &r); err == nil {
			return r
		}
	}
	s := &model.SystemSetting{}
	if found, _ := db.Engine.Where("key = ?", "default_vendor_commission").Get(s); found && s.Value != "" {
		var r float64
		if _, err := fmt.Sscanf(s.Value, "%f", &r); err == nil {
			return r
		}
	}
	return 0
}

// GetBalance 从 DB 返回用户的当前余额。
func GetBalance(ctx context.Context, userID int64) (int64, error) {
	if balance, err := billing.GetBalance(ctx, userID); err == nil {
		return balance, nil
	}
	return GetDBBalance(ctx, userID)
}

// GetDBBalance 从 PostgreSQL 返回用户的当前余额快照。
func GetDBBalance(ctx context.Context, userID int64) (int64, error) {
	user := &model.User{}
	found, err := db.Engine.Where("id = ?", userID).Cols("balance").Get(user)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, fmt.Errorf("用户不存在")
	}
	return user.Balance, nil
}

// Recharge 为用户增加 credits（管理员操作）。
// 余额更新已在 WriteTx 内完成，请勿在此处重复更新 DB。
func Recharge(ctx context.Context, userID, adminID, credits int64) error {
	return WriteTx(ctx, userID, 0, 0, 0, "", "recharge", credits, 0, 0, nil)
}

// SettlePaymentOrderRecharge atomically marks a pending payment order as paid
// and credits the user's balance. It returns false when another callback has
// already settled the order.
func SettlePaymentOrderRecharge(ctx context.Context, order *model.PaymentOrder, tradeNo string, payFlat int, payChannel string, paidAt time.Time) (bool, error) {
	if order == nil || order.ID == 0 {
		return false, fmt.Errorf("payment order is required")
	}
	if order.UserID == 0 || order.Credits <= 0 {
		return false, fmt.Errorf("invalid payment order")
	}

	sess := db.Engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return false, err
	}
	if _, err := sess.Exec("SELECT pg_advisory_xact_lock($1, $2)", int64(20260705), order.UserID); err != nil {
		_ = sess.Rollback()
		return false, err
	}

	update := &model.PaymentOrder{
		Status:  "paid",
		TradeNo: tradeNo,
		PaidAt:  &paidAt,
	}
	cols := []string{"status", "trade_no", "paid_at"}
	if payFlat >= 0 {
		update.PayFlat = payFlat
		cols = append(cols, "pay_flat")
	}
	if payChannel != "" {
		update.PayChannel = payChannel
		cols = append(cols, "pay_channel")
	}
	affected, err := sess.ID(order.ID).Where("status = 'pending'").Cols(cols...).Update(update)
	if err != nil {
		_ = sess.Rollback()
		return false, err
	}
	if affected == 0 {
		_ = sess.Rollback()
		return false, nil
	}

	rows, err := sess.QueryString(
		"UPDATE users SET balance = balance + $1 WHERE id = $2 RETURNING balance",
		order.Credits, order.UserID,
	)
	if err != nil {
		_ = sess.Rollback()
		return false, err
	}
	if len(rows) == 0 {
		_ = sess.Rollback()
		return false, fmt.Errorf("用户不存在")
	}
	balanceAfter, _ := strconv.ParseInt(rows[0]["balance"], 10, 64)

	metrics := model.JSON{
		"payment_order_id": order.ID,
		"out_trade_no":     order.OutTradeNo,
		"trade_no":         tradeNo,
	}
	if payChannel != "" {
		metrics["pay_channel"] = payChannel
	}
	tx := &model.BillingTransaction{
		UserID:       order.UserID,
		CorrID:       order.OutTradeNo,
		Type:         "recharge",
		Credits:      order.Credits,
		BalanceAfter: balanceAfter,
		Metrics:      metrics,
	}
	if _, err := sess.Insert(tx); err != nil {
		_ = sess.Rollback()
		return false, err
	}
	if _, _, err := refreshUserVIPGroupTx(sess, order.UserID); err != nil {
		_ = sess.Rollback()
		return false, err
	}

	balanceSyncJob := &model.BalanceSyncJob{
		UserID: order.UserID,
		Delta:  order.Credits,
		Reason: "recharge",
		CorrID: order.OutTradeNo,
		Status: "pending",
	}
	if _, err := sess.Insert(balanceSyncJob); err != nil {
		_ = sess.Rollback()
		return false, err
	}
	if err := sess.Commit(); err != nil {
		return false, err
	}

	billing.InvalidateBalanceCache(context.Background(), order.UserID)
	if err := billing.ApplyBalanceSyncJob(ctx, *balanceSyncJob); err != nil {
		log.Printf("[billing] apply payment recharge to redis failed order_id=%d user=%d credits=%d err=%v",
			order.ID, order.UserID, order.Credits, err)
	} else if _, err := db.Engine.ID(balanceSyncJob.ID).Cols("status").Update(&model.BalanceSyncJob{Status: "done"}); err != nil {
		log.Printf("[billing] mark payment balance sync done failed order_id=%d job_id=%d err=%v",
			order.ID, balanceSyncJob.ID, err)
	}
	return true, nil
}

// GrantModelCredit 为用户赠送指定模型的专属积分（管理员操作）。
// modelName 为渠道的路由键（display_name 非空时为 display_name，否则为 model）。
func GrantModelCredit(ctx context.Context, userID int64, modelName string, credits int64) error {
	return billing.AddModelCredit(ctx, userID, modelName, credits)
}

// ListModelCredits 返回用户所有模型专属积分记录。
func ListModelCredits(ctx context.Context, userID int64) ([]model.UserModelCredit, error) {
	var records []model.UserModelCredit
	err := db.Engine.Where("user_id = ? AND credits > 0", userID).
		OrderBy("model_name").Find(&records)
	return records, err
}

// ListTransactions 返回用户的分页计费历史。corrID/taskID 非空时分别按对应字段过滤。
func ListTransactions(ctx context.Context, userID int64, page, pageSize int, corrID, taskID string, apiKeyID int64) ([]model.BillingTransaction, error) {
	var txs []model.BillingTransaction
	sess := db.Engine.Where("user_id = ?", userID)
	if corrID != "" {
		sess.And("corr_id = ?", corrID)
	}
	if taskID != "" {
		if id, err := strconv.ParseInt(taskID, 10, 64); err == nil {
			sess.And("task_id = ?", id)
		} else {
			sess.And("1 = 0")
		}
	}
	if apiKeyID > 0 {
		sess.And("api_key_id = ?", apiKeyID)
	}
	err := sess.Desc("created_at").
		Limit(pageSize, (page-1)*pageSize).
		Find(&txs)
	return txs, err
}

// CountTransactions 返回用户的计费记录总数。corrID/taskID 非空时分别按对应字段过滤。
func CountTransactions(ctx context.Context, userID int64, corrID, taskID string, apiKeyID int64) (int64, error) {
	sess := db.Engine.Where("user_id = ?", userID)
	if corrID != "" {
		sess.And("corr_id = ?", corrID)
	}
	if taskID != "" {
		if id, err := strconv.ParseInt(taskID, 10, 64); err == nil {
			sess.And("task_id = ?", id)
		} else {
			sess.And("1 = 0")
		}
	}
	if apiKeyID > 0 {
		sess.And("api_key_id = ?", apiKeyID)
	}
	count, err := sess.Count(&model.BillingTransaction{})
	return count, err
}

func isDedupeProtectedTx(txType string) bool {
	switch txType {
	case "charge", "hold", "settle":
		return true
	default:
		return false
	}
}

func hasExplicitRechargeDedupeKey(txType string, metrics model.JSON) bool {
	if txType != "recharge" || metrics == nil {
		return false
	}
	key, _ := metrics["billing_dedupe_key"].(string)
	return strings.TrimSpace(key) != ""
}

func ensureBillingDedupeKey(userID int64, corrID, txType string, credits, cost, modelCreditCharged, taskID, llmLogID int64, metrics model.JSON) string {
	if metrics == nil {
		metrics = model.JSON{}
	}
	if key, _ := metrics["billing_dedupe_key"].(string); key != "" {
		return key
	}
	payload := map[string]interface{}{
		"user_id":    userID,
		"type":       txType,
		"corr_id":    corrID,
		"task_id":    taskID,
		"llm_log_id": llmLogID,
	}
	if corrID == "" && taskID == 0 && llmLogID == 0 {
		clean := model.JSON{}
		for k, v := range metrics {
			switch k {
			case "billing_dedupe_key", "refund_dedupe_key", "refund_retry_job", "skip_redis_sync", "last_error":
				continue
			default:
				clean[k] = v
			}
		}
		payload["credits"] = credits
		payload["cost"] = cost
		payload["model_credit_charged"] = modelCreditCharged
		payload["metrics"] = clean
	}
	b, _ := json.Marshal(payload)
	sum := sha1.Sum(b)
	key := hex.EncodeToString(sum[:])
	metrics["billing_dedupe_key"] = key
	return key
}

func ensureRefundDedupeKey(userID int64, corrID string, credits, cost, modelCreditCharged int64, metrics model.JSON) string {
	if metrics == nil {
		metrics = model.JSON{}
	}
	if key, _ := metrics["refund_dedupe_key"].(string); key != "" {
		return key
	}
	clean := model.JSON{}
	for k, v := range metrics {
		switch k {
		case "billing_dedupe_key", "refund_dedupe_key", "refund_retry_job", "skip_redis_sync", "last_error":
			continue
		default:
			clean[k] = v
		}
	}
	payload := map[string]interface{}{
		"user_id":              userID,
		"corr_id":              corrID,
		"credits":              credits,
		"cost":                 cost,
		"model_credit_charged": modelCreditCharged,
		"metrics":              clean,
	}
	b, _ := json.Marshal(payload)
	sum := sha1.Sum(b)
	key := hex.EncodeToString(sum[:])
	metrics["refund_dedupe_key"] = key
	return key
}

func refundTxExists(sess interface {
	QueryString(...interface{}) ([]map[string]string, error)
}, dedupeKey string) (bool, error) {
	if dedupeKey == "" {
		return false, nil
	}
	rows, err := sess.QueryString(
		"SELECT id FROM billing_transactions WHERE type = 'refund' AND COALESCE(metrics->>'refund_dedupe_key', '') <> '' AND metrics->>'refund_dedupe_key' = $1 LIMIT 1",
		dedupeKey,
	)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

func billingTxExistsByDedupeKey(sess interface {
	QueryString(...interface{}) ([]map[string]string, error)
}, dedupeKey string) (bool, error) {
	if dedupeKey == "" {
		return false, nil
	}
	rows, err := sess.QueryString(
		"SELECT id FROM billing_transactions WHERE type IN ('charge','hold','settle','recharge') AND COALESCE(metrics->>'billing_dedupe_key', '') <> '' AND metrics->>'billing_dedupe_key' = $1 LIMIT 1",
		dedupeKey,
	)
	if err != nil {
		return false, err
	}
	return len(rows) > 0, nil
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLSTATE 23505") ||
		strings.Contains(msg, "duplicate key value violates unique constraint")
}

func cloneMetrics(metrics model.JSON) model.JSON {
	out := model.JSON{}
	for k, v := range metrics {
		out[k] = v
	}
	return out
}

func enqueueRefundJob(ctx context.Context, userID, channelID, apiKeyID, poolKeyID int64, corrID string, credits, cost, modelCreditRefunded int64, metrics model.JSON, dedupeKey string, cause error) error {
	if credits <= 0 {
		return nil
	}
	if metrics == nil {
		metrics = model.JSON{}
	}
	if dedupeKey == "" {
		dedupeKey = ensureRefundDedupeKey(userID, corrID, credits, cost, modelCreditRefunded, metrics)
	}
	if dedupeKey != "" {
		var existing model.BillingRefundJob
		found, err := db.Engine.Context(ctx).
			Where("dedupe_key = ? AND dedupe_key != ''", dedupeKey).
			Get(&existing)
		if err != nil {
			return err
		}
		if found {
			if existing.Status == "done" || existing.Status == "pending" || existing.Status == "running" || existing.Status == "pending_db" || existing.Status == "running_db" {
				return nil
			}
			patch := &model.BillingRefundJob{
				Status:    refundPendingStatus(metrics),
				NextRunAt: time.Now(),
				LastError: fmt.Sprint(cause),
			}
			_, err = db.Engine.Context(ctx).
				ID(existing.ID).
				Cols("status", "next_run_at", "last_error", "updated_at").
				Update(patch)
			return err
		}
	}
	jobMetrics := cloneMetrics(metrics)
	jobMetrics["refund_retry_job"] = true
	jobMetrics["skip_redis_sync"] = true
	if dedupeKey != "" {
		jobMetrics["refund_dedupe_key"] = dedupeKey
	}
	if cause != nil {
		jobMetrics["deferred_error"] = cause.Error()
	}
	job := &model.BillingRefundJob{
		UserID:              userID,
		ChannelID:           channelID,
		APIKeyID:            apiKeyID,
		PoolKeyID:           poolKeyID,
		CorrID:              corrID,
		Credits:             credits,
		Cost:                cost,
		ModelCreditRefunded: modelCreditRefunded,
		Metrics:             jobMetrics,
		DedupeKey:           dedupeKey,
		Status:              refundPendingStatus(metrics),
		NextRunAt:           time.Now(),
		LastError:           fmt.Sprint(cause),
	}
	_, err := db.Engine.Context(ctx).Insert(job)
	if err != nil && dedupeKey != "" {
		var existing model.BillingRefundJob
		found, lookupErr := db.Engine.Context(ctx).
			Where("dedupe_key = ? AND dedupe_key != ''", dedupeKey).
			Get(&existing)
		if lookupErr != nil {
			return lookupErr
		}
		if found {
			return nil
		}
	}
	return err
}

// StartBillingPostBillingJobWorker retries post-billing money movements such as
// inviter rebates and vendor earnings.
func StartBillingPostBillingJobWorker(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		log.Println("[billing-post] post-billing worker started")
		processBillingPostBillingJobs(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				processBillingPostBillingJobs(ctx)
			}
		}
	}()
}

func processBillingPostBillingJobs(ctx context.Context) {
	if n, err := ProcessBillingPostBillingJobs(ctx, 100); err != nil {
		log.Printf("[billing-post] process post-billing jobs failed after %d jobs: %v", n, err)
	}
	// Reserve a slot longer than the bounded three-second settlement pass.
	ok, err := cache.ClaimJobInterval(ctx, "invite-rebates", 4*time.Second)
	if err != nil {
		log.Printf("[invite-rebate] schedule unavailable: %v", err)
		return
	}
	if ok {
		if err := ProcessInviteRebates(ctx, 100); err != nil {
			log.Printf("[invite-rebate] settlement failed: %v", err)
		}
	}
}

func ProcessBillingPostBillingJobs(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	if _, err := reclaimStaleBillingPostBillingJobs(ctx, time.Now().Add(-billingPostJobRunningTimeout)); err != nil {
		return 0, err
	}
	var jobs []model.BillingPostBillingJob
	if err := db.Engine.Context(ctx).
		Where("status = ? AND next_run_at <= ?", "pending", time.Now()).
		Asc("id").
		Limit(limit).
		Find(&jobs); err != nil {
		return 0, err
	}

	processed := 0
	for _, job := range jobs {
		claimed, err := claimBillingPostBillingJob(ctx, job.ID)
		if err != nil {
			return processed, err
		}
		if !claimed {
			continue
		}
		if err := processBillingPostBillingJob(ctx, job); err != nil {
			if releaseErr := releaseBillingPostBillingJob(ctx, job, err); releaseErr != nil {
				return processed, releaseErr
			}
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func reclaimStaleBillingPostBillingJobs(ctx context.Context, before time.Time) (int64, error) {
	return db.Engine.Context(ctx).
		Where("status = ? AND updated_at < ?", "running", before).
		Cols("status", "next_run_at", "last_error", "updated_at").
		Update(&model.BillingPostBillingJob{
			Status:    "pending",
			NextRunAt: time.Now(),
			LastError: "reclaimed stale running post-billing job",
			UpdatedAt: time.Now(),
		})
}

func claimBillingPostBillingJob(ctx context.Context, jobID int64) (bool, error) {
	affected, err := db.Engine.Context(ctx).
		Where("id = ? AND status = ?", jobID, "pending").
		Cols("status", "updated_at").
		Update(&model.BillingPostBillingJob{Status: "running", UpdatedAt: time.Now()})
	if err != nil {
		return false, err
	}
	return affected > 0, nil
}

func releaseBillingPostBillingJob(ctx context.Context, job model.BillingPostBillingJob, cause error) error {
	attempts := job.Attempts + 1
	backoff := time.Duration(attempts*attempts) * time.Second
	if backoff > 5*time.Minute {
		backoff = 5 * time.Minute
	}
	_, err := db.Engine.Context(ctx).
		ID(job.ID).
		Cols("status", "attempts", "next_run_at", "last_error", "updated_at").
		Update(&model.BillingPostBillingJob{
			Status:    "pending",
			Attempts:  attempts,
			NextRunAt: time.Now().Add(backoff),
			LastError: fmt.Sprint(cause),
			UpdatedAt: time.Now(),
		})
	return err
}

func processBillingPostBillingJob(ctx context.Context, job model.BillingPostBillingJob) error {
	if !job.RebateDone {
		if err := completeBillingPostRebate(ctx, job); err != nil {
			return err
		}
		job.RebateDone = true
	}
	if !job.VendorDone {
		if err := completeBillingPostVendor(ctx, job); err != nil {
			return err
		}
		job.VendorDone = true
	}
	_, err := db.Engine.Context(ctx).
		ID(job.ID).
		Cols("status", "attempts", "rebate_done", "vendor_done", "last_error", "updated_at").
		Update(&model.BillingPostBillingJob{
			Status:     "done",
			Attempts:   job.Attempts + 1,
			RebateDone: true,
			VendorDone: true,
			LastError:  "",
			UpdatedAt:  time.Now(),
		})
	return err
}

func completeBillingPostRebate(ctx context.Context, job model.BillingPostBillingJob) error {
	sess := db.Engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}
	defer sess.Rollback()
	var stored model.BillingPostBillingJob
	found, err := sess.SQL("SELECT * FROM billing_post_billing_jobs WHERE id = ? FOR UPDATE", job.ID).Get(&stored)
	if err != nil {
		return err
	}
	if !found || stored.RebateDone || stored.Status != "running" {
		return nil
	}
	job = stored
	if job.Credits != 0 {
		var inviterID int64
		var rebateRatio *float64
		rows, err := sess.QueryString("SELECT inviter_id, rebate_ratio FROM users WHERE id = $1", job.UserID)
		if err != nil {
			_ = sess.Rollback()
			return fmt.Errorf("load inviter rebate: %w", err)
		}
		if len(rows) > 0 {
			if s := rows[0]["inviter_id"]; s != "" {
				inviterID, _ = strconv.ParseInt(s, 10, 64)
			}
			if s := rows[0]["rebate_ratio"]; s != "" {
				var r float64
				if _, err := fmt.Sscanf(s, "%f", &r); err == nil {
					rebateRatio = &r
				}
			}
		}
		if inviterID > 0 {
			ratio := getRebateRatio(ctx, rebateRatio)
			rebateCredits := int64(float64(job.Credits) * ratio)
			if rebateCredits != 0 {
				if err := changeInviteRewardTx(sess, inviterID, rebateCredits); err != nil {
					_ = sess.Rollback()
					return fmt.Errorf("apply inviter rebate user=%d inviter=%d: %w", job.UserID, inviterID, err)
				}
			}
		}
	}
	if _, err := sess.ID(job.ID).Where("status = ?", "running").Cols("rebate_done", "updated_at").Update(&model.BillingPostBillingJob{RebateDone: true, UpdatedAt: time.Now()}); err != nil {
		_ = sess.Rollback()
		return err
	}
	return sess.Commit()
}

func completeBillingPostVendor(ctx context.Context, job model.BillingPostBillingJob) error {
	sess := db.Engine.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}
	if job.PoolKeyID > 0 && job.Cost != 0 {
		rows, err := sess.QueryString("SELECT vendor_id FROM pool_keys WHERE id = $1", job.PoolKeyID)
		if err != nil {
			_ = sess.Rollback()
			return fmt.Errorf("load vendor for pool key=%d: %w", job.PoolKeyID, err)
		}
		if len(rows) > 0 {
			if vendorIDStr := rows[0]["vendor_id"]; vendorIDStr != "" {
				vendorID, _ := strconv.ParseInt(vendorIDStr, 10, 64)
				if vendorID > 0 {
					commission := getVendorCommission(ctx, vendorID)
					vendorEarns := int64(float64(job.Cost) * (1 - commission))
					if vendorEarns != 0 {
						sqlStmt := "UPDATE vendors SET balance = balance + $1 WHERE id = $2"
						if vendorEarns < 0 {
							sqlStmt = "UPDATE vendors SET balance = GREATEST(0, balance + $1) WHERE id = $2"
						}
						if _, err := sess.Exec(sqlStmt, vendorEarns, vendorID); err != nil {
							_ = sess.Rollback()
							return fmt.Errorf("apply vendor earning vendor=%d: %w", vendorID, err)
						}
					}
				}
			}
		}
	}
	if _, err := sess.ID(job.ID).Where("status = ?", "running").Cols("vendor_done", "updated_at").Update(&model.BillingPostBillingJob{VendorDone: true, UpdatedAt: time.Now()}); err != nil {
		_ = sess.Rollback()
		return err
	}
	return sess.Commit()
}

// StartBillingRefundJobWorker retries deferred durable refunds in per-user
// batches and drains any legacy pre-applied refund jobs.
func StartBillingRefundJobWorker(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		log.Println("[billing-refund] refund retry worker started")
		drainBillingRefundJobs(ctx)
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				drainBillingRefundJobs(ctx)
			case <-refundWorkerWake:
				drainBillingRefundJobs(ctx)
			}
		}
	}()
}

func drainBillingRefundJobs(ctx context.Context) {
	const batchLimit = 100
	const maxConsecutivePasses = 30
	for pass := 0; pass < maxConsecutivePasses; pass++ {
		if ctx.Err() != nil {
			return
		}
		n, err := processBillingRefundJobsPass(ctx, batchLimit, pass == 0)
		if err != nil {
			log.Printf("[billing-refund] process refund jobs failed after %d jobs: %v", n, err)
			return
		}
		if n < batchLimit/4 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func ProcessBillingRefundJobs(ctx context.Context, limit int) (int, error) {
	return processBillingRefundJobsPass(ctx, limit, true)
}

func processBillingRefundJobsPass(ctx context.Context, limit int, reclaim bool) (int, error) {
	if limit <= 0 {
		limit = 100
	}
	if reclaim {
		if _, err := reclaimStaleBillingRefundJobs(ctx, time.Now().Add(-billingRefundJobRunningTimeout)); err != nil {
			return 0, err
		}
	}

	processed := 0
	var firstErr error

	// Claim pending_db jobs across users with SKIP LOCKED and settle each user's
	// batch in a single transaction (1 users UPDATE, 1 SyncRep commit).
	durableJobs, err := claimPendingDurableRefundJobs(ctx, time.Now(), limit)
	if err != nil {
		return 0, err
	}
	if len(durableJobs) > 0 {
		byUser := make(map[int64][]model.BillingRefundJob)
		userOrder := make([]int64, 0, len(durableJobs))
		for _, j := range durableJobs {
			if _, ok := byUser[j.UserID]; !ok {
				userOrder = append(userOrder, j.UserID)
			}
			byUser[j.UserID] = append(byUser[j.UserID], j)
		}
		for idx, uid := range userOrder {
			if ctx.Err() != nil {
				for _, remUID := range userOrder[idx:] {
					releaseDurableRefundBatchOnError(byUser[remUID], ctx.Err())
				}
				if firstErr == nil {
					firstErr = ctx.Err()
				}
				break
			}
			n, batchErr := processDurableRefundUserBatch(ctx, uid, byUser[uid])
			processed += n
			if batchErr != nil {
				log.Printf("[billing-refund] batch refund failed user=%d count=%d err=%v", uid, len(byUser[uid]), batchErr)
				if firstErr == nil {
					firstErr = batchErr
				}
			}
		}
	}

	remaining := limit - len(durableJobs)
	if remaining <= 0 || ctx.Err() != nil {
		return processed, firstErr
	}

	var legacyJobs []model.BillingRefundJob
	if err := db.Engine.Context(ctx).
		Where("status = ? AND next_run_at <= ?", "pending", time.Now()).
		Asc("id").
		Limit(remaining).
		Find(&legacyJobs); err != nil {
		if firstErr != nil {
			return processed, firstErr
		}
		return processed, err
	}

	for _, job := range legacyJobs {
		claimed, err := claimBillingRefundJob(ctx, job.ID)
		if err != nil {
			if firstErr != nil {
				return processed, firstErr
			}
			return processed, err
		}
		if !claimed {
			continue
		}
		if err := processBillingRefundJob(ctx, job); err != nil {
			if releaseErr := releaseBillingRefundJob(ctx, job.ID, err); releaseErr != nil {
				if firstErr != nil {
					return processed, firstErr
				}
				return processed, releaseErr
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		processed++
	}
	return processed, firstErr
}

func reclaimStaleBillingRefundJobs(ctx context.Context, before time.Time) (int64, error) {
	nowStr := formatDBTimestamp(time.Now())
	beforeStr := formatDBTimestamp(before)
	result, err := db.Engine.DB().ExecContext(ctx,
		`UPDATE billing_refund_jobs SET status=CASE WHEN status='running_db' THEN 'pending_db' ELSE 'pending' END, next_run_at=$1::timestamp, last_error='reclaimed stale running refund job', updated_at=$1::timestamp WHERE status IN ('running','running_db') AND updated_at < $2::timestamp`,
		nowStr, beforeStr,
	)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func claimBillingRefundJob(ctx context.Context, jobID int64) (bool, error) {
	result, err := db.Engine.Context(ctx).Exec(`UPDATE billing_refund_jobs SET status=CASE WHEN status='pending_db' THEN 'running_db' ELSE 'running' END, updated_at=$1 WHERE id=$2 AND status IN ('pending','pending_db')`, time.Now(), jobID)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func releaseBillingRefundJob(ctx context.Context, jobID int64, cause error) error {
	_, err := db.Engine.Context(ctx).Exec(`UPDATE billing_refund_jobs SET status=CASE WHEN status='running_db' THEN 'pending_db' ELSE 'pending' END, last_error=$1,updated_at=$2 WHERE id=$3 AND status IN ('running','running_db')`, fmt.Sprint(cause), time.Now(), jobID)
	return err
}

func processBillingRefundJob(ctx context.Context, job model.BillingRefundJob) error {
	if job.DedupeKey != "" {
		rows, err := db.Engine.Context(ctx).QueryString(
			"SELECT id FROM billing_transactions WHERE type = 'refund' AND COALESCE(metrics->>'refund_dedupe_key', '') <> '' AND metrics->>'refund_dedupe_key' = $1 LIMIT 1",
			job.DedupeKey,
		)
		if err != nil {
			return err
		}
		if len(rows) > 0 {
			_, err = db.Engine.Context(ctx).
				ID(job.ID).
				Cols("status", "attempts", "last_error", "updated_at").
				Update(&model.BillingRefundJob{
					Status:    "done",
					Attempts:  job.Attempts + 1,
					LastError: "",
				})
			return err
		}
	}

	metrics := cloneMetrics(job.Metrics)
	metrics["refund_retry_job"] = true
	metrics["skip_redis_sync"] = true
	if job.DedupeKey != "" {
		metrics["refund_dedupe_key"] = job.DedupeKey
	}
	err := WriteTx(ctx, job.UserID, job.ChannelID, job.APIKeyID, job.PoolKeyID, job.CorrID, "refund", job.Credits, job.Cost, job.ModelCreditRefunded, metrics)
	if err != nil {
		attempts := job.Attempts + 1
		backoff := time.Duration(attempts*attempts) * time.Second
		if backoff > 5*time.Minute {
			backoff = 5 * time.Minute
		}
		_, updateErr := db.Engine.Context(ctx).
			ID(job.ID).
			Cols("status", "attempts", "next_run_at", "last_error", "updated_at").
			Update(&model.BillingRefundJob{
				Status:    refundPendingStatus(job.Metrics),
				Attempts:  attempts,
				NextRunAt: time.Now().Add(backoff),
				LastError: err.Error(),
			})
		if updateErr != nil {
			return updateErr
		}
		return nil
	}
	_, err = db.Engine.Context(ctx).
		ID(job.ID).
		Cols("status", "attempts", "last_error", "updated_at").
		Update(&model.BillingRefundJob{
			Status:    "done",
			Attempts:  job.Attempts + 1,
			LastError: "",
		})
	return err
}
