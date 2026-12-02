package handler

import (
	"context"
	"net/http"
	"time"

	"fanapi/internal/db"
	"github.com/gin-gonic/gin"
)

// Key spending follows the billing ledger, including refunds on the day they post.
func GetDailyKeySpend(c *gin.Context) {
	start, end, err := parseTokenStatsRange(c.Query("start_at"), c.Query("end_at"), time.Now())
	if err != nil || end.Sub(start) > 90*24*time.Hour {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择 90 天以内的有效范围"})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	loc := time.FixedZone("CST", 8*3600)
	const query = `WITH scoped AS MATERIALIZED (
 SELECT created_at::date AS day, api_key_id, corr_id, type, credits FROM billing_transactions
 WHERE user_id=$1 AND created_at >= $2 AND created_at < $3
 AND type IN (` + consumptionTransactionTypes + `,'refund')
 ), refund_keys AS (
 SELECT corr_id, MAX(api_key_id) AS id FROM billing_transactions
 WHERE user_id=$1 AND api_key_id>0 AND type IN (` + consumptionTransactionTypes + `)
 AND corr_id IN (SELECT corr_id FROM scoped WHERE type='refund' AND COALESCE(api_key_id,0)<=0 AND corr_id<>'')
 GROUP BY corr_id
 ), attributed AS (
 SELECT day, CASE WHEN api_key_id>0 THEN api_key_id ELSE r.id END AS key_id,
 CASE WHEN type='refund' THEN -credits ELSE credits END AS amount
 FROM scoped s LEFT JOIN refund_keys r ON s.type='refund' AND r.corr_id=s.corr_id
 )
 SELECT to_char(day,'YYYY-MM-DD'), key_id, COALESCE(k.name,''), SUM(amount)
 FROM attributed a LEFT JOIN api_keys k ON k.id=a.key_id AND k.user_id=$1
 WHERE key_id>0 GROUP BY day,key_id,k.name ORDER BY day DESC,SUM(amount) DESC,key_id`
	const wall = "2006-01-02 15:04:05.999999"
	rows, err := db.Engine.DB().QueryContext(ctx, query, c.MustGet("user_id").(int64), start.In(loc).Format(wall), end.In(loc).Format(wall))
	if err != nil {
		c.JSON(500, gin.H{"error": "每日费用暂时不可用"})
		return
	}
	defer rows.Close()
	type item struct {
		Day     string `json:"day"`
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Credits int64  `json:"credits"`
	}
	result := []item{}
	for rows.Next() {
		var v item
		if err := rows.Scan(&v.Day, &v.ID, &v.Name, &v.Credits); err != nil {
			c.JSON(500, gin.H{"error": "每日费用读取失败"})
			return
		}
		result = append(result, v)
	}
	if rows.Err() != nil {
		c.JSON(500, gin.H{"error": "每日费用读取失败"})
		return
	}
	c.JSON(200, gin.H{"items": result})
}
