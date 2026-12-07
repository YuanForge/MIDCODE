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

	todayStart, _ := shanghaiDayRange(time.Now())
	var rows []struct {
		Today                bool
		Revenue, Cost, Count int64
	}
	err := db.Engine.Context(c.Request.Context()).SQL(`SELECT day=?::date AS today,
 SUM(credits) AS revenue, SUM(cost) AS cost, SUM(entries) AS count
 FROM dashboard_credit_daily GROUP BY 1`, todayStart.Format("2006-01-02")).Find(&rows)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询统计失败"})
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
	ctx := c.Request.Context()
	query := `SELECT to_char(day,'YYYY-MM-DD') AS day,SUM(credits) AS revenue,
 SUM(cost) AS cost,SUM(entries) AS calls FROM dashboard_credit_daily
 WHERE day >= ?::date AND day < ?::date GROUP BY day ORDER BY day`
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

	if err := db.Engine.Context(c.Request.Context()).SQL(`
SELECT u.id::text AS id, COALESCE(u.username, u.email::text, u.id::text) AS name,
       d.credits::float8 / 1000000 AS value
FROM dashboard_credit_daily d
JOIN users u ON u.id = d.user_id
WHERE d.day = ?::date AND d.credits > 0
ORDER BY d.credits DESC, u.id LIMIT 10`, todayStart.Format("2006-01-02")).Find(&topUsers); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用户消耗排行失败"})
		return
	}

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
