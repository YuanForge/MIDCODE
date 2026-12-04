BEGIN;
UPDATE channels SET icon_url='https://midcode.cc/uploads/channel-icons/1_1785298242_4730602cf4d9c1cc.png',updated_at=now()
WHERE id IN (277,278) AND key_pool_id=142;
WITH labels(id,names) AS (VALUES
 (274,ARRAY['480p','768p','1088p','1440p']),
 (277,ARRAY['480p','720p']),
 (278,ARRAY['480p','720p','1080p']))
UPDATE channels c SET billing_config=jsonb_set(c.billing_config,'{resolution_tiers}',
 (SELECT jsonb_agg(tier||jsonb_build_object('resolution',labels.names[n]) ORDER BY n)
 FROM jsonb_array_elements(c.billing_config->'resolution_tiers') WITH ORDINALITY AS t(tier,n))),updated_at=now()
FROM labels WHERE c.id=labels.id AND jsonb_array_length(c.billing_config->'resolution_tiers')=cardinality(labels.names);
COMMIT;
