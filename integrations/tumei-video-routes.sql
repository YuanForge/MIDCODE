BEGIN;
UPDATE channels SET is_active=true,updated_at=now() WHERE id=274 AND model='minimax-h3-hq' AND key_pool_id=141;
UPDATE model_groups SET is_active=true,updated_at=now() WHERE code='minimax-video' AND model_provider_id=(SELECT id FROM model_providers WHERE code='minimax') AND EXISTS(SELECT 1 FROM model_group_models WHERE group_id=model_groups.id AND channel_id=274);

UPDATE channels SET icon_url='https://www.minimax.io/favicon.ico',updated_at=now()
WHERE id=274 AND model='minimax-h3-hq' AND model_provider_id=(SELECT id FROM model_providers WHERE code='minimax');

UPDATE channels SET key_pool_id=142,is_active=true,updated_at=now()
WHERE (id,model) IN ((277,'seedance-2.5-flash-x'),(278,'seedance-2.5')) AND key_pool_id IN (141,142);
WITH specs(model,rates) AS (VALUES ('seedance-2.5-flash-x',ARRAY[359500,778000]),('seedance-2.5',ARRAY[547100,1183800,2930200]))
INSERT INTO channels(name,display_name,model,type,model_provider,model_provider_id,key_pool_id,base_url,query_url,headers,billing_type,billing_config,request_script,response_script,query_script,is_active,created_at,updated_at)
SELECT '图美视频 · '||s.model,s.model,s.model,'video',p.name,p.id,142,h.base_url,h.query_url,h.headers,'video',
jsonb_build_object('cost_per_second',s.rates[1],'price_per_second',round(s.rates[1]*1.7),'normalize_request',true,'metric_paths',h.billing_config->'metric_paths','resolution_tiers',
 (SELECT jsonb_agg(jsonb_build_object('max_pixels',(1024*n)^2,'multiplier',rate::numeric/s.rates[1]) ORDER BY n) FROM unnest(s.rates) WITH ORDINALITY AS r(rate,n))),
replace($js$function normalizeRequest(i){
 var levels=LEVELS;
 var r=String(i.resolution || i.size || '480p').toLowerCase();
 if(!Object.prototype.hasOwnProperty.call(levels,r))throw Error('Unsupported resolution');
 var d=Number(i.duration==null?(i.seconds==null?5:i.seconds):i.duration);
 if(!Number.isInteger(d)||d<1||(i.seconds!=null && Number(i.seconds)!==d))throw Error('Invalid duration');
 i.duration=String(d);i.resolution=r;i.billing_size=levels[r];i.billing_ratio='1:1';return i;
}
function mapRequest(i){
 i=normalizeRequest(i);
 var p={duration:Number(i.duration),resolution:i.resolution,aspect_ratio:i.aspect_ratio||'16:9'};
 var input={prompt:i.prompt};
 if(i.refer_videos && i.refer_videos.length)input.reference_videos=i.refer_videos;
 if(i.reference_videos && i.reference_videos.length)input.reference_videos=i.reference_videos;
 if(i.refer_images && i.refer_images.length)input.reference_images=i.refer_images;
 return {model:i.model,input:input,parameters:p,_disable_submit_retry:true};
}$js$,'LEVELS',CASE WHEN cardinality(s.rates)=3 THEN '{"480p":"1k","720p":"2k","1080p":"3k"}' ELSE '{"480p":"1k","720p":"2k"}' END),
h.response_script,h.query_script,true,now(),now()
FROM specs s JOIN channels h ON h.id=274 CROSS JOIN model_providers p
WHERE p.code='doubao' AND NOT EXISTS(SELECT 1 FROM channels c WHERE c.model=s.model AND c.key_pool_id=142);

INSERT INTO model_group_models(group_id,routing_model,channel_id,created_at,updated_at)
SELECT g.id,c.model,c.id,now(),now() FROM model_groups g JOIN channels c ON c.model_provider_id=g.model_provider_id
WHERE g.code='seedance-video' AND c.model IN ('seedance-2.5-flash-x','seedance-2.5') AND c.key_pool_id=142
AND NOT EXISTS(SELECT 1 FROM model_group_models m WHERE m.group_id=g.id AND m.channel_id=c.id);
COMMIT;
