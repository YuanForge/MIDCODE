"""PostgreSQL integration test. Set FANAPI_TEST_USAGE_CONFIG to a test YAML file."""
import os
from pathlib import Path
import subprocess
import sys
import unittest
import uuid

import psycopg2
import yaml


@unittest.skipUnless(os.getenv("FANAPI_TEST_USAGE_CONFIG"), "requires test database")
class UsageRollupTest(unittest.TestCase):
    def test_incremental(self):
        config = os.environ["FANAPI_TEST_USAGE_CONFIG"]
        root = Path(__file__).resolve().parents[1]
        handler = root / "internal/handler"
        schema = "usage_test_" + uuid.uuid4().hex
        db = psycopg2.connect(**yaml.safe_load(Path(config).read_text())["db"])
        self.addCleanup(db.close)
        db.autocommit = True
        q = db.cursor()
        q.execute("CREATE SCHEMA " + schema)
        self.addCleanup(q.execute, "DROP SCHEMA " + schema + " CASCADE")
        q.execute("SET search_path TO " + schema)
        q.execute("""
          CREATE TABLE channels(id bigint,protocol text);
          CREATE TABLE billing_transactions(user_id bigint,corr_id text,type text,credits bigint);
          CREATE TABLE llm_logs(id bigint,user_id bigint,api_key_id bigint,model text,
              channel_id bigint,corr_id text,status text,created_at timestamp,usage jsonb);
        """)
        q.execute((handler / "usage_rollup_schema.sql").read_text())

        def refresh():
            env = dict(os.environ, PGOPTIONS="-c search_path=" + schema)
            env.pop("USAGE_DB_HOST", None)
            env.pop("USAGE_DB_PORT", None)
            subprocess.run([sys.executable, str(root / "scripts/refresh_usage_rollups.py"),
                            config, str(handler / "usage_stats.go")], env=env, check=True)

        def row(sql):
            q.execute(sql)
            return q.fetchone()

        q.execute("""
          INSERT INTO channels VALUES(5,'openai');
          INSERT INTO llm_logs VALUES
            (1,1,2,'m',5,'x','ok','2020-01-01 01:20','{"prompt_tokens":8,"cache_read_tokens":2}'),
            (2,1,2,'m',5,'y','ok','2020-01-01 03:20','{}'),
            (3,1,3,'m',5,'y','error','2020-01-01 03:30','{}');
          INSERT INTO billing_transactions VALUES(1,'x','charge',10),(1,'y','hold',4);
        """)
        refresh()
        daily = "SELECT requests,credits,input,key_metrics FROM usage_daily"
        baseline = row(daily)
        self.assertEqual(baseline[:3], (3, 14, 6))
        self.assertEqual(baseline[3]["2"]["credits"], 14)
        self.assertEqual(baseline[3]["3"]["credits"], 4)
        # Simulate advancing the hour boundary without changing the clock.
        first = "SELECT xmin FROM usage_hourly ORDER BY bucket LIMIT 1"
        version = row(first)
        q.execute("""DELETE FROM usage_hourly WHERE bucket>='2020-01-01 03:00';
                     UPDATE usage_rollup_state SET covered_until='2020-01-01 03:00'""")
        refresh()
        self.assertEqual(row(first), version)
        self.assertEqual(row(daily), baseline)
        q.execute("INSERT INTO billing_transactions VALUES(1,'y','refund',3)")
        refresh()
        self.assertEqual(row(first), version)
        self.assertEqual(row(daily)[3]["2"]["credits"], 11)
        q.execute("UPDATE channels SET protocol='claude'")
        refresh()
        self.assertEqual(row(daily)[:3], (3, 11, 8))
        q.execute("UPDATE llm_logs SET corr_id='x' WHERE id=3")
        refresh()
        self.assertEqual(row("SELECT unsafe FROM usage_rollup_state"), (True,))
        self.assertIsNone(row(daily))
        q.execute("DELETE FROM llm_logs WHERE id=3")
        refresh()
        self.assertEqual(row(daily)[:3], (2, 11, 8))
        self.assertNotIn("3", row(daily)[3])
        # Force a page boundary inside a timestamp. Only the last page of
        # the channel scan contains the older hour with cache-read tokens.
        q.execute("""INSERT INTO llm_logs
                     SELECT n,1,2,'m',5,'log-'||n,'ok','2020-01-01 04:00','{}'
                     FROM generate_series(10,2010) n""")
        refresh()
        self.assertEqual(row(daily)[:3], (2003, 11, 8))
        q.execute("""UPDATE channels SET protocol='openai';
                     INSERT INTO billing_transactions VALUES(1,'y','refund',1)""")
        refresh()
        self.assertEqual(row(daily)[:3], (2003, 10, 6))
        self.assertEqual(row("SELECT count(*) FROM usage_rollup_changes"), (0,))


if __name__ == "__main__":
    unittest.main()
