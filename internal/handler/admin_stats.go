package handler

import (
	"fanapi/internal/db"
	"fanapi/internal/model"
	"github.com/gin-gonic/gin"
	"net/http"
	"time"
)

// GetAdminStats GET /admin/stats
func GetAdminStats(c *gin.Context) {
	totalChannels, _ := db.Engine.Count(new(model.Channel))
	activeChannels, _ := db.Engine.Where("is_active = true").Count(new(model.Channel))
	totalUsers, _ := db.Engine.Where("role = 'user'").Count(new(model.User))

	type sumRow struct {
		Revenue int64
		Cost    int64
		Count   int64
	}

	var todayRow, totalRow sumRow

	todayStart, todayEnd := shanghaiDayRange(time.Now())
	// revenue = charge(图片/视频/音频一次性扣费) + settle(LLM实际结算) - refund(退款)
	// cost    = 对应类型的上游成本（refund 抄销对应的预写成本）
	var ready bool
	_, _ = db.Engine.Context(c.Request.Context()).SQL("SELECT EXISTS(SELECT 1 FROM admin_billing_ready)").Get(&ready)
	if ready {
		var rows []struct {
			Today                bool
			Revenue, Cost, Count int64
		}
		err := db.Engine.Context(c.Request.Context()).SQL(`SELECT day=?::date AS today,
        sum(revenue) AS revenue,sum(cost) AS cost,sum(n) AS count FROM admin_billing_daily
        WHERE kind IN ('charge','settle','hold','refund') GROUP BY 1`, todayStart.Format("2006-01-02")).Find(&rows)
		if err != nil {
			c.JSON(500, gin.H{"error": "查询统计失败"})
			return
		}
		for _, r := range rows {
			totalRow.Revenue += r.Revenue
			totalRow.Cost += r.Cost
			totalRow.Count += r.Count
			if r.Today {
				todayRow = sumRow{Revenue: r.Revenue, Cost: r.Cost, Count: r.Count}
			}
		}
	} else {
		db.Engine.SQL(`SELECT
		COALESCE(SUM(CASE
			WHEN type IN ('charge','settle','hold') THEN credits
			WHEN type = 'refund' THEN -credits
			ELSE 0 END),0) AS revenue,
		COALESCE(SUM(CASE
			WHEN type IN ('charge','settle','hold') THEN cost
			WHEN type = 'refund' THEN -cost
			ELSE 0 END),0) AS cost,
		COUNT(*) AS count
	FROM billing_transactions
	WHERE type IN ('charge','settle','hold','refund') AND created_at >= ? AND created_at < ?`, todayStart, todayEnd).Get(&todayRow)

		db.Engine.SQL(`SELECT
		COALESCE(SUM(CASE
			WHEN type IN ('charge','settle','hold') THEN credits
			WHEN type = 'refund' THEN -credits
			ELSE 0 END),0) AS revenue,
		COALESCE(SUM(CASE
			WHEN type IN ('charge','settle','hold') THEN cost
			WHEN type = 'refund' THEN -cost
			ELSE 0 END),0) AS cost,
		COUNT(*) AS count
	FROM billing_transactions
	WHERE type IN ('charge','settle','hold','refund')`).Get(&totalRow)
	}

	c.JSON(http.StatusOK, gin.H{
		"channels":        totalChannels,
		"active_channels": activeChannels,
		"users":           totalUsers,
		"today": gin.H{
			"revenue": todayRow.Revenue,
			"cost":    todayRow.Cost,
			"profit":  todayRow.Revenue - todayRow.Cost,
			"count":   todayRow.Count,
		},
		"total": gin.H{
			"revenue": totalRow.Revenue,
			"cost":    totalRow.Cost,
			"profit":  totalRow.Revenue - totalRow.Cost,
			"count":   totalRow.Count,
		},
	})
}

// GET /admin/stats/trend?days=7|30&dim=revenue|cost|profit|calls
// 返回近 N 天每日的指定维度数据
func GetAdminStatsTrend(c *gin.Context) {
	days := 7
	if d := c.Query("days"); d == "30" {
		days = 30
	}
	dim := c.DefaultQuery("dim", "revenue") // revenue / cost / profit / calls

	type dayRow struct {
		Day     string `xorm:"day"`
		Revenue int64  `xorm:"revenue"`
		Cost    int64  `xorm:"cost"`
		Calls   int64  `xorm:"calls"`
	}

	var rows []dayRow
	todayStart, todayEnd := shanghaiDayRange(time.Now())
	trendStart := todayStart.AddDate(0, 0, -(days - 1))
	// created_at stores local wall time (timestamp without time zone), as in user statistics.
	query := `
SELECT
  to_char(created_at, 'YYYY-MM-DD') AS day,
  COALESCE(SUM(CASE WHEN type IN ('charge','settle','hold') THEN credits WHEN type='refund' THEN -credits ELSE 0 END),0) AS revenue,
  COALESCE(SUM(CASE WHEN type IN ('charge','settle','hold') THEN cost WHEN type='refund' THEN -cost ELSE 0 END),0) AS cost,
  COUNT(*) AS calls
FROM billing_transactions
WHERE type IN ('charge','settle','hold','refund')
  AND created_at >= ? AND created_at < ?
GROUP BY day
ORDER BY day ASC
`
	ctx := c.Request.Context()
	var ready bool
	_, _ = db.Engine.Context(ctx).SQL("SELECT EXISTS(SELECT 1 FROM admin_billing_ready)").Get(&ready)
	if ready {
		query = `SELECT to_char(day,'YYYY-MM-DD') AS day, sum(revenue) AS revenue,
                       sum(cost) AS cost, sum(n) AS calls
                FROM admin_billing_daily
                WHERE kind IN ('charge','settle','hold','refund') AND day >= ?::date AND day < ?::date
                GROUP BY admin_billing_daily.day ORDER BY admin_billing_daily.day`
	}
	if err := db.Engine.Context(ctx).SQL(query, trendStart.Format("2006-01-02"), todayEnd.Format("2006-01-02")).Find(&rows); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询趋势失败"})
		return
	}

	type point struct {
		Label string  `json:"label"`
		Value float64 `json:"value"`
	}

	// 补全缺失的天（让曲线连续）
	now := todayStart
	dayMap := map[string]dayRow{}
	for _, r := range rows {
		dayMap[r.Day] = r
	}
	result := make([]point, 0, days)
	for i := days - 1; i >= 0; i-- {
		t := now.AddDate(0, 0, -i)
		label := t.Format("01-02")
		key := t.Format("2006-01-02")
		r := dayMap[key]
		var val float64
		switch dim {
		case "cost":
			val = creditsToCNY(r.Cost)
		case "profit":
			val = creditsToCNY(r.Revenue - r.Cost)
		case "calls":
			val = float64(r.Calls)
		default: // revenue
			val = creditsToCNY(r.Revenue)
		}
		result = append(result, point{Label: label, Value: val})
	}
	c.JSON(http.StatusOK, gin.H{"points": result, "dim": dim, "days": days})
}

// GET /admin/stats/top — 今日 TOP10 消耗用户、TOP 模型、TOP 渠道
func GetAdminStatsTop(c *gin.Context) {
	todayStart, todayEnd := shanghaiDayRange(time.Now())

	type topRow struct {
		ID    string  `xorm:"id"`
		Name  string  `xorm:"name"`
		Value float64 `xorm:"value"`
	}

	var topUsers, topModels, topChannels []topRow

	db.Engine.SQL(`
SELECT u.id::text AS id, COALESCE(u.username, u.email::text, u.id::text) AS name,
       COALESCE(SUM(CASE
           WHEN bt.type IN ('charge','settle','hold') THEN bt.credits
           WHEN bt.type = 'refund' THEN -bt.credits
           ELSE 0 END),0)::float8 / 1000000 AS value
FROM billing_transactions bt
JOIN users u ON u.id = bt.user_id
WHERE bt.type IN ('charge','settle','hold','refund')
  AND bt.created_at >= ? AND bt.created_at < ?
GROUP BY u.id, u.username, u.email
HAVING COALESCE(SUM(CASE
           WHEN bt.type IN ('charge','settle','hold') THEN bt.credits
           WHEN bt.type = 'refund' THEN -bt.credits
           ELSE 0 END),0) > 0
ORDER BY value DESC LIMIT 10`, todayStart, todayEnd).Find(&topUsers)

	db.Engine.SQL(`
SELECT COALESCE(ll.model,'(unknown)') AS id, COALESCE(ll.model,'(unknown)') AS name,
       COUNT(*)::float8 AS value
FROM llm_logs ll
WHERE ll.created_at >= ? AND ll.created_at < ?
GROUP BY ll.model
ORDER BY value DESC LIMIT 10`, todayStart, todayEnd).Find(&topModels)

	db.Engine.SQL(`
SELECT c.id::text AS id, COALESCE(c.display_name, c.name, c.id::text) AS name,
       COALESCE(SUM(CASE
           WHEN bt.type IN ('charge','settle','hold') THEN bt.credits
           WHEN bt.type = 'refund' THEN -bt.credits
           ELSE 0 END),0)::float8 / 1000000 AS value
FROM billing_transactions bt
JOIN channels c ON c.id = bt.channel_id
WHERE bt.type IN ('charge','settle','hold','refund')
  AND bt.created_at >= ? AND bt.created_at < ?
GROUP BY c.id, c.display_name, c.name
HAVING COALESCE(SUM(CASE
           WHEN bt.type IN ('charge','settle','hold') THEN bt.credits
           WHEN bt.type = 'refund' THEN -bt.credits
           ELSE 0 END),0) > 0
ORDER BY value DESC LIMIT 10`, todayStart, todayEnd).Find(&topChannels)

	toList := func(rows []topRow) []gin.H {
		out := make([]gin.H, 0, len(rows))
		for _, r := range rows {
			out = append(out, gin.H{"id": r.ID, "name": r.Name, "value": r.Value})
		}
		return out
	}
	c.JSON(http.StatusOK, gin.H{
		"users":    toList(topUsers),
		"models":   toList(topModels),
		"channels": toList(topChannels),
	})
}
