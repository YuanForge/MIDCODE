package handler

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"fanapi/internal/db"
	"github.com/gin-gonic/gin"
	"github.com/lib/pq"
)

type modelAvailabilityLog struct {
	Model     string
	Status    string
	CreatedAt time.Time
	UpdatedAt time.Time
	TTFTMS    *float64
	TPS       *float64
}

type modelAvailabilityRecent struct {
	Status    string    `json:"status"`
	LatencyMS int64     `json:"latency_ms"`
	CreatedAt time.Time `json:"created_at"`
}

type modelAvailabilitySummary struct {
	RoutingModel string                    `json:"routing_model"`
	Total        int64                     `json:"total"`
	Success      int64                     `json:"success"`
	Availability float64                   `json:"availability_percent"`
	P50LatencyMS int64                     `json:"p50_latency_ms"`
	TTFTMS       *float64                  `json:"ttft_ms"`
	TPS          *float64                  `json:"tps"`
	TTFTSamples  int                       `json:"ttft_samples"`
	TPSSamples   int                       `json:"tps_samples"`
	Recent       []modelAvailabilityRecent `json:"recent"`
}

func aggregateModelAvailability(logs []modelAvailabilityLog, visible map[string]struct{}) map[string]modelAvailabilitySummary {
	type aggregate struct {
		item          modelAvailabilitySummary
		latencies     []int64
		ttfts, speeds []float64
		recentLogs    []modelAvailabilityRecent
	}
	values := make(map[string]*aggregate)
	for _, log := range logs {
		name := strings.TrimSpace(log.Model)
		if _, ok := visible[name]; !ok || log.Status == "pending" {
			continue
		}
		value := values[name]
		if value == nil {
			value = &aggregate{item: modelAvailabilitySummary{RoutingModel: name, Recent: make([]modelAvailabilityRecent, 0, 60)}}
			values[name] = value
		}
		value.item.Total++
		latency := log.UpdatedAt.Sub(log.CreatedAt).Milliseconds()
		if latency < 0 {
			latency = 0
		}
		recent := modelAvailabilityRecent{Status: log.Status, LatencyMS: latency, CreatedAt: log.CreatedAt}
		value.recentLogs = append(value.recentLogs, recent)
		if log.Status == "ok" {
			value.item.Success++
			if log.TTFTMS != nil && *log.TTFTMS >= 0 && !math.IsNaN(*log.TTFTMS) && !math.IsInf(*log.TTFTMS, 0) {
				value.ttfts = append(value.ttfts, *log.TTFTMS)
			}
			if log.TPS != nil && *log.TPS > 0 && !math.IsNaN(*log.TPS) && !math.IsInf(*log.TPS, 0) {
				value.speeds = append(value.speeds, *log.TPS)
			}
			value.latencies = append(value.latencies, latency)
		}
	}

	result := make(map[string]modelAvailabilitySummary, len(values))
	for name, value := range values {
		sort.Slice(value.recentLogs, func(i, j int) bool { return value.recentLogs[i].CreatedAt.Before(value.recentLogs[j].CreatedAt) })
		if len(value.recentLogs) > 60 {
			value.recentLogs = value.recentLogs[len(value.recentLogs)-60:]
		}
		value.item.Recent = value.recentLogs
		if value.item.Total > 0 {
			value.item.Availability = float64(value.item.Success) * 100 / float64(value.item.Total)
		}
		if len(value.latencies) > 0 {
			sort.Slice(value.latencies, func(i, j int) bool { return value.latencies[i] < value.latencies[j] })
			value.item.P50LatencyMS = value.latencies[(len(value.latencies)-1)/2]
		}
		value.item.TTFTMS = performanceMedian(value.ttfts)
		value.item.TPS = performanceMedian(value.speeds)
		value.item.TTFTSamples = len(value.ttfts)
		value.item.TPSSamples = len(value.speeds)
		result[name] = value.item
	}
	return result
}

func visibleModelNames(ctx context.Context, apiKeyID int64) (map[string]struct{}, error) {
	// Apply key bindings before sharing cached results across identical model sets.
	const query = `SELECT DISTINCT gm.routing_model FROM model_group_models gm
 JOIN model_groups g ON g.id=gm.group_id AND g.is_active=true
 JOIN channels c ON c.id=gm.channel_id AND c.is_active=true
 JOIN model_providers p ON p.id=c.model_provider_id AND p.is_active=true
 WHERE $1::bigint = 0 OR EXISTS (
   SELECT 1 FROM api_key_model_groups a WHERE a.api_key_id=$1 AND a.group_id=gm.group_id
 )`
	rows, err := db.Engine.DB().QueryContext(ctx, query, apiKeyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	visible := make(map[string]struct{})
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if name = strings.TrimSpace(name); name != "" {
			visible[name] = struct{}{}
		}
	}
	return visible, rows.Err()
}

// GetModelAvailability returns recent real-request health for visible models.
func GetModelAvailability(c *gin.Context) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	visible, err := visibleModelNames(ctx, c.GetInt64("api_key_id"))
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "模型统计暂时不可用"})
		return
	}
	if requested, supplied := c.GetQuery("model"); supplied {
		requested = strings.TrimSpace(requested)
		if _, ok := visible[requested]; !ok {
			c.JSON(404, gin.H{"error": "模型不可用"})
			return
		}
		visible = map[string]struct{}{requested: {}}
	}
	if len(visible) == 0 {
		c.JSON(http.StatusOK, gin.H{"models": []modelAvailabilitySummary{}})
		return
	}
	names := make([]string, 0, len(visible))
	for name := range visible {
		names = append(names, name)
	}
	sort.Strings(names)
	key, _ := json.Marshal(names)
	body, err := availabilityCache.get(ctx, string(key), func() ([]byte, error) {
		return loadModelAvailability(ctx, names)
	})
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "模型统计暂时不可用"})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

// scripts/refresh_model_health.py publishes a complete snapshot in one transaction.
// Allow several 3-minute refresh cycles of overlap. Never aggregate logs on a read,
// including on cold starts, a delayed refresh or a missing snapshot table.
func loadModelAvailability(ctx context.Context, names []string) ([]byte, error) {
	const query = `SELECT model,total,success,latency,ttft,tps,nt,ns,recent FROM model_health_snapshot
 WHERE computed_at >= now() - interval '15 minutes' AND model = ANY($1::text[]) AND total > 0 ORDER BY model`
	rows, err := db.Engine.DB().QueryContext(ctx, query, pq.Array(names))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make([]modelAvailabilitySummary, 0, len(names))
	for rows.Next() {
		var item modelAvailabilitySummary
		var recent []byte
		if err := rows.Scan(&item.RoutingModel, &item.Total, &item.Success, &item.P50LatencyMS, &item.TTFTMS, &item.TPS, &item.TTFTSamples, &item.TPSSamples, &recent); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(recent, &item.Recent); err != nil {
			return nil, err
		}
		item.Availability = float64(item.Success) * 100 / float64(item.Total)
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(gin.H{"models": result})
}

func performanceMedian(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sort.Float64s(values)
	m := values[len(values)/2]
	if len(values)%2 == 0 {
		m = (m + values[len(values)/2-1]) / 2
	}
	return &m
}
