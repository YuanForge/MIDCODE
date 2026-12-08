"""Refresh the shared seven-day model health snapshot using the API database configuration."""
import argparse
import os
from datetime import datetime, timedelta
from pathlib import Path

import psycopg2
import yaml

parser = argparse.ArgumentParser()
parser.add_argument("config", type=Path)
parser.add_argument("query", type=Path)
args = parser.parse_args()
db = yaml.safe_load(args.config.read_text())["db"]
params = {k: db[k] for k in ("host", "port", "dbname", "user", "password")}
if os.environ.get("MODEL_HEALTH_DB_PORT"):
    params["port"] = int(os.environ["MODEL_HEALTH_DB_PORT"])
connection = psycopg2.connect(**params, connect_timeout=8)
with connection, connection.cursor() as cursor:
    cursor.execute("SET LOCAL statement_timeout='90s'")
    cursor.execute("SELECT pg_try_advisory_xact_lock(19757175)")
    if not cursor.fetchone()[0]:
        raise SystemExit(0)
    cursor.execute("""CREATE TABLE IF NOT EXISTS model_health_snapshot (
        model text PRIMARY KEY, total bigint, success bigint, latency bigint,
        ttft float8, tps float8, nt bigint, ns bigint, recent json, computed_at timestamptz NOT NULL
    )""")
    models = """SELECT DISTINCT gm.routing_model FROM model_group_models gm
        JOIN model_groups g ON g.id=gm.group_id AND g.is_active
        JOIN channels c ON c.id=gm.channel_id AND c.is_active
        JOIN model_providers p ON p.id=c.model_provider_id AND p.is_active"""
    query = args.query.read_text().replace("/*models*/", models).replace("$1", "%(since)s")
    cursor.execute("DELETE FROM model_health_snapshot")
    cursor.execute("INSERT INTO model_health_snapshot SELECT v.*,now() FROM (" + query + ") v",
                   {"since": datetime.now() - timedelta(days=7)})
