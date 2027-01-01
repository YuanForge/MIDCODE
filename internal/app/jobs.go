package app

import (
	"context"
	"fmt"
	"os"

	"fanapi/internal/billing"
	"fanapi/internal/config"
	"fanapi/internal/db"
	"fanapi/internal/handler"
	"fanapi/internal/inputaudit"
	"fanapi/internal/service"
	"fanapi/internal/taskresult"
)

func startJobs(ctx context.Context, cfg *config.Config) error {
	_ = billing.SyncBalanceToRedis

	if err := taskresult.StartResultProcessor(cfg.Worker); err != nil {
		return fmt.Errorf("result processor: %w", err)
	}

	billing.StartBalanceSyncer(ctx)
	billing.StartBillingReconciler(ctx)
	service.StartAPIKeyCacheInvalidator(ctx)
	service.StartAPIKeyLastUsedUpdater(ctx)
	service.StartChannelEventRecorder(ctx)
	service.StartBillingRefundJobWorker(ctx)
	service.StartBillingPostBillingJobWorker(ctx)
	service.StartUSDCNYExchangeRateSyncer(ctx)
	if os.Getenv("MIDCODE_INPUT_AUDIT") == "1" {
		inputaudit.Start(ctx, db.Engine.DB().DB)
		if os.Getenv("MIDCODE_INPUT_AI") == "1" {
			inputaudit.StartAI(ctx, db.Engine.DB().DB, handler.ReviewInputBatch)
		}
	}
	handler.StartLLMLogBatchWriter(ctx)
	taskresult.StartBatchWriter(ctx)
	taskresult.StartPoller(ctx)
	handler.StartUpstreamBalanceMonitor(ctx)
	handler.StartUpstreamCostMonitor(ctx)

	return nil
}
