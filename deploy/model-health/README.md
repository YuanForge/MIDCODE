# Seven-day model health refresh

Run scripts/model_health_incremental.sql against the application database with
psql -v ON_ERROR_STOP=1 before installing the matching refresh_model_health.py
and internal/handler/model_availability_query.sql. Keep the service's time zone
aligned with llm_logs.created_at (Asia/Shanghai in production). Install the
timer on one host. All API replicas read the published snapshot.

The first run seeds seven days of samples in one transaction. Allow for one
large read and enough space for the sample table, indexes and WAL. Later runs
drain committed log IDs, replace changed samples and expire old ones. Exact
percentiles are computed over these compact samples. Failed runs preserve both
the previous snapshot and the queue. Monitor the journal for sample counts,
model counts and errors, and keep snapshot age below 15 minutes.

For a full reseed after bulk maintenance that bypasses triggers, stop the
timer, wait for the active job to finish, then truncate model_health_samples
and model_health_initialized together and run the service before restarting
the timer. Preserve the published snapshot while rebuilding. To revert, restore
the prior script and query together, remove the model_health_changed trigger
from llm_logs and reseed before re-enabling incremental refresh.
