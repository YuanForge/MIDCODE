-- These Tumei routes accept the new-api video envelope.
UPDATE channels SET request_script = split_part(request_script,'function mapRequest(i)',1) || $js$function mapRequest(i) {
    i = normalizeRequest(i);
    var height = parseInt(i.resolution, 10);
    var ratio = (i.aspect_ratio || '16:9').split(':').map(Number);
    if (ratio.length !== 2 || !(ratio[0] > 0 && ratio[1] > 0)) throw Error('Expected a numeric aspect ratio');
    var longEdge = Math.round(height * Math.max(ratio[0],ratio[1]) / Math.min(ratio[0],ratio[1]) / 16) * 16;
    var landscape = ratio[0] >= ratio[1];
    var size = landscape ? longEdge+'x'+height : height+'x'+longEdge;
    var out = {model:i.model,prompt:i.prompt,seconds:Number(i.duration),size:size,_disable_submit_retry:true};
    var metadata = {};
    if (i.refer_images && i.refer_images.length) metadata.reference_images = i.refer_images;
    var videos = i.refer_videos && i.refer_videos.length ? i.refer_videos : i.reference_videos;
    if (videos && videos.length) metadata.reference_videos = videos;
    if (Object.keys(metadata).length) out.metadata = metadata;
    return out;
}$js$,updated_at=now()
WHERE key_pool_id=142 AND model IN ('seedance-2.5-flash-x','seedance-2.5','seedance-2.0-fast','seedance-2.0-mini')
AND request_script LIKE '%function mapRequest(i)%';
