WITH samples AS (
 SELECT model,status,greatest(0,trunc(extract(epoch FROM updated_at-created_at)*1000)::bigint) AS latency,
 CASE WHEN status='ok' AND jsonb_typeof(usage->'performance_ttft_ms')='number' THEN (usage->>'performance_ttft_ms')::float8 END AS ttft,
 CASE WHEN status='ok' AND jsonb_typeof(usage->'performance_tps')='number' THEN (usage->>'performance_tps')::float8 END AS tps
 FROM llm_logs WHERE created_at >= $1 AND model IN (/*models*/) AND status<>'pending'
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
 ) r ORDER BY t.model
