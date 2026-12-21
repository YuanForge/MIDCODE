WITH samples AS (
 SELECT model,status,latency,ttft,tps
 FROM model_health_samples WHERE created_at >= $1 AND model IN (/*models*/)
 ), totals AS (
 SELECT model,count(*) AS total,count(*) FILTER(WHERE status='ok') AS success,
 coalesce(percentile_disc(0.5) WITHIN GROUP(ORDER BY latency) FILTER(WHERE status='ok'),0) AS latency,
 percentile_cont(0.5) WITHIN GROUP(ORDER BY ttft) FILTER(WHERE ttft>=0) AS ttft,
 percentile_cont(0.5) WITHIN GROUP(ORDER BY tps) FILTER(WHERE tps>0) AS tps,
 count(*) FILTER(WHERE ttft>=0) AS nt,count(*) FILTER(WHERE tps>0) AS ns
 FROM samples GROUP BY model
 )
 SELECT t.*,r.recent FROM totals t CROSS JOIN LATERAL (
 SELECT json_agg(json_build_object('status',status,'latency_ms',latency,
 'created_at',created_at AT TIME ZONE 'UTC') ORDER BY created_at,id) AS recent FROM (
 SELECT id,status,created_at,latency FROM model_health_samples WHERE model=t.model AND created_at >= $1
 ORDER BY created_at DESC,id DESC LIMIT 60) latest
 ) r ORDER BY t.model
