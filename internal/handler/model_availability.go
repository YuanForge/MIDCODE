package handler

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"fanapi/internal/db"
	"fanapi/internal/service"
	"github.com/gin-gonic/gin"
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

func visibleModelNames(ctx *gin.Context) (map[string]struct{}, error) {
	var grouped []struct {
		GroupID      int64
		RoutingModel string
	}
	err := db.Engine.SQL(`SELECT gm.group_id, gm.routing_model FROM model_group_models gm
 JOIN model_groups g ON g.id=gm.group_id AND g.is_active=true
 JOIN channels c ON c.id=gm.channel_id AND c.is_active=true
 JOIN model_providers p ON p.id=c.model_provider_id AND p.is_active=true`).Find(&grouped)
	if err != nil {
		return nil, err
	}

	allowedGroups := map[int64]struct{}(nil)
	if apiKeyID := ctx.GetInt64("api_key_id"); apiKeyID > 0 {
		bindings, bindingErr := service.LoadAPIKeyModelGroupBindings(ctx.Request.Context(), apiKeyID)
		if bindingErr != nil {
			return nil, bindingErr
		}
		allowedGroups = make(map[int64]struct{}, len(bindings))
		for _, binding := range bindings {
			allowedGroups[binding.GroupID] = struct{}{}
		}
	}
	visible := make(map[string]struct{})
	for _, item := range grouped {
		if allowedGroups != nil {
			if _, ok := allowedGroups[item.GroupID]; !ok {
				continue
			}
		}
		if name := strings.TrimSpace(item.RoutingModel); name != "" {
			visible[name] = struct{}{}
		}
	}
	return visible, nil
}

// GetModelAvailability returns recent real-request health for visible models.
func GetModelAvailability(c *gin.Context) {
	visible, err := visibleModelNames(c)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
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
	body, err := availabilityCache.get(c.Request.Context(), string(key), func() ([]byte, error) {
		return loadModelAvailability(c.Request.Context(), names)
	})
	if err != nil {
		c.JSON(500, gin.H{"error": "模型统计暂时不可用"})
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

func loadModelAvailability(ctx context.Context, names []string) ([]byte, error) {
	args := []interface{}{time.Now().Add(-7 * 24 * time.Hour)}
	placeholders := make([]string, 0, len(names))
	for i, name := range names {
		placeholders = append(placeholders, "$"+strconv.Itoa(i+2))
		args = append(args, name)
	}
	// Return one summary per model. The lateral lookup uses the model/time index
	// and limits recent history independently of the seven-day percentiles.
	query := `WITH samples AS (
 SELECT model,status,greatest(0,trunc(extract(epoch FROM updated_at-created_at)*1000)::bigint) AS latency,
 CASE WHEN status='ok' AND jsonb_typeof(usage->'performance_ttft_ms')='number' THEN (usage->>'performance_ttft_ms')::float8 END AS ttft,
 CASE WHEN status='ok' AND jsonb_typeof(usage->'performance_tps')='number' THEN (usage->>'performance_tps')::float8 END AS tps
 FROM llm_logs WHERE created_at >= $1 AND model IN (` + strings.Join(placeholders, ",") + `) AND status<>'pending'
 ), totals AS (
 SELECT model,count(*) AS total,count(*) FILTER(WHERE status='ok') AS success,
 coalesce(percentile_disc(0.5) WITHIN GROUP(ORDER BY latency) FILTER(WHERE status='ok'),0) AS latency,
 percentile_cont(0.5) WITHIN GROUP(ORDER BY ttft) FILTER(WHERE ttft>=0) AS ttft,
 percentile_cont(0.5) WITHIN GROUP(ORDER BY tps) FILTER(WHERE tps>0) AS tps,
 count(*) FILTER(WHERE ttft>=0) AS nt,count(*) FILTER(WHERE tps>0) AS ns
 FROM samples GROUP BY model
 )
 SELECT t.*,r.recent FROM totals t CROSS JOIN LATERAL (
 SELECT json_agg(json_build_object('status',status,'latency_ms',greatest(0,trunc(extract(epoch FROM updated_at-created_at)*1000)::bigint),
 'created_at',created_at AT TIME ZONE 'UTC') ORDER BY created_at,id) AS recent FROM (
 SELECT id,status,created_at,updated_at FROM llm_logs WHERE model=t.model AND created_at >= $1 AND status<>'pending'
 ORDER BY created_at DESC,id DESC LIMIT 60) latest
 ) r ORDER BY t.model`
	rows, err := db.Engine.DB().QueryContext(ctx, query, args...)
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
