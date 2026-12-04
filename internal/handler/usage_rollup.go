package handler

import (
	_ "embed"
	"strings"
)

//go:embed usage_rollup_read.sql
var usageReadTemplate string

var usageReportSQL = strings.Replace(usageReadTemplate, "RAW_QUERY",
	strings.Replace(usageStatsQuery, "FROM llm_logs ll LEFT JOIN",
		"FROM gaps g CROSS JOIN LATERAL (SELECT * FROM llm_logs WHERE user_id=$1 AND created_at>=g.lo AND created_at<g.hi OFFSET 0) ll LEFT JOIN", 1), 1)

var keyUsageReportSQL = buildKeyUsageReportSQL()

func buildKeyUsageReportSQL() string {
	// Only mark a day covered after its per-key snapshot is committed.
	query := strings.Replace(usageReportSQL, "AND NOT s.dirty", "AND s.keys_ready AND NOT s.dirty", 1)
	query = strings.Replace(query, "FROM llm_logs WHERE user_id=$1", "FROM llm_logs WHERE user_id=$1 AND api_key_id=$6", 1)
	fields := []string{"requests", "success", "failed", "credits", "input", "cache_read", "cache_write", "output"}
	for i, field := range fields {
		fields[i] = "(u.key_metrics -> ($6::bigint)::text ->> '" + field + "')::bigint AS " + field
	}
	query = strings.ReplaceAll(query, "SELECT u.*", "SELECT u.bucket,u.model,"+strings.Join(fields, ","))
	return strings.ReplaceAll(query, "ON u.user_id=$1", "ON u.user_id=$1 AND u.key_metrics ? ($6::bigint)::text")
}
