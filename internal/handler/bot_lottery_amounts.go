package handler

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"

	"github.com/lib/pq"
)

const creditsPerCent = 10000

// Reserve one cent per winner and draw up to twice the remaining mean.
// Shuffle the shares so the residual does not always go to the last QQ.
func splitLotteryCents(total int64, n int) ([]int64, error) {
	if n < 1 || n > 1000 || total < int64(n) || total > 10000000 {
		return nil, errors.New("invalid lottery pot")
	}
	shares := make([]int64, n)
	for i := 0; i < n-1; i++ {
		left := int64(n - i)
		bound := min(total-left+1, 2*total/left-1)
		x, err := rand.Int(rand.Reader, big.NewInt(bound))
		if err != nil {
			return nil, err
		}
		shares[i] = 1 + x.Int64()
		total -= shares[i]
	}
	shares[n-1] = total
	for i := n - 1; i > 0; i-- {
		x, err := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		if err != nil {
			return nil, err
		}
		j := int(x.Int64())
		shares[i], shares[j] = shares[j], shares[i]
	}
	return shares, nil
}

// The caller holds the lottery row lock. Persist the split in the draw
// transaction; neither status nor claim can regenerate it.
func lotteryAmounts(ctx context.Context, tx *sql.Tx, id int64, winners []string, pot int64, fresh bool) (map[string]int64, error) {
	if fresh {
		shares, err := splitLotteryCents(pot, len(winners))
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE bot_lottery_entries e SET award_cents=a.cents
            FROM unnest($2::text[],$3::bigint[]) a(qq,cents)
            WHERE e.lottery_id=$1 AND e.winner AND e.qq=a.qq AND e.award_cents IS NULL`,
			id, pq.Array(winners), pq.Array(shares))
		if err != nil {
			return nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT qq,award_cents FROM bot_lottery_entries WHERE lottery_id=$1 AND winner`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	amounts := make(map[string]int64, len(winners))
	var sum int64
	for rows.Next() {
		var qq string
		var cents int64
		if err := rows.Scan(&qq, &cents); err != nil {
			return nil, err
		}
		amounts[qq] = cents
		sum += cents
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if sum != pot || len(amounts) != len(winners) {
		return nil, errors.New("inconsistent lottery pot")
	}
	return amounts, nil
}
