-- Stage the channel until authenticated MP4 delivery is connected.
BEGIN;
INSERT INTO model_providers(code,name,is_active,created_at,updated_at)
SELECT 'minimax','MiniMax',true,now(),now() WHERE NOT EXISTS (SELECT 1 FROM model_providers WHERE code='minimax');

INSERT INTO channels(name,display_name,model,type,model_provider,model_provider_id,key_pool_id,
 base_url,query_url,headers,billing_type,billing_config,request_script,response_script,query_script,is_active,created_at,updated_at)
SELECT '低价视频 · minimax-h3-hq','minimax-h3-hq','minimax-h3-hq','video','MiniMax',p.id,141,
 'https://tumeiapi.com/v1/videos','https://tumeiapi.com/v1/videos/{id}','{"Content-Type":"application/json"}','video',
 jsonb_build_object('normalize_request',true,'price_per_second',71060,'cost_per_second',41800,
 'metric_paths',jsonb_build_object('size','request.billing_size','aspect_ratio','request.billing_ratio'),
 'resolution_tiers',(SELECT jsonb_agg(jsonb_build_object('max_pixels',pixels,'multiplier',rate::numeric/41800) ORDER BY pixels)
 FROM (VALUES(1048576,41800),(4194304,52800),(9437184,63800),(16777216,74800)) tiers(pixels,rate))),
 $js$function normalizeRequest(i) {
    var tiers = {'480p':'1k','768p':'2k','1088p':'3k','1440p':'4k'};
    var resolution = String(i.resolution || '480p').toLowerCase();
    if (!Object.prototype.hasOwnProperty.call(tiers,resolution)) throw Error('Unsupported resolution');
    var seconds = Number(i.duration == null ? (i.seconds == null ? 5 : i.seconds) : i.duration);
    if (Math.floor(seconds)!==seconds || seconds<5 || seconds>15 || (i.seconds!=null && Number(i.seconds)!==seconds)) throw Error('Invalid duration');
    i.duration=String(seconds);
    i.resolution=resolution;
    i.billing_size=tiers[resolution];
    i.billing_ratio='1:1';
    return i;
}
function mapRequest(i) {
    var input=normalizeRequest(i);
    var width={'480p':864,'768p':1360,'1088p':1920,'1440p':2560}[input.resolution];
    var height=parseInt(input.resolution,10);
    var size=input.size || (width+'x'+height);
    var dims=/^(\d+)x(\d+)$/.exec(size);
    if (!dims || Math.min(Number(dims[1]),Number(dims[2]))!==height) throw Error('Size must match resolution');
    var out={model:'minimax-h3-hq',prompt:input.prompt,seconds:Number(input.duration),size:size,_disable_submit_retry:true};
    if(input.input_reference) out.input_reference=input.input_reference;
    return out;
}$js$,
 $js$function mapResponse(r){if(!r.id || r.error)throw Error('Video submission failed');return {status:1,upstream_task_id:r.id};}$js$,
 $js$function mapResponse(r){if(r.status==='failed')return {status:3,msg:'Video generation failed'};if(r.status==='completed')return {status:2,url:r.video_url,duration:Number(r.seconds)};return {status:1,progress:Number(r.progress)||0};}$js$,
 false,now(),now() FROM model_providers p WHERE p.code='minimax'
 AND EXISTS(SELECT 1 FROM key_pools WHERE id=141 AND is_active)
 AND NOT EXISTS(SELECT 1 FROM channels WHERE model='minimax-h3-hq' AND key_pool_id=141);
UPDATE channels
SET headers = coalesce(headers, '{}'::jsonb) || '{"Authorization":"Bearer {{pool_key}}"}'::jsonb,
    updated_at = now()
WHERE model = 'minimax-h3-hq' AND key_pool_id = 141
  AND base_url = 'https://tumeiapi.com/v1/videos'
  AND headers->>'Authorization' IS DISTINCT FROM 'Bearer {{pool_key}}';
INSERT INTO model_groups(code,name,model_provider_id,model_provider,is_active,created_at,updated_at)
SELECT 'minimax-video','MiniMax 视频',p.id,p.name,false,now(),now()
FROM model_providers p WHERE p.code='minimax'
ON CONFLICT (code) DO NOTHING;

INSERT INTO model_group_models(group_id,routing_model,channel_id,created_at,updated_at)
SELECT g.id,c.model,c.id,now(),now() FROM model_groups g
JOIN channels c ON c.model_provider_id=g.model_provider_id
WHERE g.code='minimax-video' AND c.model='minimax-h3-hq' AND c.key_pool_id=141
AND NOT EXISTS (SELECT 1 FROM model_group_models m WHERE m.group_id=g.id AND m.channel_id=c.id);
COMMIT;
