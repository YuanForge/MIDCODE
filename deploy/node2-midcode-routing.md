# Secondary MIDCODE node, 2026-12-04

Runtime API image: key-v1.0.184 on loopback port 8231. The ai.midcode.cc
Caddy site proxies its default and lottery routes to 127.0.0.1:8231.
The previous target on port 8196 had exited. Frontend asset routing stays
on port 8219.

The following site is appended to the node's Caddyfile for the studio backend:

    http://127.0.0.1:8193 {
        reverse_proxy 127.0.0.1:8231
    }

The old iptables redirect unit midcode-compat-8193 and the old
midcode-api-v161 unit are disabled. The video gateway and API also share
the Docker network midcode-video-api-current, where the API has the alias
midcode-main. The node's Caddy service regenerates its runtime JSON on reload.

Both origin IPs passed the ai.midcode.cc homepage, entry bundle, settings
and channels checks. The secondary video gateway reached the replacement API.
Removed midcode-lottery-v10161 after migration. The private rollback files
are on the secondary node under /root/midcode-recovery-20261204/. Restore
the old container from its inspect record and image before reverting proxy
targets, removing the new listener and enabling the old systemd units.
