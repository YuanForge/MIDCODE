BEGIN;
WITH specs(model, low_rate, high_rate) AS (VALUES
 ('seedance-2.0-fast',112400,243200),
 ('seedance-2.0-mini',50100,108400))
INSERT INTO channels(name,display_name,model,type,model_provider,model_provider_id,key_pool_id,base_url,query_url,headers,
 billing_type,billing_config,request_script,response_script,query_script,is_active,icon_url,created_at,updated_at)
SELECT '图美视频 · '||s.model,s.model,s.model,c.type,c.model_provider,c.model_provider_id,c.key_pool_id,c.base_url,c.query_url,c.headers,
 c.billing_type,c.billing_config || jsonb_build_object('cost_per_second',s.low_rate,'price_per_second',round(s.low_rate*1.7),
 'resolution_tiers',jsonb_build_array(
 jsonb_build_object('max_pixels',1048576,'resolution','480p','multiplier',1),
 jsonb_build_object('max_pixels',4194304,'resolution','720p','multiplier',s.high_rate::numeric/s.low_rate))),
 c.request_script,c.response_script,c.query_script,true,c.icon_url,now(),now()
FROM specs s JOIN channels c ON c.model='seedance-2.5-flash-x' AND c.key_pool_id=142
WHERE NOT EXISTS (SELECT 1 FROM channels known WHERE known.model=s.model AND known.key_pool_id=142);

INSERT INTO model_group_models(group_id,routing_model,channel_id,created_at,updated_at)
SELECT g.id,c.model,c.id,now(),now() FROM model_groups g JOIN channels c ON c.model_provider_id=g.model_provider_id
WHERE g.code='seedance-video' AND c.model IN ('seedance-2.0-fast','seedance-2.0-mini') AND c.key_pool_id=142
AND NOT EXISTS (SELECT 1 FROM model_group_models m WHERE m.group_id=g.id AND m.channel_id=c.id);
COMMIT;
