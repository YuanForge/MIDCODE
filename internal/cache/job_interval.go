package cache

import (
	"context"
	"time"
)

// ClaimJobInterval reserves the whole interval, including after the job finishes.
// A mutex released on completion would let staggered API replicas repeat the job.
func ClaimJobInterval(ctx context.Context, job string, interval time.Duration) (bool, error) {
	return Client.SetNX(ctx, "midcode:job-interval:"+job, "1", interval).Result()
}
