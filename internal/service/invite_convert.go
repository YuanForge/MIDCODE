package service

import (
	"context"
	"errors"

	"fanapi/internal/billing"
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/google/uuid"
)

// ConvertInviteReward transfers frozen rewards into spendable credits. The
// balance, reward attribution, ledger and cache outbox commit together.
// A zero result means no frozen credits were available under the row lock.
func ConvertInviteReward(ctx context.Context, userID, requested int64) (int64, error) {
	sess := db.Engine.NewSession().Context(ctx)
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return 0, err
	}
	defer sess.Rollback()
	var user model.User
	found, err := sess.SQL("SELECT frozen_balance FROM users WHERE id=? FOR UPDATE", userID).Get(&user)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, errors.New("用户不存在")
	}
	amount := requested
	if amount <= 0 || amount > user.FrozenBalance {
		amount = user.FrozenBalance
	}
	if amount <= 0 {
		return 0, nil
	}
	res, err := sess.Exec("UPDATE users SET frozen_balance=frozen_balance-$1,balance=balance+$1,reward_balance=reward_balance+$1 WHERE id=$2 AND frozen_balance >= $1", amount, userID)
	if err != nil {
		return 0, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return 0, errors.New("冻结积分更新失败")
	}
	balance, err := billing.SpendableBalanceTx(sess, userID)
	if err != nil {
		return 0, err
	}
	corr := "invite:" + uuid.NewString()
	const kind = "invite_convert"
	if _, err = sess.Insert(&model.BillingTransaction{UserID: userID, Type: kind, Credits: amount, CorrID: corr, BalanceAfter: balance}); err != nil {
		return 0, err
	}
	if _, err = sess.Insert(&model.BalanceSyncJob{UserID: userID, Delta: amount, Reason: kind, CorrID: corr, Status: "pending"}); err != nil {
		return 0, err
	}
	if err = sess.Commit(); err != nil {
		return 0, err
	}
	return amount, nil
}
